package runner

import (
	"context"
	"time"

	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// rampSettle is the pause between tiers so per-flow kernel state (conntrack
// entries, ephemeral sockets) drains and each tier starts from a clean
// baseline rather than inheriting the previous tier's backlog. A var so tests
// can zero it.
var rampSettle = 5 * time.Second

// rampLoadFraction is the share of the requested dispatch (CPS × duration) a
// tier must actually generate to count as held. Below it the harness/host
// couldn't produce the load, so the tier is a wall regardless of success rate.
const rampLoadFraction = 0.9

// tierHeld reports whether a tier both passed on success rate AND actually
// generated the requested load. The load check uses the DISPATCHED count
// (res.TotalCalls) against the expected CPS × duration, not CPSAchieved —
// CPSAchieved divides by the full elapsed time including the post-dispatch
// drain, so it understates the real dispatch rate and would fail healthy tiers.
//
// This is an AGGREGATE verdict (overall success rate + load generation), NOT
// the per-second steady-state gate. That gate is a deferred follow-up with an
// explicit policy (see the spec's Decisions) because the throughput signal is
// inherently jittery; until it lands, each tier's per-second TimeSeries is
// rendered in full so a mid-tier dip is judged by eye or an external script.
func tierHeld(res report.BenchmarkResult, targetCPS int, dur time.Duration) bool {
	if !res.Passed {
		return false
	}
	expected := float64(targetCPS) * dur.Seconds()
	return expected <= 0 || float64(res.TotalCalls) >= rampLoadFraction*expected
}

// RunRamp runs td through each tier in sequence on the same factory (and thus
// the same shared endpoints), settling between tiers. It stops at the first
// tier that fails its threshold — once a lower load level collapses there is no
// point pushing higher. Returns one BenchmarkResult per tier attempted, in
// order; the caller renders them with report.RenderRamp.
// durationOverride, when > 0, replaces every tier's own duration — it carries
// the CLI --duration / WithBenchmarkDuration override ONLY, so a top-level
// @duration annotation in a ramp file does not clobber the per-tier schedules.
// Each tier records the server calls responders answer during it.
func RunRamp(ctx context.Context, td *types.TestDefinition, factory CallFactory, gen NumberGenerator, vars *variables.Variables, tiers []types.RampTier, durationOverride time.Duration, responders ...*Responder) []report.BenchmarkResult {
	results := make([]report.BenchmarkResult, 0, len(tiers))
	for i, tier := range tiers {
		if ctx.Err() != nil {
			break
		}
		// Clone the benchmark config with this tier's load; duration-gated, and
		// Tiers cleared so the per-tier run is a plain single benchmark at the
		// fixed tier CPS.
		tierBC := *td.Benchmark
		tierBC.CPS = tier.CPS
		tierBC.Concurrency = tier.Concurrency
		tierBC.Duration = tier.Duration
		if durationOverride > 0 {
			tierBC.Duration = durationOverride // CLI --duration shortens every tier
		}
		tierBC.Calls = 0
		tierBC.Tiers = nil
		tierTD := *td
		tierTD.Benchmark = &tierBC

		res := NewBenchmarkRunner(&tierTD, factory, gen).WithVars(vars).WithResponders(responders...).Run(ctx)
		// Fold the load check into Passed so the report shows a tier that
		// under-drove its target as FAIL (a wall), not a false success.
		res.Passed = tierHeld(res, tier.CPS, tierBC.Duration)
		results = append(results, res)
		if !res.Passed {
			break // this tier is the wall
		}
		if i < len(tiers)-1 {
			select {
			case <-time.After(rampSettle):
			case <-ctx.Done():
				return results
			}
		}
	}
	return results
}
