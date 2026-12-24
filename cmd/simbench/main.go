// Command simbench measures archivers over orderings of a near-duplicate corpus.
package main

import (
	"net/http"
	"os"
	"time"

	"github.com/go-compressions/simsolid/internal/corpus"
	"github.com/spf13/cobra"
)

var osExit = os.Exit

// RootCmd builds the simbench command tree.
func RootCmd() *cobra.Command {
	root := &cobra.Command{Use: "simbench", Short: "Measure archivers over orderings of a corpus", SilenceUsage: true}
	root.AddCommand(corpusCmd(), orderingCmd(), benchCmd())
	return root
}

func corpusCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "corpus", Short: "Manage the measurement corpus"}
	var manifest, dir string
	var pin bool
	fetch := &cobra.Command{
		Use:   "fetch",
		Short: "Download the corpus and verify it against the manifest",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, err := corpus.Load(manifest)
			if err != nil {
				return err
			}
			client := &http.Client{Timeout: 30 * time.Minute}
			out, err := corpus.Fetch(cmd.Context(), client, m, dir, pin, cmd.OutOrStdout())
			if err != nil || !pin {
				return err
			}
			return corpus.Save(manifest, out)
		},
	}
	fetch.Flags().StringVar(&manifest, "manifest", "", "manifest JSON file")
	fetch.Flags().StringVar(&dir, "dir", "", "corpus directory (outside any repository)")
	fetch.Flags().BoolVar(&pin, "pin", false, "record size and sha256 of entries that have none")
	_ = fetch.MarkFlagRequired("manifest")
	_ = fetch.MarkFlagRequired("dir")
	cmd.AddCommand(fetch)
	return cmd
}

func main() {
	if err := RootCmd().Execute(); err != nil {
		osExit(1)
	}
}
