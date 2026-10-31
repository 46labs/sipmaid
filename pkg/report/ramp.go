package report

import (
	"fmt"
	"strings"
)

// RenderRamp renders a benchmark ramp: a one-row-per-tier summary that makes
// the breaking point obvious, the wall tier called out, then each tier's full
// per-second detail. plannedTiers is the number configured, so a ramp that
// stopped early is visible. aborted marks a ctx cancel/timeout — which can end
// the final tier with Passed=true while the ramp did not truly complete, so it
// must suppress the "all held" verdict.
func RenderRamp(results []BenchmarkResult, plannedTiers int, aborted bool) string {
	var b strings.Builder
	b.WriteString("# Benchmark ramp\n\n")
	fmt.Fprintf(&b, "Ran %d of %d tiers.\n\n", len(results), plannedTiers)

	b.WriteString("| Tier | Target CPS | Achieved | Peak concurrent | Pass % | Server pass % | Peak udp-drop/s | Result |\n")
	b.WriteString("|------|-----------|----------|-----------------|--------|---------------|-----------------|--------|\n")
	wall := -1
	for i, r := range results {
		verdict := "PASS"
		if !r.Passed {
			verdict = "**FAIL**"
			if wall < 0 {
				wall = i
			}
		}
		server := "—"
		if r.Server != nil {
			server = fmt.Sprintf("%.1f%%", r.Server.PassPercent)
		}
		fmt.Fprintf(&b, "| %d | %d | %.0f | %d | %.1f%% | %s | %.0f | %s |\n",
			i+1, r.CPSTarget, r.CPSAchieved, r.PeakConc, r.PassPercent, server, peakUDPDropRate(r.TimeSeries), verdict)
	}

	switch {
	case wall >= 0:
		fmt.Fprintf(&b, "\n**Wall: tier %d** (target %d CPS, %d peak concurrent) — first tier that failed: a role below the pass threshold, or the load not driven; ramp stopped here.\n",
			wall+1, results[wall].CPSTarget, results[wall].PeakConc)
	case aborted:
		b.WriteString("\n**Ramp aborted before completing** (context canceled or timed out) — results are partial.\n")
	case len(results) == plannedTiers:
		b.WriteString("\nAll tiers held.\n")
	}

	for i, r := range results {
		fmt.Fprintf(&b, "\n---\n\n## Tier %d — target %d CPS\n", i+1, r.CPSTarget)
		b.WriteString(RenderBenchmark(r))
	}
	return b.String()
}

// peakUDPDropRate returns the highest per-second UDP-drop rate across the
// series. Index 0 is the t=0 baseline (see the sampler), so rates are computed
// from the first real sample onward.
func peakUDPDropRate(series []TimeSample) float64 {
	if len(series) < 2 {
		return 0
	}
	var peak float64
	prev := series[0]
	for _, s := range series[1:] {
		dt := (s.Elapsed - prev.Elapsed).Seconds()
		if dt <= 0 {
			dt = 1
		}
		if rate := float64(s.UDPDrops-prev.UDPDrops) / dt; rate > peak {
			peak = rate
		}
		prev = s
	}
	return peak
}
