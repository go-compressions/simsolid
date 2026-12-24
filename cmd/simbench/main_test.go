package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := RootCmd()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.Execute()
	return out.String(), err
}

func TestCorpusFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "data")
	}))
	defer srv.Close()
	dir := t.TempDir()
	manifest := filepath.Join(dir, "m.json")
	if err := os.WriteFile(manifest, []byte(`{"files":[{"name":"x","url":"`+srv.URL+`"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, "corpus", "fetch", "--manifest", manifest, "--dir", filepath.Join(dir, "c"), "--pin")
	if err != nil || !strings.HasPrefix(out, "ok x 4 ") {
		t.Fatalf("%v %q", err, out)
	}
	// Without --pin, and after a failure, the manifest is left as it was.
	pinned, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	mine := append(pinned, "\n\n"...)
	if err := os.WriteFile(manifest, mine, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "corpus", "fetch", "--manifest", manifest, "--dir", filepath.Join(dir, "c")); err != nil {
		t.Fatalf("pinned manifest not saved: %v", err)
	}
	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "corpus", "fetch", "--manifest", manifest, "--dir", blocked, "--pin"); err == nil {
		t.Fatal("fetch into a file accepted")
	}
	if got, err := os.ReadFile(manifest); err != nil || !bytes.Equal(got, mine) {
		t.Fatalf("manifest rewritten: %v %q", err, got)
	}
	if _, err := run(t, "corpus", "fetch", "--manifest", filepath.Join(dir, "absent"), "--dir", dir); err == nil {
		t.Fatal("missing manifest accepted")
	}
}

func TestMainExit(t *testing.T) {
	defer func(old []string, ex func(int)) { os.Args, osExit = old, ex }(os.Args, osExit)
	code := 0
	osExit = func(c int) { code = c }
	os.Args = []string{"simbench", "nope"}
	main()
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
}
