package report

import (
	"fmt"
	"sort"
	"strings"
)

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
		b.WriteString("| Category | Count |\n")
		b.WriteString("|----------|-------|\n")

		// Sort categories for deterministic output.
		cats := make([]string, 0, len(r.Failures))
		for cat := range r.Failures {
			cats = append(cats, string(cat))
		}
		sort.Strings(cats)

		for _, cat := range cats {
			fmt.Fprintf(&b, "| %s | %d |\n", cat, r.Failures[FailCategory(cat)])
		}
	}

	if r.MediaSampled > 0 {
		b.WriteString("\n## Media Sampling\n\n")
		fmt.Fprintf(&b, "**Sampled:** %d calls\n", r.MediaSampled)
		fmt.Fprintf(&b, "**Passed:** %d\n", r.MediaPassed)
		fmt.Fprintf(&b, "**Failed:** %d\n", r.MediaFailed)
		b.WriteString("\n*Media sampling is diagnostic — failures do not affect the overall pass/fail threshold.*\n")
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
