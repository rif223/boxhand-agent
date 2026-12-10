package api

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/rif223/tsbox"
	"github.com/rif223/tsbox/client"
	"github.com/rif223/tsbox/manifest"
)

// boxUpdate changes a running or stopped box in place (tsbox update): limits and script parameters. Empty
// fields stay as they are.
type boxUpdate struct {
	Memory string  `json:"memory,omitempty"` // e.g. 256Mi
	CPU    float64 `json:"cpu,omitempty"`
	PIDs   int     `json:"pids,omitempty"`
	// Params maps a script name to its new parameters as JSON text; "" removes them.
	Params map[string]string `json:"params,omitempty"`
	// Health maps a script name to its new health check; null removes the check (as in Boxhand).
	Health map[string]*healthReq `json:"health,omitempty"`
}

// healthReq is a health check as the UI sends it: durations as text like 30s, empty fields = defaults.
type healthReq struct {
	Interval    string `json:"interval,omitempty"`
	Timeout     string `json:"timeout,omitempty"`
	Retries     int    `json:"retries,omitempty"`
	StartPeriod string `json:"startPeriod,omitempty"`
	OnUnhealthy string `json:"onUnhealthy,omitempty"` // none | restart
}

// toCheck validates h and returns the tsbox health check, or an error message.
func (h healthReq) toCheck() (tsbox.HealthCheck, string) {
	var out tsbox.HealthCheck
	dur := func(v, field string, min time.Duration) (time.Duration, string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return 0, ""
		}
		d, err := time.ParseDuration(v)
		if err != nil || d < min {
			return 0, "health " + field + ": e.g. 30s or 1m"
		}
		return d, ""
	}
	var msg string
	if out.Interval, msg = dur(h.Interval, "interval", time.Second); msg != "" {
		return out, msg
	}
	if out.Timeout, msg = dur(h.Timeout, "timeout", time.Millisecond); msg != "" {
		return out, msg
	}
	if out.StartPeriod, msg = dur(h.StartPeriod, "startPeriod", 0); msg != "" {
		return out, msg
	}
	if out.Interval > 0 && out.Timeout > out.Interval {
		return out, "health timeout: at most the interval"
	}
	if h.Retries < 0 || h.Retries > 100 {
		return out, "health retries: 1 to 100"
	}
	out.Retries = h.Retries
	switch h.OnUnhealthy {
	case "", "none", "restart":
		out.OnUnhealthy = tsbox.HealthAction(h.OnUnhealthy)
	default:
		return out, "health onUnhealthy: none or restart"
	}
	return out, ""
}

func (s *Server) updateBox(w http.ResponseWriter, r *http.Request) {
	e, c, ok := s.client(w, r)
	if !ok {
		return
	}
	var req boxUpdate
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	name := r.PathValue("name")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	info, err := c.Inspect(ctx, name)
	if err != nil {
		daemonErr(w, e, err)
		return
	}
	spec := info.Spec
	if msg := applyBoxUpdate(&spec, req); msg != "" {
		writeErr(w, http.StatusBadRequest, "invalid", msg)
		return
	}
	// Upload the scripts' files again, so that edited files take effect (tsbox 0.9+, contexts.go).
	if _, err := c.RefreshContexts(ctx, &spec); err != nil {
		daemonErr(w, e, err)
		return
	}
	// Env stays empty: tsboxd keeps the env: secrets the box already has.
	b, err := c.Update(ctx, name, client.UpdateRequest{Spec: spec})
	if err != nil {
		daemonErr(w, e, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

// applyBoxUpdate changes spec and returns an error message for invalid input.
func applyBoxUpdate(spec *tsbox.BoxSpec, req boxUpdate) string {
	if req.Memory != "" {
		v, err := manifest.ParseBytes(req.Memory)
		if err != nil || v <= 0 {
			return "memory: e.g. 128Mi or 1Gi"
		}
		spec.Limits.Memory = v
	}
	if req.CPU != 0 {
		if math.IsNaN(req.CPU) || req.CPU < 0 || req.CPU > 1024 {
			return "cpu: a positive number of cores"
		}
		spec.Limits.CPU = req.CPU
	}
	if req.PIDs != 0 {
		if req.PIDs < 0 {
			return "pids: a positive number"
		}
		spec.Limits.PIDs = req.PIDs
	}
	for script, p := range req.Params {
		idx := -1
		for i, sc := range spec.Scripts {
			if sc.Name == script {
				idx = i
			}
		}
		if idx < 0 {
			return "the box has no script " + script
		}
		p = strings.TrimSpace(p)
		switch {
		case p == "":
			spec.Scripts[idx].Params = nil
		case !json.Valid([]byte(p)):
			return "params of " + script + ": not valid JSON"
		case len(p) > tsbox.MaxParams:
			return "params of " + script + ": at most 64 KiB"
		default:
			spec.Scripts[idx].Params = json.RawMessage(p)
		}
	}
	for script, h := range req.Health {
		idx := slices.IndexFunc(spec.Scripts, func(sc tsbox.ScriptSpec) bool { return sc.Name == script })
		if idx < 0 {
			return "the box has no script " + script
		}
		if h == nil {
			spec.Scripts[idx].Health = nil
			continue
		}
		hc, msg := h.toCheck()
		if msg != "" {
			return script + ": " + msg
		}
		spec.Scripts[idx].Health = &hc
	}
	return ""
}

// boxEmit sends an inbox message to the scripts of a running box (tsbox emit).
type boxEmit struct {
	Topic  string `json:"topic"`
	Data   string `json:"data,omitempty"`   // JSON text, optional
	Script string `json:"script,omitempty"` // "" = all scripts that subscribed
}

func (s *Server) emitBox(w http.ResponseWriter, r *http.Request) {
	e, c, ok := s.client(w, r)
	if !ok {
		return
	}
	var req boxEmit
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<17)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	payload, msg := emitPayload(req)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "invalid", msg)
		return
	}
	n, err := c.Emit(r.Context(), r.PathValue("name"), client.EmitRequest{Script: req.Script, Payload: payload})
	if err != nil {
		daemonErr(w, e, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"delivered": n})
}

// emitPayload builds the inbox payload {topic, data} and returns an error message for invalid input.
func emitPayload(req boxEmit) (json.RawMessage, string) {
	topic := strings.TrimSpace(req.Topic)
	if topic == "" || len(topic) > 64 {
		return nil, "topic: 1 to 64 characters"
	}
	msg := map[string]any{"topic": topic}
	if d := strings.TrimSpace(req.Data); d != "" {
		if !json.Valid([]byte(d)) {
			return nil, "data: not valid JSON"
		}
		msg["data"] = json.RawMessage(d)
	}
	b, _ := json.Marshal(msg)
	return b, ""
}
