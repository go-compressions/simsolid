package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-compressions/simsolid/internal/corpus"
)

// fixture writes a one-release corpus and its manifest.
func fixture(t *testing.T) (manifest, dir string) {
	t.Helper()
	dir = t.TempDir()
	f, err := os.Create(filepath.Join(dir, "r.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "v1/a", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2})
	_, _ = tw.Write([]byte("hi"))
	for _, c := range []interface{ Close() error }{tw, gz, f} {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	size, sum, err := corpus.Sum(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	manifest = filepath.Join(dir, "m.json")
	m := corpus.Manifest{Files: []corpus.File{{Name: "r.tar.gz", URL: "u", Size: size, SHA256: sum}}}
	if err := corpus.Save(manifest, m); err != nil {
		t.Fatal(err)
	}
	return manifest, dir
}

func TestOrderingBuild(t *testing.T) {
	manifest, dir := fixture(t)
	in := filepath.Join(t.TempDir(), "in")
	build := []string{"ordering", "build", "--manifest", manifest, "--dir", dir, "--out", in}
	if out, err := run(t, build...); err != nil {
		t.Fatal(err, out)
	}
	if _, err := os.Stat(filepath.Join(in, "similarity", "similarity.tar")); err != nil {
		t.Fatal(err)
	}
	absent := filepath.Join(in, "no", "file")
	if _, err := run(t, "ordering", "build", "--manifest", absent, "--dir", dir, "--out", in); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "r.tar.gz"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, build...); err == nil || !strings.Contains(err.Error(), "manifest says") {
		t.Errorf("tampered corpus: %v", err)
	}
}
