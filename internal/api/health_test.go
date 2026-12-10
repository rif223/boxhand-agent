package api

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rif223/boxhand-agent/internal/envs"
	"github.com/rif223/tsbox"
)

// fakeDaemon serves h on a Unix socket like tsboxd and returns its address (unix://...).
func fakeDaemon(t *testing.T, h http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "bha") // short: socket paths are limited to ~100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("no Unix sockets: %v", err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return "unix://" + sock
}

// The tsbox 0.5 additions pass through the agent unchanged: the health check API (which may take as long as
// the checks' timeouts), ScriptStatus.Health, the health events, the exit reason unhealthy and the error
// code conflict with HTTP 409.
func TestHealthPassthrough(t *testing.T) {
	var gotScript, gotMethod string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/info", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) })
	mux.HandleFunc("/v1/boxes/web/health", func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotScript = r.Method, r.URL.Query().Get("script")
		time.Sleep(300 * time.Millisecond) // a check waits for the script's answer
		io.WriteString(w, `[{"script":"main","result":"fail","message":"queue full","tookMs":12,`+
			`"health":{"state":"unhealthy","failingStreak":3,"lastError":"queue full"}}]`)
	})
	mux.HandleFunc("GET /v1/boxes/web", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"name":"web","state":"running","scripts":[{"name":"main","state":"backoff",`+
			`"lastExit":{"reason":"unhealthy"},"health":{"state":"unhealthy","failingStreak":3}}]}`)
	})
	// Start reads the specification first, to upload the scripts' folders again (contexts.go).
	mux.HandleFunc("GET /v1/boxes/clash", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"name":"clash","state":"exited","spec":{"name":"clash"}}`)
	})
	mux.HandleFunc("POST /v1/boxes/clash/start", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":{"code":"conflict","message":"port 8101: port already used (box other)"}}`)
	})
	mux.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"kind":"script_unhealthy","box":"web","script":"main","detail":"queue full"}`+"\n"+
			`{"kind":"script_healthy","box":"web","script":"main"}`+"\n")
	})
	s := newServer(t)
	s.Envs = envs.New("tsbox", fakeDaemon(t, mux))
	h := Guard{}.Wrap(s.Handler())

	// Health check: token and X-Boxhand like every box endpoint.
	if w := request(h, "POST", "/api/boxes/web/health", "", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("without token: %d", w.Code)
	}
	w := request(h, "POST", "/api/boxes/web/health?env=local&script=main", testToken, "")
	if w.Code != http.StatusOK || gotMethod != http.MethodPost || gotScript != "main" {
		t.Fatalf("health: %d %s (daemon saw %s script=%q)", w.Code, w.Body, gotMethod, gotScript)
	}
	var out struct{ Results []tsbox.HealthCheckResult }
	err := json.Unmarshal(w.Body.Bytes(), &out)
	res := out.Results
	if err != nil || len(res) != 1 || res[0].Result != "fail" ||
		res[0].Message != "queue full" || res[0].TookMs != 12 || res[0].Health == nil ||
		res[0].Health.State != tsbox.HealthUnhealthy || res[0].Health.FailingStreak != 3 {
		t.Fatalf("health result: %s", w.Body)
	}
	if list := s.Activity.List(1); len(list) != 1 || list[0].Action != "box.health" || list[0].Target != "web" || !list[0].OK {
		t.Errorf("activity: %+v", list)
	}

	w = request(h, "GET", "/api/boxes/web?env=local", testToken, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"health":{"state":"unhealthy"`) ||
		!strings.Contains(w.Body.String(), `"reason":"unhealthy"`) {
		t.Errorf("inspect: %d %s", w.Code, w.Body)
	}

	w = request(h, "POST", "/api/boxes/clash/start?env=local", testToken, "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"conflict"`) {
		t.Errorf("conflict: %d %s", w.Code, w.Body)
	}

	w = request(h, "GET", "/api/events?env=local", testToken, "")
	if b := w.Body.String(); !strings.Contains(b, `"kind":"script_unhealthy"`) || !strings.Contains(b, `"kind":"script_healthy"`) {
		t.Errorf("events: %s", b)
	}
}
