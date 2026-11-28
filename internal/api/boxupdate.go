package api

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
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
