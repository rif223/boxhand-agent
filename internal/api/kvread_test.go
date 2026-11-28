package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rif223/tsbox/client"
	"github.com/rif223/tsbox/kvstore"
)

func writeKVFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestKVReadLayouts(t *testing.T) {
	root := t.TempDir()
	now := time.UnixMilli(2_000_000)
	// tsbox ≤ 0.3
	writeKVFile(t, filepath.Join(root, "old", "main.json"), `{"a":1,"b":"x"}`)
	// tsbox ≥ 0.4: snapshot plus journal with a set, a delete, an expired key and a torn last line
	writeKVFile(t, filepath.Join(root, "new", "v2", "main.json"),
		`{"seq":3,"entries":{"a":{"value":1,"ver":1},"b":{"value":2,"ver":2},"gone":{"value":0,"ver":3,"exp":1000}}}`)
	writeKVFile(t, filepath.Join(root, "new", "v2", "main.log"),
		`{"k":"a","v":10,"ver":4,"seq":4}`+"\n"+`{"k":"b","del":true,"seq":5}`+"\n"+
			`{"k":"ttl","v":true,"ver":6,"exp":3000000,"seq":6}`+"\n"+`{"k":"torn","v":1,"ver":7`)
	// journal only (no snapshot written yet)
	writeKVFile(t, filepath.Join(root, "new", "v2", "side.log"), `{"k":"c","v":"y","ver":1,"seq":1}`+"\n")
	// both layouts (between migrating and removing the old file): v2 wins
	writeKVFile(t, filepath.Join(root, "both", "main.json"), `{"stale":1}`)
	writeKVFile(t, filepath.Join(root, "both", "v2", "main.json"), `{"seq":1,"entries":{"fresh":{"value":1,"ver":1}}}`)
	// tsbox allows upper case in storage and script names
	writeKVFile(t, filepath.Join(root, "Shop", "v2", "Orders.json"), `{"seq":1,"entries":{"k":{"value":1,"ver":1}}}`)
	// ignored: files tsbox moved aside or is writing
	writeKVFile(t, filepath.Join(root, "new", "v2", "main.json.damaged-123"), `{`)
	writeKVFile(t, filepath.Join(root, "new", "v2", "x.json.tmp"), `{`)

	ns, err := scanKV(root)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]map[string]kvEntry{}
	for _, n := range ns {
		m, err := n.read(now)
		if err != nil {
			t.Fatalf("%s/%s: %v", n.Storage, n.Script, err)
		}
		got[n.Storage+"/"+n.Script] = m
	}
	if len(got) != 5 {
		t.Fatalf("namespaces %v", got)
	}
	keys := func(name string, want ...string) {
		t.Helper()
		m := got[name]
		if len(m) != len(want) {
			t.Fatalf("%s: keys %v, want %v", name, m, want)
		}
		for _, k := range want {
			if _, ok := m[k]; !ok {
				t.Fatalf("%s: key %q missing in %v", name, k, m)
			}
		}
	}
	keys("old/main", "a", "b")
	keys("new/main", "a", "ttl")
	keys("new/side", "c")
	keys("both/main", "fresh")
	keys("Shop/Orders", "k")
	if e := got["new/main"]["a"]; string(e.Value) != "10" || e.Version != 4 {
		t.Fatalf("a = %+v", e)
	}
	if e := got["new/main"]["ttl"]; !e.Expires.Equal(time.UnixMilli(3_000_000)) {
		t.Fatalf("ttl = %+v", e)
	}

	if n, ok, _ := kvNamespaceAt(root, "both", "main"); !ok || n.legacy != "" || n.snapshot == "" {
		t.Fatalf("kvNamespaceAt(both) = %+v, %v", n, ok)
	}
	if n, ok, _ := kvNamespaceAt(root, "old", "main"); !ok || n.legacy == "" {
		t.Fatalf("kvNamespaceAt(old) = %+v, %v", n, ok)
	}
	if !kvNameRe.MatchString("Orders") || kvNameRe.MatchString("-x") || kvNameRe.MatchString("a/b") {
		t.Fatal("kvNameRe does not match the tsbox rule")
	}
	if _, ok, err := kvNamespaceAt(root, "new", "nope"); ok || err != nil {
		t.Fatal("kvNamespaceAt found a missing namespace")
	}
}

func TestKVReadDamagedSnapshot(t *testing.T) {
	root := t.TempDir()
	writeKVFile(t, filepath.Join(root, "s", "v2", "main.json"), `{"seq":`)
	n, ok, _ := kvNamespaceAt(root, "s", "main")
	if !ok {
		t.Fatal("not found")
	}
	if _, err := n.read(time.Now()); err == nil {
		t.Fatal("damaged snapshot read without error")
	}
}

// TestKVReadFileStore reads what tsbox's own store writes, so a change of the format shows up here.
func TestKVReadFileStore(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	st := kvstore.NewFileStore(root)
	ns := kvstore.Namespace{Storage: "shop", Script: "orders"}
	set := func(key, value string, exp time.Time) {
		t.Helper()
		_, err := st.Update(ctx, ns, key, 1<<20, func(*kvstore.Entry) (*kvstore.Entry, error) {
			return &kvstore.Entry{Value: json.RawMessage(value), Expires: exp}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	set("a", `1`, time.Time{})
	set("a", `2`, time.Time{})
	set("b", `"x"`, time.Now().Add(time.Hour))
	set("c", `true`, time.Time{})
	if _, err := st.Update(ctx, ns, "c", 1<<20, func(*kvstore.Entry) (*kvstore.Entry, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}

	n, ok, _ := kvNamespaceAt(root, "shop", "orders")
	if !ok {
		t.Fatal("namespace written by kvstore.FileStore not found")
	}
	m, err := n.read(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 || string(m["a"].Value) != "2" || m["a"].Version == 0 || m["b"].Expires.IsZero() {
		t.Fatalf("read %+v", m)
	}
}

func TestKVAPIMissing(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&client.Error{Status: 404, Code: "internal", Message: "tsboxd: HTTP 404: 404 page not found"}, true}, // tsboxd before the kv API
		{&client.Error{Status: 501, Code: "not_supported"}, true},
		{&client.Error{Status: 404, Code: "not_found"}, false},
		{&client.Error{Status: 400, Code: "invalid"}, false},
		{errors.New("connection refused"), false},
	} {
		if got := kvAPIMissing(c.err); got != c.want {
			t.Errorf("%v: %v, want %v", c.err, got, c.want)
		}
	}
}
