package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-compressions/simsolid/internal/bench"
)

func TestBenchRunAndReport(t *testing.T) {
	defer func(c func() []bench.Cell, l func() (float64, error)) { cells, loadFunc = c, l }(cells, loadFunc)
	cat := bench.Tool{Name: "cat", Stdout: true, Compress: []string{"cat", "{input}"}, Decompress: []string{"cat", "{archive}"}}
	cells = func() []bench.Cell { return []bench.Cell{{Tool: cat, Input: "version"}, {Tool: cat, Input: "path"}} }
	loadFunc = func() (float64, error) { return 0, nil }

	manifest, dir := fixture(t)
	work := t.TempDir()
	in, raw := filepath.Join(work, "in"), filepath.Join(work, "raw.csv")
	csv, md := filepath.Join(work, "s.csv"), filepath.Join(work, "s.md")
	if out, err := run(t, "ordering", "build", "--manifest", manifest, "--dir", dir, "--out", in); err != nil {
		t.Fatal(err, out)
	}
	bin := []string{"bench", "run", "--inputs", in, "--work", work, "--out", raw, "--rounds", "1"}
	out, err := run(t, append(bin, "--cell", "cat/path")...)
	if err != nil || strings.Contains(out, "cat/version") {
		t.Fatal(err, out)
	}
	if _, err := run(t, append(bin, "--cell", "cat/nope")...); err == nil {
		t.Fatal("unknown cell accepted")
	}
	if _, err := run(t, "bench", "report", "--in", raw, "--csv", csv, "--markdown", md); err == nil || !strings.Contains(err.Error(), "cat/version") {
		t.Fatalf("report of a partial matrix: %v", err)
	}
	if out, err := run(t, bin...); err != nil || !strings.Contains(out, "cat/version round 1") {
		t.Fatal(err, out)
	}
	report := []string{"bench", "report", "--in", raw, "--csv", csv, "--markdown", md}
	if _, err := run(t, report...); err == nil || !strings.Contains(err.Error(), "fewer than 3 rounds of cat/path (1), cat/version (1)") {
		t.Fatalf("report of one round: %v", err)
	}
	if out, err := run(t, append(bin, "--rounds", "3")...); err != nil {
		t.Fatal(err, out)
	}
	out, err = run(t, report...)
	if err != nil || !strings.Contains(out, "| cat/version |") {
		t.Fatal(err, out)
	}
	for _, p := range []string{csv, md} {
		if b, err := os.ReadFile(p); err != nil || !strings.Contains(string(b), "cat/version") {
			t.Errorf("%s: %v", p, err)
		}
	}

	// Refusals.
	absent := filepath.Join(work, "no", "file")
	for name, c := range map[string][3]string{
		"input":    {absent, csv, md},
		"csv":      {raw, absent, md},
		"markdown": {raw, csv, absent},
	} {
		// The error is that of the path that is missing, not of what would
		// have followed had it been ignored.
		if _, err := run(t, "bench", "report", "--in", c[0], "--csv", c[1], "--markdown", c[2]); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v", name, err)
		}
	}
	empty := filepath.Join(work, "empty.csv")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "bench", "report", "--in", empty, "--csv", csv, "--markdown", md); err == nil {
		t.Error("report of nothing accepted")
	}
}
