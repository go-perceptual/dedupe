// Command qualitybench measures a judge of picture quality against variants
// whose true order is known.
package main

import (
	"os"

	"github.com/spf13/cobra"
)

var osExit = os.Exit

// RootCmd is the command tree.
func RootCmd() *cobra.Command {
	root := &cobra.Command{Use: "qualitybench", Short: "Benchmark a picture quality judge", SilenceUsage: true}

	var dir string
	root.PersistentFlags().StringVar(&dir, "dir", "", "directory of the corpus, outside any repository")
	_ = root.MarkPersistentFlagRequired("dir")

	corpus := &cobra.Command{Use: "corpus", Short: "The original photographs"}
	var perSet int
	fetch := &cobra.Command{
		Use:   "fetch",
		Short: "Download CC0 photographs from Wikimedia Commons",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return fetchCorpus(cmd.Context(), dir, perSet, cmd.OutOrStdout())
		},
	}
	fetch.Flags().IntVar(&perSet, "per-set", 30, "photographs in each of the tune and held-out sets")
	corpus.AddCommand(fetch)

	var set string
	var detail bool
	run := &cobra.Command{
		Use:   "run",
		Short: "Judge every case and count right, wrong and uncertain",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runBench(dir, set, detail, cmd.OutOrStdout())
		},
	}
	run.Flags().StringVar(&set, "set", "tune", "subdirectory of pictures: tune or held")
	run.Flags().BoolVar(&detail, "detail", false, "print every trial with its measurements")
	root.AddCommand(corpus, run)
	return root
}

func main() {
	if err := RootCmd().Execute(); err != nil {
		osExit(1)
	}
}
