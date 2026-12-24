package corpus

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestFetchPinVerify(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, "hello")
	}))
	defer srv.Close()
	ctx := context.Background()
	dir := t.TempDir()
	m := Manifest{Files: []File{{Name: "a", URL: srv.URL + "/a"}}}
	if _, err := Fetch(ctx, srv.Client(), m, dir, false, io.Discard); err == nil {
		t.Fatal("unpinned entry accepted without pin")
	}
	pinned, err := Fetch(ctx, srv.Client(), m, dir, true, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if pinned.Files[0].Size != 5 || len(pinned.Files[0].SHA256) != 64 {
		t.Fatalf("pin: %+v", pinned.Files[0])
	}
	if _, err := Fetch(ctx, srv.Client(), pinned, dir, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("HELLO"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Fetch(ctx, srv.Client(), pinned, dir, false, io.Discard); err == nil {
		t.Fatal("tampered file accepted")
	}
	// A body longer than the pinned size is refused and leaves nothing.
	short := pinned
	short.Files = []File{{Name: "b", URL: srv.URL + "/b", Size: 2, SHA256: pinned.Files[0].SHA256}}
	if _, err := Fetch(ctx, srv.Client(), short, dir, false, io.Discard); err == nil {
		t.Fatal("oversized body accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "b")); !os.IsNotExist(err) {
		t.Fatalf("oversized body left a file: %v", err)
	}
	gone := Manifest{Files: []File{{Name: "c", URL: srv.URL + "/missing"}}}
	if _, err := Fetch(ctx, srv.Client(), gone, dir, true, io.Discard); err == nil {
		t.Fatal("404 accepted")
	}
}

func TestLoadSave(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.json")
	good := Manifest{Files: []File{{Name: "a", URL: "u"}}}
	if err := Save(p, good); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil || len(got.Files) != 1 {
		t.Fatalf("Load: %v %+v", err, got)
	}
	for name, bad := range map[string]Manifest{
		"empty":     {},
		"traversal": {Files: []File{{Name: "../a", URL: "u"}}},
		"dotdot":    {Files: []File{{Name: "..", URL: "u"}}},
		"nourl":     {Files: []File{{Name: "a"}}},
		"dup":       {Files: []File{{Name: "a", URL: "u"}, {Name: "a", URL: "u"}}},
	} {
		if err := Save(p, bad); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
