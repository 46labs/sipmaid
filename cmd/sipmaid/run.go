package main

import (
	"context"

	"github.com/46labs/sipmaid"
	"github.com/spf13/cobra"
)

var runTags string

var runCmd = &cobra.Command{
	Use:           "run [files/dirs...]",
	Short:         "Run SIP tests defined in Mermaid sequence diagrams",
	Args:          cobra.MinimumNArgs(1),
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE:          runRun,
}

func init() {
	runCmd.Flags().StringVar(&runTags, "tags", "", "comma-separated tags to filter tests")
	rootCmd.AddCommand(runCmd)
}

func runRun(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	var opts []sipmaid.RunOption
	if runTags != "" {
		opts = append(opts, sipmaid.WithTags(sipmaid.ParseTags(runTags)...))
	}
	opts = append(opts, sipmaid.WithRegistry(sipmaid.GetRegistry()))

	return sipmaid.Run(ctx, args, opts...)
}
