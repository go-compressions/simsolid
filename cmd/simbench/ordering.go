package main

import (
	"path/filepath"

	"github.com/go-compressions/simsolid/internal/corpus"
	"github.com/go-compressions/simsolid/internal/order"
	"github.com/spf13/cobra"
)

func orderingCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "ordering", Short: "Prepare the inputs"}
	var manifest, dir, out string
	build := &cobra.Command{
		Use:   "build",
		Short: "Build the version, path and similarity tars and the release trees",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			m, err := corpus.Load(manifest)
			if err != nil {
				return err
			}
			var tarballs []string
			for _, f := range m.Files {
				if err := corpus.Verify(dir, f); err != nil {
					return err
				}
				tarballs = append(tarballs, filepath.Join(dir, f.Name))
			}
			return order.Build(tarballs, out)
		},
	}
	build.Flags().StringVar(&manifest, "manifest", "", "manifest JSON file")
	build.Flags().StringVar(&dir, "dir", "", "corpus directory")
	build.Flags().StringVar(&out, "out", "", "directory for the inputs")
	for _, f := range []string{"manifest", "dir", "out"} {
		_ = build.MarkFlagRequired(f)
	}
	cmd.AddCommand(build)
	return cmd
}
