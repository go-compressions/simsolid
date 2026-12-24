package corpus

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadSumVerifyErrors(t *testing.T) {
	dir := t.TempDir()
	absent := filepath.Join(dir, "absent")
	if _, err := Load(absent); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Load absent: %v", err)
	}
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	var syntax *json.SyntaxError
	if _, err := Load(broken); !errors.As(err, &syntax) {
		t.Errorf("Load broken: %v", err)
	}
	if err := Save(filepath.Join(absent, "m.json"), Manifest{}); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Save: %v", err)
	}
	if _, _, err := Sum(absent); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Sum absent: %v", err)
	}
	if _, _, err := Sum(dir); err == nil {
		t.Error("Sum of a directory")
	}
	if err := Verify(dir, File{Name: "absent"}); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Verify absent: %v", err)
	}
}

func TestDownloadErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/truncated" {
			w.Header().Set("Content-Length", "10")
		}
		io.WriteString(w, "hello")
	}))
	defer srv.Close()
	ctx := context.Background()
	dir := t.TempDir()
	// A refusal that is deleted lets the code run into a nil value: that is
	// reported as a failure of the case, not as a crash of the suite.
	get := func(u, dest string) (err error) {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("download %s crashed: %v", u, r)
			}
		}()
		return download(ctx, srv.Client(), File{Name: "a", URL: u}, dest, 100)
	}
	// An unpinned download has no digest to fail on: only the bound stops it.
	over := filepath.Join(dir, "over")
	if err := download(ctx, srv.Client(), File{Name: "over", URL: srv.URL}, over, 4); err == nil || !strings.Contains(err.Error(), "more than 4 bytes") {
		t.Errorf("over the bound: %v", err)
	}
	if _, err := os.Stat(over); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("over the bound left a file: %v", err)
	}
	var uerr *url.Error
	if err := get("://", filepath.Join(dir, "a")); !errors.As(err, &uerr) || uerr.Op != "parse" {
		t.Errorf("bad url: %v", err)
	}
	if err := get("http://127.0.0.1:0/a", filepath.Join(dir, "a")); !errors.As(err, &uerr) || uerr.Op != "Get" {
		t.Errorf("unreachable: %v", err)
	}
	if err := get(srv.URL+"/a", filepath.Join(dir, "no", "a")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no destination directory: %v", err)
	}
	if err := get(srv.URL+"/truncated", filepath.Join(dir, "a")); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("truncated body: %v", err)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("left %v %v", left, err)
	}
}

func TestFetchErrors(t *testing.T) {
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
	fetch := func(dir string, files ...File) error {
		_, err := Fetch(ctx, srv.Client(), Manifest{Files: files}, dir, true, io.Discard)
		return err
	}
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fetch(plain); err == nil {
		t.Error("a file taken for a directory")
	}
	if err := fetch(dir, File{Name: "c", URL: srv.URL + "/missing"}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("404: %v", err)
	}
	var perr *fs.PathError
	long := strings.Repeat("n", 300)
	if err := fetch(dir, File{Name: long, URL: srv.URL}); !errors.As(err, &perr) || perr.Op != "stat" {
		t.Errorf("stat: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fetch(dir, File{Name: "sub", URL: srv.URL}); err == nil {
		t.Error("a directory pinned")
	}
	// A wrong body is refused before it takes the file's name.
	wrong := File{Name: "w", URL: srv.URL, Size: 5, SHA256: strings.Repeat("0", 64)}
	if err := fetch(dir, wrong); err == nil || !strings.Contains(err.Error(), "manifest says") {
		t.Errorf("wrong digest: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "w")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("wrong digest left a file: %v", err)
	}
}
