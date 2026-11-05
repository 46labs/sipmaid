package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/46labs/sipmaid"
	"github.com/spf13/cobra"
)

var (
	runTags     string
	runCPS      int
	runCalls    int
	runDuration time.Duration
	runJSON     string
	runResults  string
	runVars     []string
	runAs       []string
)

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
	runCmd.Flags().IntVar(&runCPS, "cps", 0, "override benchmark calls-per-second (0 = use test file)")
	runCmd.Flags().IntVar(&runCalls, "calls", 0, "override benchmark max call count (0 = use test file)")
	runCmd.Flags().DurationVar(&runDuration, "duration", 0, "override benchmark duration, e.g. 30s (0 = use test file)")
	runCmd.Flags().StringVar(&runJSON, "json", "", `write a machine-readable run report to this path ("-" for one prefixed line on stdout)`)
	runCmd.Flags().StringVar(&runResults, "results-dir", "results", "directory for scenario reports, plan reports and pcaps")
	runCmd.Flags().StringArrayVar(&runVars, "var", nil, "set {key} in scenarios, as key=value (repeatable; wins over plan and setup variables)")
	runCmd.Flags().StringSliceVar(&runAs, "as", nil, "run only these participants (comma-separated); the others run elsewhere, reached at their target")
	rootCmd.AddCommand(runCmd)
}

func runRun(cmd *cobra.Command, args []string) error {
	// The first SIGINT or SIGTERM stops the run, which still reports and
	// tears down; a second kills it.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)

	var opts []sipmaid.RunOption
	if runTags != "" {
		opts = append(opts, sipmaid.WithTags(sipmaid.ParseTags(runTags)...))
	}
	if runCPS > 0 {
		opts = append(opts, sipmaid.WithBenchmarkCPS(runCPS))
	}
	if runCalls > 0 {
		opts = append(opts, sipmaid.WithBenchmarkCalls(runCalls))
	}
	if runDuration > 0 {
		opts = append(opts, sipmaid.WithBenchmarkDuration(runDuration))
	}
	if runJSON != "" {
		opts = append(opts, sipmaid.WithJSON(runJSON))
	}
	if len(runVars) > 0 {
		vars, err := parseVars(runVars)
		if err != nil {
			return err
		}
		opts = append(opts, sipmaid.WithVars(vars))
	}
	if len(runAs) > 0 {
		opts = append(opts, sipmaid.WithAs(runAs...))
	}
	opts = append(opts, sipmaid.WithResultsDir(runResults))
	opts = append(opts, sipmaid.WithRegistry(sipmaid.GetRegistry()))

	return sipmaid.Run(ctx, args, opts...)
}

// parseVars reads --var key=value pairs; the value runs from the first "=".
func parseVars(pairs []string) (map[string]string, error) {
	vars := make(map[string]string, len(pairs))
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("--var %q: want key=value", kv)
		}
		vars[k] = v
	}
	return vars, nil
}
