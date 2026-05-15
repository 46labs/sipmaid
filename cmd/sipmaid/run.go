package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/runner"
	"github.com/46labs/sipmaid/pkg/validate"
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

		valErrs := validate.Validate(td)
		if len(valErrs) > 0 {
			for _, e := range valErrs {
				fmt.Fprintf(os.Stderr, "  validation: %s\n", e)
			}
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

		// Build address map from participant configs.
		addrMap := make(map[string]string)
		for _, p := range td.Participants {
			if p.Bind != "" {
				addrMap[p.Name] = p.Bind
			}
			if p.Target != "" {
				addrMap[p.Name] = p.Target
			}
		}

		// Start endpoints and set up target resolution.
		ctx := context.Background()
		startFailed := false
		for _, p := range td.Participants {
			ep, ok := endpoints[p.Name]
			if !ok {
				continue
			}
			if err := ep.Start(ctx, p); err != nil {
				fmt.Fprintf(os.Stderr, "✗ %s: failed to start %s: %s\n", path, p.Name, err)
				hasFailure = true
				startFailed = true
				continue
			}
			if dep, ok := ep.(*endpoint.Diago); ok {
				dep.SetTargetResolver(func(name string) string {
					return addrMap[name]
				})
			}
		}
		stopEndpoints := func() {
			for _, ep := range endpoints {
				_ = ep.Stop()
			}
		}

		if startFailed {
			stopEndpoints()
			continue
		}

		// Run the test.
		r := runner.New(td, endpoints, nil)
		result := r.Run(ctx)

		report.Console(os.Stdout, result)

		fr := convertCLIResult(result)
		md := report.RenderFunctional(fr)
		fmt.Fprint(os.Stdout, md)

		if err := os.MkdirAll("results", 0755); err == nil {
			_ = os.WriteFile(filepath.Join("results", td.Name+".md"), []byte(md), 0644)
		}

		if !result.Passed {
			hasFailure = true
		}

		stopEndpoints()
	}

	if hasFailure {
		return fmt.Errorf("one or more tests failed")
	}
	return nil
}

// convertCLIResult maps a runner.Result to a report.FunctionalResult for markdown rendering.
func convertCLIResult(r runner.Result) report.FunctionalResult {
	fr := report.FunctionalResult{
		Name:     r.Name,
		Passed:   r.Passed,
		Duration: r.Duration,
		Dialogs:  r.Dialogs,
		Error:    r.Error,
	}
	for _, s := range r.Steps {
		errStr := ""
		if s.Error != nil {
			errStr = s.Error.Error()
		}
		fr.Steps = append(fr.Steps, report.StepResult{
			Index:    s.Index,
			Dialog:   s.Dialog,
			Label:    s.Expected,
			Duration: s.Duration,
			Passed:   s.Passed,
			Error:    errStr,
		})
	}
	for _, a := range r.Assertions {
		fr.Assertions = append(fr.Assertions, report.AssertionResult{
			StepIndex: a.StepIndex,
			Dialog:    a.Dialog,
			Result:    a.Result,
		})
	}
	return fr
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
