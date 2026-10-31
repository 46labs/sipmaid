package report

import (
	"fmt"
	"slices"
	"strings"
)

// maxRenderedDetails caps how many distinct messages are printed per failure
// category. The tail is summarized as a count so a run with many one-off errors
// stays readable without hiding that the tail exists.
const maxRenderedDetails = 3

// maxDetailLen truncates a single detail so one long error string cannot blow
// out the table width. Generous enough to keep the informative head of a
// transport or SIP error.
const maxDetailLen = 160

// escapeCell makes an arbitrary error string safe for a markdown table cell:
// pipes would split the row and newlines would end it.
func escapeCell(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return truncate(s)
}

// truncate bounds s to maxDetailLen runes, marking the cut. Runes, not
// bytes: a byte-slice cut can land mid-rune and emit a replacement char.
func truncate(s string) string {
	if r := []rune(s); len(r) > maxDetailLen {
		return string(r[:maxDetailLen]) + "…"
	}
	return s
}

func RenderBenchmark(r BenchmarkResult) string {
	var b strings.Builder

	fmt.Fprintf(&b, "# %s\n\n", r.Name)

	if r.Passed {
		b.WriteString("**Result:** PASS\n")
	} else {
		b.WriteString("**Result:** FAIL\n")
	}

	fmt.Fprintf(&b, "**Duration:** %s\n", r.Duration)
	fmt.Fprintf(&b, "**Pass Rate:** %.1f%% (threshold: %.1f%%)\n", r.PassPercent, r.Threshold)
	fmt.Fprintf(&b, "**Total Calls:** %d (success: %d, failed: %d)\n", r.TotalCalls, r.Successful, r.Failed)
	fmt.Fprintf(&b, "**CPS:** target %d, achieved %.2f\n", r.CPSTarget, r.CPSAchieved)
	fmt.Fprintf(&b, "**Concurrency:** max %d, peak %d\n", r.Concurrency, r.PeakConc)

	b.WriteString("\n## Latency\n\n")
	b.WriteString("| Percentile | Duration |\n")
	b.WriteString("|------------|----------|\n")
	fmt.Fprintf(&b, "| P50 | %s |\n", r.Latency.P50)
	fmt.Fprintf(&b, "| P95 | %s |\n", r.Latency.P95)
	fmt.Fprintf(&b, "| P99 | %s |\n", r.Latency.P99)
	fmt.Fprintf(&b, "| Max | %s |\n", r.Latency.Max)

	if len(r.Failures) > 0 {
		b.WriteString("\n## Failures\n\n")
		writeFailures(&b, r)
	}

	if r.MediaSampled > 0 {
		b.WriteString("\n## Media Sampling\n\n")
		fmt.Fprintf(&b, "**Sampled:** %d calls\n", r.MediaSampled)
		fmt.Fprintf(&b, "**Passed:** %d\n", r.MediaPassed)
		fmt.Fprintf(&b, "**Failed:** %d\n", r.MediaFailed)
		b.WriteString("\n*Media sampling is diagnostic — failures do not affect the overall pass/fail threshold.*\n")
	}

	if srv := r.Server; srv != nil {
		b.WriteString("\n## Server role\n\n")
		fmt.Fprintf(&b, "**Pass Rate:** %.1f%% (threshold: %.1f%%)\n", srv.PassPercent, srv.Threshold)
		fmt.Fprintf(&b, "**Calls answered:** %d (success: %d, failed: %d)\n", srv.TotalCalls, srv.Successful, srv.Failed)
		if srv.MediaSampled > 0 {
			fmt.Fprintf(&b, "**Media sampled:** %d (passed: %d, failed: %d)\n", srv.MediaSampled, srv.MediaPassed, srv.MediaFailed)
		}
		if len(srv.Failures) > 0 {
			b.WriteString("\n### Failures\n\n")
			writeFailures(&b, *srv)
		}
	}

	if len(r.TimeSeries) > 1 {
		// Index 0 is the t=0 baseline (see the sampler): use it as the initial
		// delta reference and render from the first real sample onward. Two
		// tables so neither is too wide: load+host, then harness self-health.
		b.WriteString("\n## Per-second (load + host)\n\n")
		b.WriteString("| t(s) | disp/s | ok/s | xport-fail/s | in-flight | udp-drop/s | conntrack |\n")
		b.WriteString("|------|--------|------|--------------|-----------|------------|-----------|\n")
		prev := r.TimeSeries[0]
		for _, s := range r.TimeSeries[1:] {
			// Rate over the ACTUAL interval since the previous sample, so a
			// coalesced tick (multi-second gap) reports a true per-second rate
			// instead of collapsing several seconds into one inflated row.
			dt := (s.Elapsed - prev.Elapsed).Seconds()
			if dt <= 0 {
				dt = 1
			}
			fmt.Fprintf(&b, "| %.0f | %.0f | %.0f | %.0f | %d | %.0f | %d |\n",
				s.Elapsed.Seconds(),
				float64(s.Dispatched-prev.Dispatched)/dt,
				float64(s.Succeeded-prev.Succeeded)/dt,
				float64(s.XportFail-prev.XportFail)/dt,
				s.InFlight,
				float64(s.UDPDrops-prev.UDPDrops)/dt,
				s.Conntrack)
			prev = s
		}

		b.WriteString("\n## Per-second (harness)\n\n")
		b.WriteString("| t(s) | goroutines | rss-mb |\n")
		b.WriteString("|------|------------|--------|\n")
		for _, s := range r.TimeSeries[1:] {
			fmt.Fprintf(&b, "| %.0f | %d | %d |\n", s.Elapsed.Seconds(), s.Goroutines, s.RSSMB)
		}
	}

	return b.String()
}

// writeFailures renders r's failure categories as a table, one row per
// distinct message, most frequent first.
func writeFailures(b *strings.Builder, r BenchmarkResult) {
	b.WriteString("| Category | Count | Detail |\n")
	b.WriteString("|----------|-------|--------|\n")

	// Sort categories for deterministic output.
	cats := make([]string, 0, len(r.Failures))
	for cat := range r.Failures {
		cats = append(cats, string(cat))
	}
	slices.Sort(cats)

	for _, cat := range cats {
		c := FailCategory(cat)
		details := r.FailureDetails[c]
		if len(details) == 0 {
			fmt.Fprintf(b, "| %s | %d | — |\n", cat, r.Failures[c])
			continue
		}
		// One row per distinct message, most frequent first. The category
		// and its total appear once; continuation rows leave them blank so
		// the grouping reads at a glance.
		for i, d := range details {
			if i >= maxRenderedDetails {
				fmt.Fprintf(b, "|  |  | …and %d more distinct |\n", len(details)-i)
				break
			}
			if i == 0 {
				fmt.Fprintf(b, "| %s | %d | %d × %s |\n", cat, r.Failures[c], d.Count, escapeCell(d.Detail))
				continue
			}
			fmt.Fprintf(b, "|  |  | %d × %s |\n", d.Count, escapeCell(d.Detail))
		}
	}
}
