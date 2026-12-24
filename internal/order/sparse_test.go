package order

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sparseTar is an old-GNU sparse member that stores nothing and expands to
// size bytes of zeros.
func sparseTar(name string, size int64) []byte {
	h := make([]byte, 512)
	octal := func(off int, v int64) { copy(h[off:off+12], fmt.Sprintf("%011o\x00", v)) }
	copy(h, name)
	copy(h[100:], "0000644\x00")
	octal(124, 0) // stored bytes
	octal(136, 0)
	h[156] = 'S'
	copy(h[257:], "ustar  \x00")
	octal(386, size) // one empty fragment at the end
	octal(398, 0)
	octal(483, size)
	copy(h[148:156], "        ")
	sum := 0
	for _, b := range h {
		sum += int(b)
	}
	copy(h[148:156], fmt.Sprintf("%06o\x00 ", sum))
	return append(h, make([]byte, 1024)...)
}

func TestBuildSparseBound(t *testing.T) {
	defer func(old int64) { maxBytes = old }(maxBytes)
	maxBytes = 1 << 16
	// The stream is 1.5 KiB; only the expanded size exceeds the bound.
	for name, releases := range map[string][]string{
		"one member":    {gz(t, sparseTar("v/a", 1<<30))},
		"over releases": {gz(t, sparseTar("v/a", 40000)), gz(t, sparseTar("w/a", 40000))},
	} {
		err := Build(releases, t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "exceed") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestBuildClearsTree(t *testing.T) {
	_, p := release(t, "v1", 1)
	out := t.TempDir()
	stale := filepath.Join(out, Tree, "old-release", "f")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Build([]string{p}, out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale release kept: %v", err)
	}
	// A tree that cannot be cleared is an error.
	locked := filepath.Join(out, Tree, "v1")
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	if err := Build([]string{p}, out); err == nil {
		t.Error("unremovable tree accepted")
	}
}

func TestBuildTreeConflict(t *testing.T) {
	raw := rawTar(t, []member{
		{name: "v/a", data: []byte("x"), typ: '0'},
		{name: "v/a/b", data: []byte("y"), typ: '0'},
	})
	if err := Build([]string{gz(t, raw)}, t.TempDir()); err == nil || !bytes.Contains([]byte(err.Error()), []byte("v/a")) {
		t.Errorf("file used as a directory: %v", err)
	}
}
