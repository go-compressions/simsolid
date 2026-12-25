// Package bench times external compressors over prepared inputs, checks every
// round trip and appends one CSV row per measurement.
package bench

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-compressions/simsolid/internal/corpus"
	"github.com/go-compressions/simsolid/internal/order"
)

// Placeholders replaced in a command template.
const (
	argArchive = "{archive}"
	argInputs  = "{inputs}" // the entries of the input directory
	argInput   = "{input}"  // the single file of the input directory
)

// Tool is an external compressor. Compress runs in the input directory and
// Decompress in an empty output directory. With Stdout the output of the
// command is its result.
type Tool struct {
	Name       string
	Compress   []string
	Decompress []string
	Stdout     bool
}

// Cell is one tool applied to one input.
type Cell struct {
	Tool  Tool
	Input string
}

// ID names a cell.
func (c Cell) ID() string { return c.Tool.Name + "/" + c.Input }

var (
	xzTool = Tool{Name: "xz-9e", Stdout: true,
		Compress:   []string{"xz", "-9e", "-T1", "-c", argInput},
		Decompress: []string{"xz", "-d", "-T1", "-c", argArchive}}
	zstdTool = Tool{Name: "zstd-19-long31", Stdout: true,
		Compress:   []string{"zstd", "-19", "--long=31", "--single-thread", "-q", "-c", argInput},
		Decompress: []string{"zstd", "-d", "--long=31", "--single-thread", "-q", "-c", argArchive}}
	sevenTool = Tool{Name: "7z-mx9",
		Compress:   []string{"7zz", "a", "-t7z", "-mx9", "-ms=on", "-mmt=1", "-bd", "-y", argArchive, argInputs},
		Decompress: []string{"7zz", "x", "-mmt=1", "-bd", "-y", argArchive}}
)

func zpaqTool(method string) Tool {
	return Tool{Name: "zpaq-m" + method,
		Compress:   []string{"zpaq", "a", argArchive, argInputs, "-m" + method, "-t1"},
		Decompress: []string{"zpaq", "x", argArchive, "-t1"}}
}

func lrzipTool(name string, extra ...string) Tool {
	compress := append([]string{"lrzip", "-q", "-p", "1"}, extra...)
	return Tool{Name: name,
		Compress:   append(compress, "-o", argArchive, argInput),
		Decompress: []string{"lrzip", "-d", "-q", "-p", "1", "-o", argInput, argArchive}}
}

// Cells is the measurement matrix: every tool on every tar ordering, and the
// directory archivers also on the extracted tree. zpaq -m59 is -m5 with blocks
// of 512 MiB instead of 64 MiB; lrzip runs at its highest level and at normal
// priority.
func Cells() []Cell {
	zpaq := []Tool{zpaqTool("4"), zpaqTool("5"), zpaqTool("59")}
	lrzip := []Tool{lrzipTool("lrzip", "-L", "9", "-N", "0"), lrzipTool("lrzip-z", "-z", "-L", "9", "-N", "0")}
	archivers := append(zpaq, sevenTool)
	var cells []Cell
	for _, in := range []string{order.Version, order.Path, order.Similarity} {
		for _, t := range slices.Concat(archivers, lrzip, []Tool{xzTool, zstdTool}) {
			cells = append(cells, Cell{t, in})
		}
	}
	for _, t := range archivers {
		cells = append(cells, Cell{t, order.Tree})
	}
	return cells
}

// Row is one measurement.
type Row struct {
	Cell             string
	Round            int
	InputBytes       int64
	Size             int64
	CompressSecs     float64
	DecompressSecs   float64
	CompressRSS      int64 // bytes
	DecompressRSS    int64
	LoadBefore       float64
	LoadAfterDecoder float64
}

var header = []string{"cell", "round", "input_bytes", "size", "compress_s", "decompress_s", "compress_rss", "decompress_rss", "load_before", "load_after"}

func (r Row) record() []string {
	i := func(v int64) string { return strconv.FormatInt(v, 10) }
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }
	return []string{r.Cell, strconv.Itoa(r.Round), i(r.InputBytes), i(r.Size), f(r.CompressSecs), f(r.DecompressSecs),
		i(r.CompressRSS), i(r.DecompressRSS), f(r.LoadBefore), f(r.LoadAfterDecoder)}
}

func parseRow(rec []string) (Row, error) {
	var errs []error
	i := func(s string) int64 {
		v, err := strconv.ParseInt(s, 10, 64)
		errs = append(errs, err)
		return v
	}
	f := func(s string) float64 {
		v, err := strconv.ParseFloat(s, 64)
		errs = append(errs, err)
		return v
	}
	r := Row{Cell: rec[0], Round: int(i(rec[1])), InputBytes: i(rec[2]), Size: i(rec[3]),
		CompressSecs: f(rec[4]), DecompressSecs: f(rec[5]), CompressRSS: i(rec[6]), DecompressRSS: i(rec[7]),
		LoadBefore: f(rec[8]), LoadAfterDecoder: f(rec[9])}
	return r, errors.Join(errs...)
}

// ReadRows reads a raw result file.
func ReadRows(path string) ([]Row, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cr := csv.NewReader(bytes.NewReader(raw))
	cr.FieldsPerRecord = len(header)
	recs, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var rows []Row
	for n, rec := range recs {
		if n == 0 {
			continue
		}
		r, err := parseRow(rec)
		if err != nil {
			return nil, fmt.Errorf("%s: line %d: %w", path, n+1, err)
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func appendRow(path string, r Row) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return writeRow(f, r)
}

// rowFile is what writeRow needs of the result file.
type rowFile interface {
	io.Writer
	Stat() (fs.FileInfo, error)
}

// writeRow appends r to f, after the header if f is empty.
func writeRow(f rowFile, r Row) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	if info.Size() == 0 {
		_ = w.Write(header) // the error is kept by w and read below
	}
	_ = w.Write(r.record())
	w.Flush()
	return w.Error()
}

// Replaced by tests to reach the failure of each.
var (
	goos     = runtime.GOOS
	readLoad = func() ([]byte, error) {
		if goos == "linux" {
			return os.ReadFile("/proc/loadavg")
		}
		return exec.Command("sysctl", "-n", "vm.loadavg").Output()
	}
	mkdir = os.Mkdir
)

// LoadAverage reads the one-minute load.
func LoadAverage() (float64, error) {
	raw, err := readLoad()
	if err != nil {
		return 0, err
	}
	return parseLoad(string(raw))
}

func parseLoad(s string) (float64, error) {
	fields := strings.Fields(strings.Trim(strings.TrimSpace(s), "{}"))
	if len(fields) == 0 {
		return 0, fmt.Errorf("no load average in %q", s)
	}
	return strconv.ParseFloat(fields[0], 64)
}

// Runner measures cells.
type Runner struct {
	Inputs  string // directory holding one directory per input
	Work    string // scratch directory for archives and outputs
	Out     string // raw CSV, appended to
	Rounds  int
	MaxLoad float64 // a measurement starts only at or below this load
	Poll    time.Duration
	Load    func() (float64, error)
	Log     io.Writer
}

// waitQuiet blocks until the load is low enough and returns it.
func (r *Runner) waitQuiet(ctx context.Context) (float64, error) {
	for waiting := false; ; waiting = true {
		load, err := r.Load()
		if err != nil || load <= r.MaxLoad {
			return load, err
		}
		if !waiting {
			fmt.Fprintf(r.Log, "waiting: load %.2f above %.2f\n", load, r.MaxLoad)
		}
		select {
		case <-ctx.Done():
			return load, ctx.Err()
		case <-time.After(r.Poll):
		}
	}
}

// Run measures every cell in interleaved rounds. Measurements already present
// in the output file are not repeated.
func (r *Runner) Run(ctx context.Context, cells []Cell) error {
	done := map[string]bool{}
	rows, err := ReadRows(r.Out)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, row := range rows {
		done[row.Cell+"#"+strconv.Itoa(row.Round)] = true
	}
	for round := 1; round <= r.Rounds; round++ {
		for _, c := range cells {
			if done[c.ID()+"#"+strconv.Itoa(round)] {
				continue
			}
			row, err := r.measure(ctx, c)
			if err != nil {
				return fmt.Errorf("%s round %d: %w", c.ID(), round, err)
			}
			row.Round = round
			if err := appendRow(r.Out, row); err != nil {
				return err
			}
			fmt.Fprintf(r.Log, "%s round %d: size %d, compress %.1fs, decompress %.2fs\n",
				c.ID(), round, row.Size, row.CompressSecs, row.DecompressSecs)
		}
	}
	return nil
}

func (r *Runner) measure(ctx context.Context, c Cell) (row Row, err error) {
	row.Cell = c.ID()
	input, err := filepath.Abs(filepath.Join(r.Inputs, c.Input))
	if err != nil {
		return row, err
	}
	want, total, err := digest(input)
	if err != nil {
		return row, err
	}
	row.InputBytes = total
	entries, err := os.ReadDir(input)
	if err != nil {
		return row, err
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) == 0 {
		return row, fmt.Errorf("%s is empty", input)
	}
	work, err := filepath.Abs(r.Work)
	if err != nil {
		return row, err
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return row, err
	}
	tmp, err := os.MkdirTemp(work, "cell-")
	if err != nil {
		return row, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
	// zpaq appends to an existing archive and requires its suffix.
	archive := filepath.Join(tmp, "archive.zpaq")
	outDir := filepath.Join(tmp, "out")
	if err := mkdir(outDir, 0o755); err != nil {
		return row, err
	}
	expand := func(tmpl []string) []string {
		var args []string
		for _, a := range tmpl {
			switch a {
			case argArchive:
				args = append(args, archive)
			case argInputs:
				args = append(args, names...)
			case argInput:
				args = append(args, names[0])
			default:
				args = append(args, a)
			}
		}
		return args
	}
	stdoutFile := func(p string) string {
		if c.Tool.Stdout {
			return p
		}
		return ""
	}

	if row.LoadBefore, err = r.waitQuiet(ctx); err != nil {
		return row, err
	}
	row.CompressSecs, row.CompressRSS, err = execute(ctx, input, expand(c.Tool.Compress), stdoutFile(archive))
	if err != nil {
		return row, err
	}
	info, err := os.Stat(archive)
	if err != nil {
		return row, err
	}
	row.Size = info.Size()
	if _, err := r.waitQuiet(ctx); err != nil {
		return row, err
	}
	row.DecompressSecs, row.DecompressRSS, err = execute(ctx, outDir, expand(c.Tool.Decompress), stdoutFile(filepath.Join(outDir, names[0])))
	if err != nil {
		return row, err
	}
	if row.LoadAfterDecoder, err = r.Load(); err != nil {
		return row, err
	}
	got, _, err := digest(outDir)
	if err != nil {
		return row, err
	}
	return row, compare(want, got)
}

// execute runs one command and returns its wall time and peak resident size.
func execute(ctx context.Context, dir string, args []string, stdout string) (secs float64, rss int64, err error) {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if stdout != "" {
		f, err := os.Create(stdout)
		if err != nil {
			return 0, 0, err
		}
		defer func() { err = errors.Join(err, f.Close()) }()
		cmd.Stdout = f
	}
	start := time.Now()
	if err := cmd.Run(); err != nil {
		return 0, 0, fmt.Errorf("%s: %w: %s", strings.Join(args, " "), err, tail(stderr.String()))
	}
	secs = time.Since(start).Seconds()
	if u, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		rss = rssBytes(int64(u.Maxrss))
	}
	return secs, rss, nil
}

// rssBytes converts ru_maxrss, which Linux counts in KiB and Darwin in bytes.
func rssBytes(maxrss int64) int64 {
	if goos == "linux" {
		return maxrss * 1024
	}
	return maxrss
}

func tail(s string) string {
	return s[max(0, len(s)-500):]
}

// digest returns the SHA-256 of every regular file under dir, by relative
// path, and their total size.
func digest(dir string) (map[string]string, int64, error) {
	sums := map[string]string{}
	var total int64
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		n, sum, err := corpus.Sum(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		sums[filepath.ToSlash(rel)] = sum
		total += n
		return err
	})
	return sums, total, err
}

func compare(want, got map[string]string) error {
	if len(want) != len(got) {
		return fmt.Errorf("round trip: %d files in, %d out", len(want), len(got))
	}
	for name, sum := range want {
		if got[name] != sum {
			return fmt.Errorf("round trip: %s differs", name)
		}
	}
	return nil
}
