package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/validate"
	"github.com/spf13/cobra"
)

var validateCmd = &cobra.Command{
	Use:           "validate [files...]",
	Short:         "Parse and validate Mermaid test files and plans",
	Args:          cobra.MinimumNArgs(1),
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE:          runValidate,
}

func init() {
	rootCmd.AddCommand(validateCmd)
}

func runValidate(cmd *cobra.Command, args []string) error {
	hasErr := false

	for _, path := range args {
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "✗ %s: %s\n", path, err)
			hasErr = true
			continue
		}

		if parser.IsPlan(string(data)) {
			hasErr = !validatePlan(path, data) || hasErr
			continue
		}

		td, err := parser.Parse(string(data))
		if err != nil {
			fmt.Fprintf(os.Stderr, "✗ %s: %s\n", path, err)
			hasErr = true
			continue
		}

		name := td.Name
		if name == "" {
			name = "unnamed"
		}

		valErrs := validate.Validate(td)
		if len(valErrs) > 0 {
			fmt.Fprintf(os.Stderr, "✗ %s (%s)\n", path, name)
			for _, e := range valErrs {
				fmt.Fprintf(os.Stderr, "  %s\n", e)
			}
			hasErr = true
			continue
		}
		fmt.Printf("✓ %s (%s) — %d participants, %d steps\n",
			path, name, len(td.Participants), len(td.Steps))
		for _, w := range td.Warnings {
			fmt.Printf("  warning: %s\n", w)
		}
	}

	if hasErr {
		return errors.New("one or more files failed validation")
	}
	return nil
}

// validatePlan runs a plan's preflight without the registry check, which
// needs the embedding binary's hooks.
func validatePlan(path string, data []byte) bool {
	p, err := parser.ParsePlan(string(data))
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ %s: %s\n", path, err)
		return false
	}
	name := p.Name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	entries, errs := validate.ValidatePlan(path, p, nil)
	if len(errs) > 0 {
		fmt.Fprintf(os.Stderr, "✗ %s (plan %s)\n", path, name)
		for _, e := range errs {
			fmt.Fprintf(os.Stderr, "  %s\n", e)
		}
		return false
	}
	fmt.Printf("✓ %s (plan %s) — %d entries\n", path, name, len(entries))
	for _, e := range entries {
		if e.Scenario != nil {
			for _, w := range e.Scenario.Warnings {
				fmt.Printf("  warning: %s: %s\n", e.File, w)
			}
		}
	}
	return true
}
