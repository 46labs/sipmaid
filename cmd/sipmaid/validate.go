package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/validate"
	"github.com/spf13/cobra"
)

var validateCmd = &cobra.Command{
	Use:           "validate [files...]",
	Short:         "Parse and validate Mermaid test files",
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
