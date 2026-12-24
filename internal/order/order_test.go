package order

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func noise(seed byte, n int) []byte {
	b := make([]byte, n)
	_, _ = rand.NewChaCha8([32]byte{seed}).Read(b)
	return b
}

type member struct {
	name string
	data []byte
	typ  byte
}

func rawTar(t *testing.T, members []member) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, m := range members {
		h := &tar.Header{Name: m.name, Typeflag: m.typ, Mode: 0o644}
		switch m.typ {
		case tar.TypeReg:
			h.Size = int64(len(m.data))
		case tar.TypeSymlink:
			h.Linkname = "x"
		case tar.TypeXGlobalHeader:
			h = &tar.Header{Typeflag: m.typ, PAXRecords: map[string]string{"comment": "c"}}
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(m.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gz(t *testing.T, raw []byte) string {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(raw)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "r.tar.gz")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func release(t *testing.T, top string, edit byte) (raw []byte, path string) {
	a := noise(1, 20000)
	a[10000] = edit
	raw = rawTar(t, []member{
		{typ: tar.TypeXGlobalHeader},
		{name: top + "/", typ: tar.TypeDir},
		{name: top + "/a", data: a, typ: tar.TypeReg},
		{name: top + "/b", data: noise(2, 20000), typ: tar.TypeReg},
		{name: top + "/l", typ: tar.TypeSymlink},
	})
	return raw, gz(t, raw)
}

func names(t *testing.T, p string) []string {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, h.Name)
	}
}

func TestBuild(t *testing.T) {
	raw1, p1 := release(t, "v1", 1)
	raw2, p2 := release(t, "v2", 2)
	out := t.TempDir()
	if err := Build([]string{p1, p2}, out); err != nil {
		t.Fatal(err)
	}
	concat, err := os.ReadFile(filepath.Join(out, Version, "version.tar"))
	if err != nil || !bytes.Equal(concat, append(raw1, raw2...)) {
		t.Fatalf("version.tar is not the concatenation: %v %d", err, len(concat))
	}
	want := []string{"v1/", "v2/", "v1/a", "v2/a", "v1/b", "v2/b", "v1/l", "v2/l"}
	if got := names(t, filepath.Join(out, Path, "path.tar")); !slices.Equal(got, want) {
		t.Errorf("path order %v", got)
	}
	// Each file is followed by its near-duplicate; content-free members last.
	want = []string{"v1/a", "v2/a", "v1/b", "v2/b", "v1/", "v2/", "v1/l", "v2/l"}
	if got := names(t, filepath.Join(out, Similarity, "similarity.tar")); !slices.Equal(got, want) {
		t.Errorf("similarity order %v", got)
	}
	got, err := os.ReadFile(filepath.Join(out, Tree, "v2", "b"))
	if err != nil || !bytes.Equal(got, noise(2, 20000)) {
		t.Errorf("tree: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(out, Tree, "v1", "l")); !os.IsNotExist(err) {
		t.Errorf("link extracted: %v", err)
	}
}

// buildNoCrash fails the test, rather than the whole run, when Build crashes on
// a damaged input.
func buildNoCrash(t *testing.T, in []string) (err error) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("Build crashed: %v", r)
		}
	}()
	return Build(in, t.TempDir())
}

func TestBuildRefusals(t *testing.T) {
	_, good := release(t, "v1", 1)
	notGzip := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(notGzip, []byte("plain text, not gzip"), 0o644); err != nil {
		t.Fatal(err)
	}
	full := rawTar(t, []member{{name: "v/a", data: noise(3, 3000), typ: tar.TypeReg}})
	unsafe := rawTar(t, []member{{name: "../a", data: []byte("x"), typ: tar.TypeReg}})
	for name, c := range map[string]struct {
		in   []string
		want string
	}{
		"none":        {nil, "no tarballs"},
		"absent":      {[]string{filepath.Join(t.TempDir(), "no")}, "no such file"},
		"not gzip":    {[]string{notGzip}, "gzip"},
		"bad header":  {[]string{gz(t, bytes.Repeat([]byte("z"), 2048))}, "invalid tar header"},
		"short data":  {[]string{gz(t, full[:1024])}, `member "v/a": unexpected EOF`},
		"unsafe name": {[]string{gz(t, unsafe)}, "unsafe member name"},
	} {
		err := buildNoCrash(t, c.in)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A broken gzip trailer after the end of the tar is still an error.
	raw, err := os.ReadFile(good)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-8] ^= 0xff
	bad := filepath.Join(t.TempDir(), "crc.gz")
	if err := os.WriteFile(bad, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Build([]string{bad}, t.TempDir()); !errors.Is(err, gzip.ErrChecksum) {
		t.Errorf("checksum: %v", err)
	}
}

func TestBuildBound(t *testing.T) {
	raw, p := release(t, "v1", 1)
	defer func(old int64) { maxBytes = old }(maxBytes)
	maxBytes = int64(len(raw))
	if err := Build([]string{p}, t.TempDir()); err != nil {
		t.Fatalf("at the bound: %v", err)
	}
	if err := Build([]string{p, p}, t.TempDir()); err == nil {
		t.Fatal("bound not applied")
	}
	// Padding after the end marker is read after the last member, and counts.
	padded := gz(t, append(slices.Clone(raw), make([]byte, 512)...))
	if err := Build([]string{padded}, t.TempDir()); err == nil || !strings.Contains(err.Error(), "exceed") {
		t.Errorf("padding over the bound: %v", err)
	}
}

func TestBuildUnwritable(t *testing.T) {
	_, p := release(t, "v1", 1)
	// Each output in turn is blocked by a file or directory in its place.
	for _, block := range []string{Version, Path, Similarity, "version/version.tar/x", "path/path.tar/x"} {
		out := t.TempDir()
		dest := filepath.Join(out, block)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Build([]string{p}, out); err == nil {
			t.Errorf("%s blocked: no error", block)
		}
	}
}

type failAfter struct{ n int }

func (f *failAfter) Write(p []byte) (int, error) {
	if f.n -= len(p); f.n < 0 {
		return 0, errors.New("full")
	}
	return len(p), nil
}

func TestWriteTarFailures(t *testing.T) {
	entries := []Entry{{Header: &tar.Header{Name: "a", Typeflag: tar.TypeReg, Size: 600}, Data: make([]byte, 600)}}
	// The error says which write failed, and for which member.
	for n, want := range map[int]string{0: `header of "a"`, 600: `data of "a"`, 1200: "full"} {
		if err := writeTar(&failAfter{n}, entries); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("writer failing after %d: %v", n, err)
		}
	}
}

func TestCreateRefusals(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// Under a file no directory can be made; a directory cannot be created over.
	for path, op := range map[string]string{filepath.Join(file, "x"): "mkdir", dir: "open"} {
		called := false
		err := create(path, func(io.Writer) error { called = true; return nil })
		var pe *fs.PathError
		if !errors.As(err, &pe) || pe.Op != op || called {
			t.Errorf("%s: %v (filled: %v)", op, err, called)
		}
	}
}

func TestCut(t *testing.T) {
	data := noise(4, 200000)
	var sizes []int
	for rest := data; len(rest) > 0; {
		n := cut(rest)
		sizes = append(sizes, n)
		rest = rest[n:]
	}
	for _, n := range sizes[:len(sizes)-1] {
		if n < minChunk || n > maxChunk {
			t.Fatalf("chunk of %d", n)
		}
	}
	if avg := len(data) / len(sizes); avg < 3000 || avg > 8000 {
		t.Errorf("average chunk %d", avg)
	}
	if n := cut(make([]byte, 100000)); n != maxChunk && n != minChunk {
		t.Errorf("constant input: %d", n)
	}
}

func TestSketchResemblance(t *testing.T) {
	base := noise(5, 100000)
	edited := slices.Concat(base[:50000], []byte("insert"), base[50000:])
	a, b, c := sketch(base), sketch(edited), sketch(noise(6, 100000))
	if n := matches(&a, &b); n < hashes*3/4 {
		t.Errorf("near-duplicate matches %d", n)
	}
	if n := matches(&a, &c); n > 2 {
		t.Errorf("unrelated matches %d", n)
	}
}
