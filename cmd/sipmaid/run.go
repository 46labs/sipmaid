package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sipmaid/sipmaid/pkg/endpoint"
	"github.com/sipmaid/sipmaid/pkg/parser"
	"github.com/sipmaid/sipmaid/pkg/report"
	"github.com/sipmaid/sipmaid/pkg/runner"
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
	files, err := collectTestFiles(args)
	if err != nil {
		return err
	}

	if len(files) == 0 {
		return fmt.Errorf("no test files found")
	}

	tagFilter := parseTags(runTags)
	hasFailure := false

	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "✗ %s: %s\n", path, err)
			hasFailure = true
			continue
		}

		td, err := parser.Parse(string(data))
		if err != nil {
			fmt.Fprintf(os.Stderr, "✗ %s: %s\n", path, err)
			hasFailure = true
			continue
		}

		// Filter by tags if a filter is specified.
		if len(tagFilter) > 0 && !matchesTags(td.Tags, tagFilter) {
			continue
		}

		// Create diago endpoints for controlled participants.
		endpoints := make(map[string]endpoint.Endpoint)
		for _, p := range td.Participants {
			if p.IsControlled() {
				ep := endpoint.NewDiago(p.Name)
				endpoints[p.Name] = ep
			}
		}

		// Run the test.
		ctx := context.Background()
		r := runner.New(td, endpoints)
		result := r.Run(ctx)

		// Output via console reporter.
		report.Console(os.Stdout, result)

		if !result.Passed {
			hasFailure = true
		}

		// Stop all endpoints.
		for _, ep := range endpoints {
			_ = ep.Stop()
		}
	}

	if hasFailure {
		return fmt.Errorf("one or more tests failed")
	}
	return nil
}

// collectTestFiles expands directories to *.md files and returns all file paths.
func collectTestFiles(args []string) ([]string, error) {
	var files []string

	for _, arg := range args {
		info, err := os.Stat(arg)
		if err != nil {
			return nil, fmt.Errorf("cannot access %s: %w", arg, err)
		}

		if info.IsDir() {
			matches, err := filepath.Glob(filepath.Join(arg, "*.md"))
			if err != nil {
				return nil, fmt.Errorf("glob failed for %s: %w", arg, err)
			}
			files = append(files, matches...)
		} else {
			files = append(files, arg)
		}
	}

	return files, nil
}

// parseTags splits a comma-separated tag string into a slice of trimmed tags.
func parseTags(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var tags []string
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t != "" {
			tags = append(tags, t)
		}
	}
	return tags
}

// matchesTags returns true if the test has at least one tag that matches the filter.
func matchesTags(testTags, filter []string) bool {
	tagSet := make(map[string]bool, len(testTags))
	for _, t := range testTags {
		tagSet[t] = true
	}
	for _, f := range filter {
		if tagSet[f] {
			return true
		}
	}
	return false
}
