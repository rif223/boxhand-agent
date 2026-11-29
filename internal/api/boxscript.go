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

// ---------- the folder of a box ----------

// The folder of a box: the common directory of the entry files of its scripts. Like a service of docker compose,
// every box of a project has its own folder (e.g. web/main.ts, web/lib/…), and the build of tsbox sees only the
// folder of an entry file. Files are listed, read and written with the rules of project files; nothing outside
// of that folder, so a box never shows the files of another box (unless they share one folder).

type boxFolder struct {
	Root  string      `json:"root"`  // absolute directory on the machine of tsboxd
	Entry string      `json:"entry"` // entry file of the script, relative to root
	Files []fileEntry `json:"files"`
}

// boxRoot returns the folder of a box and the entry of the script (?script=) relative to it.
func boxRoot(r *http.Request, c *client.Client) (root, entry string, status int, err error) {
	_, path, status, err := boxEntry(r, c, r.URL.Query().Get("script"))
	if err != nil {
		return "", "", status, err
	}
	root = filepath.Dir(path)
	if info, err := c.Inspect(r.Context(), r.PathValue("name")); err == nil {
		for _, sc := range info.Spec.Scripts {
			if filepath.IsAbs(sc.Entry) {
				root = commonDir(root, filepath.Dir(filepath.Clean(sc.Entry)))
			}
		}
	}
	if filepath.Dir(root) == root {
		return "", "", http.StatusBadRequest, errors.New("the scripts of the box lie in the root directory; its folder is not shown")
	}
	rel, _ := filepath.Rel(root, path)
	return root, filepath.ToSlash(rel), 0, nil
}

// commonDir returns the deepest directory that contains both a and b.
func commonDir(a, b string) string {
	for {
		if r, err := filepath.Rel(a, b); err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return a
		}
		up := filepath.Dir(a)
		if up == a {
			return a
		}
		a = up
	}
}

// boxRootOrErr writes the error of boxRoot.
func (s *Server) boxRootOrErr(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	e, c, ok := s.client(w, r)
	if !ok {
		return "", "", false
	}
	root, entry, status, err := boxRoot(r, c)
	if err != nil {
		if status == 0 {
			daemonErr(w, e, err)
		} else {
			writeErr(w, status, "invalid", err.Error())
		}
		return "", "", false
	}
	return root, entry, true
}

func (s *Server) boxFiles(w http.ResponseWriter, r *http.Request) {
	root, entry, ok := s.boxRootOrErr(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, boxFolder{Root: root, Entry: entry, Files: listFiles(root)})
}

func (s *Server) readBoxFile(w http.ResponseWriter, r *http.Request) {
	root, _, ok := s.boxRootOrErr(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	full, err := projectPath(root, rel)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	st, err := os.Stat(full)
	if err != nil || !st.Mode().IsRegular() {
		writeErr(w, http.StatusNotFound, "not_found", "file not found")
		return
	}
	if st.Size() > maxFileSize {
		writeErr(w, http.StatusBadRequest, "invalid", "file is larger than 1 MiB")
		return
	}
	b, err := os.ReadFile(full)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": rel, "content": string(b)})
}

func (s *Server) writeBoxFile(w http.ResponseWriter, r *http.Request) {
	root, _, ok := s.boxRootOrErr(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	full, err := projectPath(root, rel)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	if !editableExt[strings.ToLower(filepath.Ext(full))] {
		writeErr(w, http.StatusBadRequest, "invalid", "this file type cannot be edited")
		return
	}
	var req struct {
		Content string `json:"content"`
		Create  bool   `json:"create"` // fail if the file exists
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxFileSize+4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	if len(req.Content) > maxFileSize {
		writeErr(w, http.StatusBadRequest, "invalid", "file is larger than 1 MiB")
		return
	}
	mode := os.FileMode(0o644)
	if st, err := os.Stat(full); err == nil {
		if req.Create {
			writeErr(w, http.StatusConflict, "conflict", rel+" exists already")
			return
		}
		if !st.Mode().IsRegular() {
			writeErr(w, http.StatusBadRequest, "invalid", rel+" is not a file")
			return
		}
		mode = st.Mode().Perm()
	} else if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// Atomically, keeping the file mode.
	tmp := full + ".boxhand.tmp"
	if err := os.WriteFile(tmp, []byte(req.Content), mode); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if err := os.Rename(tmp, full); err != nil {
		_ = os.Remove(tmp)
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": rel})
}
