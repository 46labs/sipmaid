// Package report provides output formatters for test results.
package report

import (
	"fmt"
	"io"
	"time"

	"github.com/sipmaid/sipmaid/pkg/runner"
)

// Console writes a human-readable test result to the given writer.
func Console(w io.Writer, result runner.Result) {
	fmt.Fprintf(w, "=== RUN   %s\n", result.Name)

	for _, sr := range result.Steps {
		if sr.Skipped {
			fmt.Fprintf(w, "  - Step %-2d: %s (skipped)\n", sr.Index+1, sr.Expected)
			continue
		}

		icon := "✓"
		if !sr.Passed {
			icon = "✗"
		}

		line := fmt.Sprintf("  %s Step %-2d: %s (%s)", icon, sr.Index+1, sr.Expected, sr.Duration.Round(time.Millisecond))
		if sr.AudioScore > 0 {
			line += fmt.Sprintf(" [audio: %.2f]", sr.AudioScore)
		}
		if sr.Error != nil {
			line += fmt.Sprintf(" [%s]", sr.Error)
		}
		fmt.Fprintln(w, line)
	}

	verdict := "PASS"
	if !result.Passed {
		verdict = "FAIL"
	}
	fmt.Fprintf(w, "--- %s  %s (%s)\n", verdict, result.Name, result.Duration.Round(time.Millisecond))
}
