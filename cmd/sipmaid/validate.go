package main

import (
	"fmt"
	"os"

	"github.com/sipmaid/sipmaid/pkg/parser"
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
		fmt.Printf("✓ %s (%s) — %d participants, %d steps\n",
			path, name, len(td.Participants), len(td.Steps))
	}

	if hasErr {
		return fmt.Errorf("one or more files failed validation")
	}
	return nil
}
