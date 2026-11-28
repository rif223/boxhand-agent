package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/rif223/tsbox/client"
)

// The entry file of a box's script, for boxes without a project file (tsbox run). Only the file the box's
// specification names can be read or written, nothing next to it.

// boxEntry returns the entry file of a script of the box (the only one if script is empty).
func boxEntry(r *http.Request, c *client.Client, script string) (name, path string, status int, err error) {
	info, err := c.Inspect(r.Context(), r.PathValue("name"))
	if err != nil {
		return "", "", 0, err
	}
	for _, sc := range info.Spec.Scripts {
		if sc.Name == script || (script == "" && len(info.Spec.Scripts) == 1) {
			name, path = sc.Name, sc.Entry
		}
	}
	switch {
	case path == "" && script == "":
		return "", "", http.StatusBadRequest, errors.New("the box has several scripts: name one with ?script=")
	case path == "":
		return "", "", http.StatusNotFound, errors.New("the box has no script " + script)
	case !filepath.IsAbs(path):
		return "", "", http.StatusBadRequest, errors.New("the entry file has no absolute path: " + path)
	}
	return name, filepath.Clean(path), 0, nil
}

func (s *Server) readBoxScript(w http.ResponseWriter, r *http.Request) {
	e, c, ok := s.client(w, r)
	if !ok {
		return
	}
	name, path, status, err := boxEntry(r, c, r.URL.Query().Get("script"))
	if err != nil {
		if status == 0 {
			daemonErr(w, e, err)
		} else {
			writeErr(w, status, "invalid", err.Error())
		}
		return
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		writeErr(w, http.StatusNotFound, "not_found", path+" not found")
		return
	}
	if st.Size() > maxFileSize {
		writeErr(w, http.StatusBadRequest, "invalid", "file is larger than 1 MiB")
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"script": name, "path": path, "content": string(b),
		"editable": editableExt[strings.ToLower(filepath.Ext(path))],
	})
}

func (s *Server) writeBoxScript(w http.ResponseWriter, r *http.Request) {
	e, c, ok := s.client(w, r)
	if !ok {
		return
	}
	var req struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxFileSize+4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	if len(req.Content) > maxFileSize {
		writeErr(w, http.StatusBadRequest, "invalid", "file is larger than 1 MiB")
		return
	}
	_, path, status, err := boxEntry(r, c, r.URL.Query().Get("script"))
	if err != nil {
		if status == 0 {
			daemonErr(w, e, err)
		} else {
			writeErr(w, status, "invalid", err.Error())
		}
		return
	}
	if !editableExt[strings.ToLower(filepath.Ext(path))] {
		writeErr(w, http.StatusBadRequest, "invalid", "this file type cannot be edited")
		return
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		writeErr(w, http.StatusNotFound, "not_found", path+" not found")
		return
	}
	// Atomically, keeping the file mode.
	tmp := path + ".boxhand.tmp"
	if err := os.WriteFile(tmp, []byte(req.Content), st.Mode().Perm()); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
