package bench

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/go-compressions/simsolid/internal/order"
)

// spread is the median and the range of a series.
type spread struct{ med, lo, hi float64 }

func spreadOf(v []float64) spread {
	s := slices.Sorted(slices.Values(v))
	n := len(s)
	return spread{(s[(n-1)/2] + s[n/2]) / 2, s[0], s[n-1]}
}

// Summary is the aggregate of one cell.
type Summary struct {
	Cell       string
	Rounds     int
	Size       int64
	InputBytes int64
	Ratio      float64 // size over the best baseline size
	Compress   spread
	Decompress spread
	CompressMB float64 // MB of input per second, median
	DecodeMB   float64
	CompressRSS,
	DecompressRSS int64
	LoadMax float64 // highest 1-minute load seen around its measurements
}

func baseline(cell string) bool {
	_, in, _ := strings.Cut(cell, "/")
	return in == order.Version || in == order.Tree
}

// MinRounds is the number of rounds a reported cell needs.
const MinRounds = 3

// Summarize aggregates the rows by cell, in order of first appearance. It
// refuses rows that lack a cell of want, since the absent cell could be the
// best baseline, a cell measured in fewer than minRounds rounds, a round given
// twice, and a cell whose size changed between rounds.
func Summarize(rows []Row, want []Cell, minRounds int) ([]Summary, error) {
	var ids []string
	byCell := map[string][]Row{}
	for _, r := range rows {
		if byCell[r.Cell] == nil {
			ids = append(ids, r.Cell)
		}
		byCell[r.Cell] = append(byCell[r.Cell], r)
	}
	var missing []string
	for _, c := range want {
		if byCell[c.ID()] == nil {
			missing = append(missing, c.ID())
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("no measurement of %s", strings.Join(missing, ", "))
	}
	var short []string
	for _, id := range ids {
		rounds := map[int]bool{}
		for _, r := range byCell[id] {
			if rounds[r.Round] {
				return nil, fmt.Errorf("%s: round %d is given twice", id, r.Round)
			}
			rounds[r.Round] = true
		}
		if len(rounds) < minRounds {
			short = append(short, fmt.Sprintf("%s (%d)", id, len(rounds)))
		}
	}
	if len(short) > 0 {
		return nil, fmt.Errorf("fewer than %d rounds of %s", minRounds, strings.Join(short, ", "))
	}
	var out []Summary
	var best int64
	for _, id := range ids {
		list := byCell[id]
		s := Summary{Cell: id, Rounds: len(list), Size: list[0].Size, InputBytes: list[0].InputBytes}
		var c, d []float64
		for _, r := range list {
			if r.Size != s.Size {
				// Not fatal for archivers that store times: keep the largest.
				if diff := r.Size - s.Size; diff > s.Size/1000 || -diff > s.Size/1000 {
					return nil, fmt.Errorf("%s: size %d and %d in different rounds", id, s.Size, r.Size)
				}
				s.Size = max(s.Size, r.Size)
			}
			c = append(c, r.CompressSecs)
			d = append(d, r.DecompressSecs)
			s.CompressRSS = max(s.CompressRSS, r.CompressRSS)
			s.DecompressRSS = max(s.DecompressRSS, r.DecompressRSS)
			s.LoadMax = max(s.LoadMax, r.LoadBefore, r.LoadAfterDecoder)
		}
		s.Compress, s.Decompress = spreadOf(c), spreadOf(d)
		// The tree holds less than the tar (no headers); rates use each
		// cell's own input.
		s.CompressMB = float64(s.InputBytes) / 1e6 / s.Compress.med
		s.DecodeMB = float64(s.InputBytes) / 1e6 / s.Decompress.med
		if baseline(id) && (best == 0 || s.Size < best) {
			best = s.Size
		}
		out = append(out, s)
	}
	if best == 0 {
		return nil, errors.New("no baseline measurement")
	}
	for i := range out {
		out[i].Ratio = float64(out[i].Size) / float64(best)
	}
	return out, nil
}

// WriteCSV writes the summaries.
func WriteCSV(w io.Writer, sums []Summary) error {
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"cell", "rounds", "input_bytes", "size", "vs_best_baseline",
		"compress_s", "compress_s_min", "compress_s_max", "decompress_s", "decompress_s_min", "decompress_s_max",
		"compress_mb_s", "decompress_mb_s", "compress_rss", "decompress_rss", "load_max"})
	for _, s := range sums {
		_ = cw.Write([]string{s.Cell, fmt.Sprint(s.Rounds), fmt.Sprint(s.InputBytes), fmt.Sprint(s.Size), fmt.Sprintf("%.4f", s.Ratio),
			fmt.Sprintf("%.3f", s.Compress.med), fmt.Sprintf("%.3f", s.Compress.lo), fmt.Sprintf("%.3f", s.Compress.hi),
			fmt.Sprintf("%.3f", s.Decompress.med), fmt.Sprintf("%.3f", s.Decompress.lo), fmt.Sprintf("%.3f", s.Decompress.hi),
			fmt.Sprintf("%.2f", s.CompressMB), fmt.Sprintf("%.1f", s.DecodeMB), fmt.Sprint(s.CompressRSS), fmt.Sprint(s.DecompressRSS), fmt.Sprintf("%.2f", s.LoadMax)})
	}
	cw.Flush()
	return cw.Error()
}

// WriteMarkdown writes the summaries as a table.
func WriteMarkdown(w io.Writer, sums []Summary) error {
	var b strings.Builder
	b.WriteString("| tool / ordering | rounds | size (bytes) | vs best baseline | compress s (min–max) | decompress s (min–max) | decompress MB/s | peak RSS MB c / d | max load |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|\n")
	for _, s := range sums {
		fmt.Fprintf(&b, "| %s | %d | %d | %+.1f %% | %.1f (%.1f–%.1f) | %.2f (%.2f–%.2f) | %.0f | %d / %d | %.1f |\n",
			s.Cell, s.Rounds, s.Size, (s.Ratio-1)*100,
			s.Compress.med, s.Compress.lo, s.Compress.hi,
			s.Decompress.med, s.Decompress.lo, s.Decompress.hi,
			s.DecodeMB, s.CompressRSS/1e6, s.DecompressRSS/1e6, s.LoadMax)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
