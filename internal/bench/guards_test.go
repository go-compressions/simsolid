package bench

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// deadline bounds a test, so that a wait which never ends is a failed case.
func deadline(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// caught runs f and reports a crash as an error, not as the end of the suite.
func caught(t *testing.T, f func() error) (err error) {
	t.Helper()
	defer func() {
		if p := recover(); p != nil {
			t.Errorf("panic: %v", p)
		}
	}()
	return f()
}

func pathError(t *testing.T, err error, op string) *fs.PathError {
	t.Helper()
	var pe *fs.PathError
	if !errors.As(err, &pe) || pe.Op != op {
		t.Errorf("want a %s failure, got %v", op, err)
		return &fs.PathError{}
	}
	return pe
}

func TestReadRowsFailures(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadRows(filepath.Join(dir, "absent")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("absent: %v", err)
	}
	p := filepath.Join(dir, "short.csv")
	if err := os.WriteFile(p, []byte("a,b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRows(p); !errors.Is(err, csv.ErrFieldCount) {
		t.Errorf("short: %v", err)
	}
}

type noStat struct{ written int }

func (n *noStat) Stat() (fs.FileInfo, error)  { return nil, errBoom }
func (n *noStat) Write(p []byte) (int, error) { n.written += len(p); return len(p), nil }

var errBoom = errors.New("boom")

func TestWriteRowUnknownSize(t *testing.T) {
	f := &noStat{}
	err := caught(t, func() error { return writeRow(f, Row{}) })
	if !errors.Is(err, errBoom) || f.written != 0 {
		t.Errorf("%v, %d bytes written", err, f.written)
	}
}

func TestLoadFailures(t *testing.T) {
	saved := readLoad
	t.Cleanup(func() { readLoad = saved })
	readLoad = func() ([]byte, error) { return nil, errBoom }
	if _, err := LoadAverage(); !errors.Is(err, errBoom) {
		t.Errorf("unreadable: %v", err)
	}
	err := caught(t, func() error { _, err := parseLoad("{ }"); return err })
	if err == nil || !strings.Contains(err.Error(), "no load average") {
		t.Errorf("empty: %v", err)
	}
}

// The darwin branches are run here too: CI has no macOS job.
func TestDarwinBranches(t *testing.T) {
	saved := goos
	t.Cleanup(func() { goos = saved })
	// execute must convert what the kernel reports: the same command reads
	// about 1024 times larger when ru_maxrss is taken to be in KiB.
	peak := func(os string) int64 {
		goos = os
		_, rss, err := execute(deadline(t), t.TempDir(), []string{"true"}, "")
		if err != nil {
			t.Fatal(err)
		}
		return rss
	}
	if raw, scaled := peak("darwin"), peak("linux"); raw <= 0 || scaled < 100*raw {
		t.Errorf("peak rss %d as bytes, %d as KiB", raw, scaled)
	}
	dir := t.TempDir()
	fake := "#!/bin/sh\n[ \"$*\" = \"-n vm.loadavg\" ] && echo '{ 1.50 2.00 3.00 }'\n"
	if err := os.WriteFile(filepath.Join(dir, "sysctl"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	goos = "darwin"
	if got, err := LoadAverage(); err != nil || got != 1.5 {
		t.Errorf("darwin load: %v %v", got, err)
	}
	if got := rssBytes(2048); got != 2048 {
		t.Errorf("darwin rss: %d", got)
	}
	goos = "linux"
	if got := rssBytes(2048); got != 2048*1024 {
		t.Errorf("linux rss: %d", got)
	}
}

// measureError runs one cell and returns what stopped it.
func measureError(t *testing.T, r *Runner, input string) error {
	t.Helper()
	tool := Tool{Name: "t",
		Compress:   []string{"sh", "-c", `echo content >"$1"`, "sh", argArchive},
		Decompress: []string{"sh", "-c", "printf content >f"}}
	return caught(t, func() error {
		_, err := r.measure(deadline(t), Cell{tool, input})
		return err
	})
}

// lostDirectory makes the working directory one that no longer has a name.
func lostDirectory(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Getwd(); err == nil {
		t.Skip("this system still names a removed directory")
	}
}

func TestMeasureNoWorkingDirectory(t *testing.T) {
	for name, set := range map[string]func(*Runner){
		"inputs": func(r *Runner) { r.Inputs = "inputs" },
		"work":   func(r *Runner) { r.Work = "work" },
	} {
		t.Run(name, func(t *testing.T) {
			r := runner(t)
			set(r)
			lostDirectory(t)
			err := measureError(t, r, "version")
			if err == nil || !strings.HasPrefix(err.Error(), "getwd: ") {
				t.Errorf("%v", err)
			}
		})
	}
}

func TestMeasureFailingSteps(t *testing.T) {
	r := runner(t)
	pathError(t, measureError(t, r, "absent"), "lstat")
	if err := measureError(t, r, "version/f"); !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("input is a file: %v", err)
	}

	r = runner(t)
	r.Work = filepath.Join(r.Inputs, "version", "f")
	if pe := pathError(t, measureError(t, r, "version"), "mkdir"); pe.Path != r.Work {
		t.Errorf("work is a file: %q", pe.Path)
	}

	saved := mkdir
	t.Cleanup(func() { mkdir = saved })
	mkdir = func(string, fs.FileMode) error { return errBoom }
	if err := measureError(t, runner(t), "version"); !errors.Is(err, errBoom) {
		t.Errorf("no output directory: %v", err)
	}
}

func TestMeasureNoScratch(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc")
	}
	t.Chdir(t.TempDir())
	r := runner(t)
	r.Work = "/proc"
	err := measureError(t, r, "version")
	var pe *fs.PathError
	if !errors.As(err, &pe) || !strings.HasPrefix(pe.Path, "/proc/cell-") {
		t.Errorf("%v", err)
	}
}

func TestDigestUnreadableFile(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc")
	}
	// A regular file which opens and cannot be read, whoever asks.
	pathError(t, func() error { _, _, err := digest("/proc/self/mem"); return err }(), "read")
}

func TestExecuteNoOutputFile(t *testing.T) {
	dir := t.TempDir()
	err := caught(t, func() error {
		_, _, err := execute(deadline(t), dir, []string{"true"}, filepath.Join(dir, "no", "out"))
		return err
	})
	pathError(t, err, "open")
}

func TestRunOutputRemoved(t *testing.T) {
	r := runner(t)
	r.Log = io.Discard
	tool := Tool{Name: "t",
		Compress:   []string{"sh", "-c", `echo content >"$1"`, "sh", argArchive},
		Decompress: []string{"sh", "-c", `rmdir "$PWD"`}}
	err := caught(t, func() error { return r.Run(deadline(t), []Cell{{tool, "version"}}) })
	pathError(t, err, "lstat")
}
