package bench

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Stand-ins built from POSIX utilities.
var (
	catTool = Tool{Name: "cat", Stdout: true, Compress: []string{"cat", argInput}, Decompress: []string{"cat", argArchive}}
	cpTool  = Tool{Name: "cp", Compress: []string{"cp", "-R", argInputs, argArchive}, Decompress: []string{"cp", argArchive, "f"}}
)

func inputs(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range map[string]string{"version/f": "content", "empty/.keep/x": ""} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "none"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func runner(t *testing.T) *Runner {
	return &Runner{Inputs: inputs(t), Work: t.TempDir(), Out: filepath.Join(t.TempDir(), "raw.csv"),
		Rounds: 2, MaxLoad: 8, Poll: time.Millisecond, Log: io.Discard,
		Load: func() (float64, error) { return 1, nil }}
}

func TestRunResumes(t *testing.T) {
	r := runner(t)
	var log bytes.Buffer
	r.Log = &log
	cells := []Cell{{catTool, "version"}, {cpTool, "version"}}
	if err := r.Run(deadline(t), cells); err != nil {
		t.Fatal(err)
	}
	rows, err := ReadRows(r.Out)
	if err != nil || len(rows) != 4 {
		t.Fatalf("%v %d", err, len(rows))
	}
	got := rows[1]
	if got.Cell != "cp/version" || got.Round != 1 || got.Size != 7 || got.InputBytes != 7 || got.CompressRSS <= 0 || got.LoadBefore != 1 {
		t.Errorf("row %+v", got)
	}
	if rows[2].Cell != "cat/version" {
		t.Errorf("rounds are not interleaved: %v", rows[2].Cell)
	}
	log.Reset()
	if err := r.Run(context.Background(), cells); err != nil || log.Len() != 0 {
		t.Errorf("measured again: %v %q", err, log.String())
	}
	left, err := os.ReadDir(r.Work)
	if err != nil || len(left) != 0 {
		t.Errorf("work left: %v %v", err, left)
	}
}

func TestRunRefusals(t *testing.T) {
	boom := errors.New("boom")
	sh := func(s string) []string { return []string{"sh", "-c", s, "sh", argArchive} }
	ok := sh(`echo content >"$1"`)
	loads := func(failAt int) func() (float64, error) {
		n := 0
		return func() (float64, error) {
			if n++; n == failAt {
				return 0, boom
			}
			return 1, nil
		}
	}
	for name, c := range map[string]struct {
		compress, decompress []string
		input, want          string
		stdout               bool
		setup                func(*Runner)
	}{
		"no input":        {input: "absent", want: "no such file"},
		"empty input":     {input: "none", want: "is empty"},
		"compress fails":  {compress: sh("echo why >&2; exit 3"), want: "why"},
		"no archive":      {compress: sh("true"), want: "no such file"},
		"decompress fail": {compress: ok, decompress: sh("exit 4"), want: "exit status 4"},
		"wrong content":   {compress: ok, decompress: sh("echo CONTENT >f"), want: "f differs"},
		"extra file":      {compress: ok, decompress: sh("printf content >f; echo >g"), want: "1 files in, 2 out"},
		"load 1":          {want: "boom", setup: func(r *Runner) { r.Load = loads(1) }},
		"load 2":          {compress: ok, want: "boom", setup: func(r *Runner) { r.Load = loads(2) }},
		"load 3":          {compress: ok, decompress: sh("printf content >f"), want: "boom", setup: func(r *Runner) { r.Load = loads(3) }},
		"bad raw file": {want: "wrong number of fields", setup: func(r *Runner) {
			_ = os.WriteFile(r.Out, []byte("a,b\n"), 0o644)
		}},
		"unwritable raw": {compress: ok, decompress: sh("printf content >f"), want: "no such file", setup: func(r *Runner) {
			r.Out = filepath.Join(r.Out, "no", "raw.csv")
		}},
		"work is a file": {want: "not a directory", setup: func(r *Runner) {
			r.Work = filepath.Join(r.Inputs, "version", "f")
		}},
		"stdout unwritable": {compress: sh("true"), stdout: true, want: "no such file", setup: func(r *Runner) {
			// The work directory vanishes while waiting for a quiet machine.
			r.Load = func() (float64, error) { return 1, os.RemoveAll(r.Work) }
		}},
	} {
		r := runner(t)
		if c.setup != nil {
			c.setup(r)
		}
		if c.input == "" {
			c.input = "version"
		}
		if c.compress == nil {
			c.compress = ok
		}
		// A step which wrongly succeeds must reach the end of the run.
		if c.decompress == nil {
			c.decompress = sh("printf content >f")
		}
		err := caught(t, func() error {
			return r.Run(deadline(t), []Cell{{Tool{Name: "t", Compress: c.compress, Decompress: c.decompress, Stdout: c.stdout}, c.input}})
		})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWaitQuiet(t *testing.T) {
	r := runner(t)
	var log bytes.Buffer
	n := 0
	r.Log = &log
	r.Load = func() (float64, error) { n++; return float64(11 - n), nil }
	load, err := r.waitQuiet(deadline(t))
	if err != nil || load != 8 || n != 3 {
		t.Errorf("%v %v after %d", load, err, n)
	}
	if strings.Count(log.String(), "waiting") != 1 {
		t.Errorf("log %q", log.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Poll = time.Hour
	r.Load = func() (float64, error) { return 99, nil }
	if _, err := r.waitQuiet(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("cancel: %v", err)
	}
}

func TestLoad(t *testing.T) {
	for in, want := range map[string]float64{"{ 1.50 2 3 }\n": 1.5, "0.25 0.5 1 2/3 4\n": 0.25} {
		if got, err := parseLoad(in); err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	if got, err := LoadAverage(); err != nil || got < 0 {
		t.Errorf("LoadAverage: %v %v", got, err)
	}
}

func TestReadRowsRefusals(t *testing.T) {
	p := filepath.Join(t.TempDir(), "r.csv")
	good := Row{Cell: "c", Round: 1, InputBytes: 2, Size: 3, CompressSecs: 4, DecompressSecs: 5, CompressRSS: 6, DecompressRSS: 7, LoadBefore: 8, LoadAfterDecoder: 9}
	if err := appendRow(p, good); err != nil {
		t.Fatal(err)
	}
	rows, err := ReadRows(p)
	if err != nil || !slices.Equal(rows, []Row{good}) {
		t.Fatalf("%v %+v", err, rows)
	}
	for field := 1; field < len(header); field++ {
		rec := good.record()
		rec[field] = "x"
		bad := strings.Join(header, ",") + "\n" + strings.Join(rec, ",") + "\n"
		if err := os.WriteFile(p, []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadRows(p); !errors.Is(err, strconv.ErrSyntax) {
			t.Errorf("field %d: %v", field, err)
		}
	}
}

func TestSummarize(t *testing.T) {
	round := 0
	row := func(cell string, size int64, secs float64) Row {
		round++
		return Row{Cell: cell, Round: round, InputBytes: 4e6, Size: size, CompressSecs: secs, DecompressSecs: secs, CompressRSS: size, DecompressRSS: size}
	}
	sums, err := Summarize([]Row{
		row("a/version", 1000, 3), row("b/path", 500, 1), row("a/version", 1001, 1), row("c/tree", 800, 1), row("a/version", 1000, 2),
	}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	a, b := sums[0], sums[1]
	if a.Rounds != 3 || a.Size != 1001 || a.Compress != (spread{2, 1, 3}) || a.DecodeMB != 2 || a.CompressRSS != 1001 {
		t.Errorf("a %+v", a)
	}
	// The reordered input is not a baseline, although it is the smallest.
	if b.Ratio != 0.625 || sums[2].Ratio != 1 {
		t.Errorf("ratios %v %v", b.Ratio, sums[2].Ratio)
	}
	if got := spreadOf([]float64{4, 1}); got != (spread{2.5, 1, 4}) {
		t.Errorf("even median %+v", got)
	}
	for name, rows := range map[string][]Row{
		"no baseline": {row("b/path", 1, 1)},
		"larger":      {row("a/version", 1000, 1), row("a/version", 1002, 1)},
		"smaller":     {row("a/version", 1002, 1), row("a/version", 1000, 1)},
	} {
		if _, err := Summarize(rows, nil, 0); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	noisy, calm := row("a/version", 1, 1), row("a/version", 1, 1)
	calm.Round = noisy.Round + 1
	noisy.LoadBefore, calm.LoadAfterDecoder = 3, 7.5
	if got, err := Summarize([]Row{noisy, calm}, nil, 0); err != nil || got[0].LoadMax != 7.5 {
		t.Errorf("load max: %v %+v", err, got)
	}
	var md, csv bytes.Buffer
	if err := errors.Join(WriteMarkdown(&md, sums), WriteCSV(&csv, sums)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "| b/path | 1 | 500 | -37.5 % |") || !strings.Contains(csv.String(), "b/path,1,4000000,500,0.6250,") {
		t.Errorf("%s\n%s", md.String(), csv.String())
	}
}

func TestSummarizeMissingCells(t *testing.T) {
	cell := func(tool, in string) Cell { return Cell{Tool{Name: tool}, in} }
	want := []Cell{cell("a", "version"), cell("a", "path"), cell("b", "tree")}
	rows := []Row{{Cell: "a/version", Size: 1}}
	_, err := Summarize(rows, want, 0)
	if err == nil || err.Error() != "no measurement of a/path, b/tree" {
		t.Errorf("missing cells: %v", err)
	}
	rows = append(rows, Row{Cell: "a/path", Size: 1}, Row{Cell: "b/tree", Size: 1})
	if _, err := Summarize(rows, want, 0); err != nil {
		t.Errorf("complete matrix: %v", err)
	}
}

func TestSummarizeShortCells(t *testing.T) {
	row := func(cell string, round int) Row { return Row{Cell: cell, Round: round, Size: 1} }
	rows := []Row{
		row("a/version", 1), row("a/version", 2), row("a/version", 3),
		row("a/path", 1), row("a/path", 2),
		row("b/tree", 1),
	}
	_, err := Summarize(rows, nil, MinRounds)
	if err == nil || err.Error() != "fewer than 3 rounds of a/path (2), b/tree (1)" {
		t.Errorf("short cells: %v", err)
	}
	if _, err := Summarize(rows[:3], nil, MinRounds); err != nil {
		t.Errorf("three rounds: %v", err)
	}
	// The same raw file given twice must not count as more measurements.
	_, err = Summarize(append(rows[:3:3], rows[:3]...), nil, MinRounds)
	if err == nil || err.Error() != "a/version: round 1 is given twice" {
		t.Errorf("repeated rounds: %v", err)
	}
}

func TestCells(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range Cells() {
		if seen[c.ID()] {
			t.Errorf("%s twice", c.ID())
		}
		seen[c.ID()] = true
	}
	// Every tool on every ordering: a tool left out of a reordered input could
	// hide the baseline that closes the gap.
	for _, tool := range []string{"zpaq-m4", "zpaq-m5", "zpaq-m59", "7z-mx9", "lrzip", "lrzip-z", "xz-9e", "zstd-19-long31"} {
		for _, in := range []string{"version", "path", "similarity"} {
			if !seen[tool+"/"+in] {
				t.Errorf("%s/%s missing", tool, in)
			}
		}
	}
	for _, tool := range []string{"zpaq-m4", "zpaq-m5", "zpaq-m59", "7z-mx9"} {
		if !seen[tool+"/tree"] {
			t.Errorf("%s/tree missing", tool)
		}
	}
	if len(seen) != 28 {
		t.Errorf("%d cells", len(seen))
	}
}
