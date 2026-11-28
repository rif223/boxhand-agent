package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Read-only view of the kv files of a tsbox daemon below <state>/kv. Two layouts exist:
//
//   - tsbox ≤ 0.3: <storage>/<script>.json, a plain key → value object.
//   - tsbox ≥ 0.4: <storage>/v2/<script>.json, a snapshot {seq, entries: {key: {value, ver, exp}}}, plus a
//     journal <storage>/v2/<script>.log with one JSON line per change since the snapshot.
//
// tsbox migrates a namespace to v2 on its first access and then removes the old file. The agent only reads:
// it never migrates, compacts or truncates, because the daemon owns these files and may write them at the
// same time. tsbox's own kvstore.FileStore must not be used here for that reason.

// kvNameRe is what tsbox allows for storage areas and script names (upper case included).
var kvNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

// maxKVFile is the largest snapshot, journal or old file that is read.
const maxKVFile = 2 << 20

// kvNamespace is the data of one script in one storage area as found on disk.
type kvNamespace struct {
	Storage, Script string
	snapshot        string // v2 snapshot; "" for the old layout
	journal         string // v2 journal
	legacy          string // file of tsbox ≤ 0.3
}

type kvEntry struct {
	Value   json.RawMessage
	Version uint64
	Expires time.Time
}

// kvSnapshot is a v2 snapshot.
type kvSnapshot struct {
	Seq     uint64 `json:"seq"`
	Entries map[string]struct {
		Value   json.RawMessage `json:"value"`
		Version uint64          `json:"ver"`
		Expires int64           `json:"exp,omitempty"` // Unix milliseconds
	} `json:"entries"`
}

// kvJournalLine is a line of a v2 journal: a set (V, Ver, Exp) or a delete (Del).
type kvJournalLine struct {
	K   string          `json:"k"`
	V   json.RawMessage `json:"v,omitempty"`
	Ver uint64          `json:"ver,omitempty"`
	Exp int64           `json:"exp,omitempty"`
	Del bool            `json:"del,omitempty"`
}

// scanKV lists the namespaces below root. A namespace present in both layouts (between writing the v2
// snapshot and removing the old file) counts as v2.
func scanKV(root string) ([]kvNamespace, error) {
	storages, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var out []kvNamespace
	for _, st := range storages {
		if !st.IsDir() || !kvNameRe.MatchString(st.Name()) {
			continue
		}
		dir := filepath.Join(root, st.Name())
		found := map[string]*kvNamespace{}
		var order []string
		get := func(script string) *kvNamespace {
			n, ok := found[script]
			if !ok {
				n = &kvNamespace{Storage: st.Name(), Script: script}
				found[script] = n
				order = append(order, script)
			}
			return n
		}
		if v2, err := os.ReadDir(filepath.Join(dir, "v2")); err == nil {
			for _, f := range v2 {
				name := f.Name()
				if f.IsDir() {
					continue
				}
				if s, ok := strings.CutSuffix(name, ".json"); ok && kvNameRe.MatchString(s) {
					get(s).snapshot = filepath.Join(dir, "v2", name)
				} else if s, ok := strings.CutSuffix(name, ".log"); ok && kvNameRe.MatchString(s) {
					get(s).journal = filepath.Join(dir, "v2", name)
				}
			}
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if s, ok := strings.CutSuffix(f.Name(), ".json"); ok && !f.IsDir() && kvNameRe.MatchString(s) {
				n := get(s)
				if n.snapshot == "" && n.journal == "" {
					n.legacy = filepath.Join(dir, f.Name())
				}
			}
		}
		for _, s := range order {
			out = append(out, *found[s])
		}
	}
	return out, nil
}

// kvNamespaceAt returns the namespace of one script; found is false if it has no files. An error other than
// a missing file (e.g. no permission on <state>/kv) is returned as such.
func kvNamespaceAt(root, storage, script string) (n kvNamespace, found bool, err error) {
	n = kvNamespace{Storage: storage, Script: script}
	exists := func(p string) (bool, error) {
		_, err := os.Stat(p)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return err == nil, err
	}
	snap := filepath.Join(root, storage, "v2", script+".json")
	journal := filepath.Join(root, storage, "v2", script+".log")
	legacy := filepath.Join(root, storage, script+".json")
	hasSnap, err := exists(snap)
	if err != nil {
		return n, false, err
	}
	hasJournal, err := exists(journal)
	if err != nil {
		return n, false, err
	}
	if hasSnap || hasJournal {
		if hasSnap {
			n.snapshot = snap
		}
		if hasJournal {
			n.journal = journal
		}
		return n, true, nil
	}
	hasLegacy, err := exists(legacy)
	if err != nil || !hasLegacy {
		return n, false, err
	}
	n.legacy = legacy
	return n, true, nil
}

// files returns the files of the namespace.
func (n kvNamespace) files() []string {
	var out []string
	for _, p := range []string{n.snapshot, n.journal, n.legacy} {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// stat returns the size of all files and the newest modification time.
func (n kvNamespace) stat() (size int64, modified time.Time) {
	for _, p := range n.files() {
		if fi, err := os.Stat(p); err == nil {
			size += fi.Size()
			if fi.ModTime().After(modified) {
				modified = fi.ModTime()
			}
		}
	}
	return size, modified
}

var errKVTooLarge = errors.New("storage area is larger than 2 MiB")

// readFile reads a kv file; a missing file reads as empty.
func readKVFile(path string) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if fi.Size() > maxKVFile {
		return nil, errKVTooLarge
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) { // removed meanwhile (migration or compaction)
		return nil, nil
	}
	return b, err
}

// read returns the unexpired entries of the namespace.
func (n kvNamespace) read(now time.Time) (map[string]kvEntry, error) {
	out := map[string]kvEntry{}
	if n.legacy != "" {
		b, err := readKVFile(n.legacy)
		if err != nil {
			return nil, err
		}
		if len(b) == 0 {
			return out, nil
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("invalid kv file: %w", err)
		}
		for k, v := range m {
			out[k] = kvEntry{Value: v}
		}
		return out, nil
	}

	snap, err := readKVFile(n.snapshot)
	if err != nil {
		return nil, err
	}
	journal, err := readKVFile(n.journal)
	if err != nil {
		return nil, err
	}
	if len(snap) > 0 {
		var f kvSnapshot
		if err := json.Unmarshal(snap, &f); err != nil {
			return nil, fmt.Errorf("invalid kv snapshot: %w", err)
		}
		for k, e := range f.Entries {
			out[k] = kvEntry{Value: e.Value, Version: e.Version, Expires: unixMilli(e.Expires)}
		}
	}
	// Like tsbox: a line without its newline or not readable (cut off by a crash or still being written)
	// ends the replay.
	for len(journal) > 0 {
		i := bytes.IndexByte(journal, '\n')
		if i < 0 {
			break
		}
		var l kvJournalLine
		if json.Unmarshal(journal[:i], &l) != nil || (!l.Del && len(l.V) == 0) {
			break
		}
		if l.Del {
			delete(out, l.K)
		} else {
			out[l.K] = kvEntry{Value: l.V, Version: l.Ver, Expires: unixMilli(l.Exp)}
		}
		journal = journal[i+1:]
	}
	for k, e := range out {
		if !e.Expires.IsZero() && !now.Before(e.Expires) {
			delete(out, k)
		}
	}
	return out, nil
}

func unixMilli(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}
