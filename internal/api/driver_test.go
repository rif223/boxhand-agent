package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rif223/boxhand-agent/internal/envs"
)

// A box can pick its driver (tsbox 0.2); unknown names are rejected before the CLI runs.
func TestRunDriver(t *testing.T) {
	h := newServer(t).Handler()
	entry := filepath.Join(t.TempDir(), "a.ts")
	if err := os.WriteFile(entry, []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	body := func(driver string) string {
		b, _ := json.Marshal(map[string]string{"entry": entry, "driver": driver})
		return string(b)
	}
	// A box needs a driver: none, "auto" and unknown ones are refused.
	for _, d := range []string{"", "auto", "docker"} {
		if w := request(h, "POST", "/api/run", testToken, body(d)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "driver") {
			t.Errorf("driver %q: %d %s", d, w.Code, w.Body)
		}
	}
	if w := request(h, "POST", "/api/run", testToken, body("gvisor")); w.Code == http.StatusBadRequest {
		t.Errorf("gvisor rejected: %s", w.Body)
	}
}

// The runtime of a box (tsbox 0.10) reaches the CLI as --runtime; without one the daemon's default applies.
func TestRunRuntime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script as CLI")
	}
	bin := filepath.Join(t.TempDir(), "tsbox")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(t.TempDir(), "a.ts")
	if err := os.WriteFile(entry, []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newServer(t)
	s.Envs = envs.New(bin, "unix:///nonexistent/tsboxd.sock")
	run := func(body string) *httptest.ResponseRecorder {
		return request(s.Handler(), "POST", "/api/run", testToken, body)
	}
	for _, c := range []struct {
		runtime string
		code    int
		want    bool
	}{{"", http.StatusOK, false}, {"quickjs", http.StatusOK, true}, {"--rm", http.StatusBadRequest, false}, {"V8 x", http.StatusBadRequest, false}} {
		b, _ := json.Marshal(map[string]string{"entry": entry, "driver": "gvisor", "runtime": c.runtime})
		w := run(string(b))
		if w.Code != c.code || strings.Contains(w.Body.String(), "--runtime "+c.runtime+" ") != c.want {
			t.Errorf("runtime %q: %d %s", c.runtime, w.Code, w.Body)
		}
	}
}
