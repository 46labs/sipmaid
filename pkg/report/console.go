package report

import (
	"fmt"
	"io"
	"time"
)

// Console writes a human-readable test result to the given writer.
func Console(w io.Writer, result FunctionalResult) {
	_, _ = fmt.Fprintf(w, "=== RUN   %s\n", result.Name)

	for _, sr := range result.Steps {
		if sr.Skipped {
			_, _ = fmt.Fprintf(w, "  - Step %-2d: %s (skipped)\n", sr.Index+1, sr.Label)
			continue
		}

		icon := "✓"
		if !sr.Passed {
			icon = "✗"
		}

		line := fmt.Sprintf("  %s Step %-2d: %s (%s)", icon, sr.Index+1, sr.Label, sr.Duration.Round(time.Millisecond))
		if sr.AudioScore > 0 {
			line += fmt.Sprintf(" [audio: %.2f]", sr.AudioScore)
		}
		if sr.Error != nil {
			line += fmt.Sprintf(" [%s]", sr.Error)
		}
		_, _ = fmt.Fprintln(w, line)
	}

	verdict := "PASS"
	if !result.Passed {
		verdict = "FAIL"
	}
	_, _ = fmt.Fprintf(w, "--- %s  %s (%s)\n", verdict, result.Name, result.Duration.Round(time.Millisecond))
}
