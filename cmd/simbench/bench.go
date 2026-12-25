package main

import (
	"errors"
	"io"
	"os"
	"slices"
	"time"

	"github.com/go-compressions/simsolid/internal/bench"
	"github.com/spf13/cobra"
)

var (
	cells    = bench.Cells
	loadFunc = bench.LoadAverage
)

func benchCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "bench", Short: "Measure and report"}
	r := bench.Runner{Poll: 30 * time.Second}
	var only []string
	run := &cobra.Command{
		Use:   "run",
		Short: "Measure every tool and ordering in interleaved rounds",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			all := cells()
			if len(only) > 0 {
				all = slices.DeleteFunc(all, func(c bench.Cell) bool { return !slices.Contains(only, c.ID()) })
				if len(all) != len(only) {
					return errors.New("--cell names an unknown or repeated cell")
				}
			}
			r.Load, r.Log = loadFunc, cmd.OutOrStdout()
			return r.Run(cmd.Context(), all)
		},
	}
	run.Flags().StringVar(&r.Inputs, "inputs", "", "directory made by 'ordering build'")
	run.Flags().StringVar(&r.Work, "work", "", "scratch directory")
	run.Flags().StringVar(&r.Out, "out", "", "raw CSV, appended to; existing measurements are kept")
	run.Flags().IntVar(&r.Rounds, "rounds", 3, "rounds")
	run.Flags().Float64Var(&r.MaxLoad, "max-load", 8, "highest 1-minute load at which to measure")
	run.Flags().StringSliceVar(&only, "cell", nil, "measure only these tool/input cells")
	for _, f := range []string{"inputs", "work", "out"} {
		_ = run.MarkFlagRequired(f)
	}

	var csvOut, mdOut string
	var raw []string
	report := &cobra.Command{
		Use:   "report",
		Short: "Aggregate raw measurements into a CSV and a Markdown table",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var rows []bench.Row
			for _, path := range raw {
				more, err := bench.ReadRows(path)
				if err != nil {
					return err
				}
				rows = append(rows, more...)
			}
			sums, err := bench.Summarize(rows, cells(), bench.MinRounds)
			if err != nil {
				return err
			}
			if err := writeFile(csvOut, func(w io.Writer) error { return bench.WriteCSV(w, sums) }); err != nil {
				return err
			}
			if err := writeFile(mdOut, func(w io.Writer) error { return bench.WriteMarkdown(w, sums) }); err != nil {
				return err
			}
			return bench.WriteMarkdown(cmd.OutOrStdout(), sums)
		},
	}
	report.Flags().StringSliceVar(&raw, "in", nil, "raw CSV files, one per parallel job")
	report.Flags().StringVar(&csvOut, "csv", "", "summary CSV")
	report.Flags().StringVar(&mdOut, "markdown", "", "summary Markdown")
	for _, f := range []string{"in", "csv", "markdown"} {
		_ = report.MarkFlagRequired(f)
	}
	cmd.AddCommand(run, report)
	return cmd
}

func writeFile(path string, fill func(io.Writer) error) (err error) {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return fill(f)
}
