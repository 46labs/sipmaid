package report

import (
	"strings"
	"testing"
	"time"
)

func TestRenderRamp_WallCalledOut(t *testing.T) {
	results := []BenchmarkResult{
		{CPSTarget: 1000, CPSAchieved: 998, PeakConc: 10000, PassPercent: 100, Passed: true},
		{CPSTarget: 3000, CPSAchieved: 2100, PeakConc: 18000, PassPercent: 70, Passed: false},
	}
	out := RenderRamp(results, 5, false)

	if !strings.Contains(out, "Ran 2 of 5 tiers") {
		t.Error("should report tiers run vs planned")
	}
	if !strings.Contains(out, "Wall: tier 2") {
		t.Error("should call out the failing tier as the wall")
	}
	if !strings.Contains(out, "target 1000 CPS") {
		t.Error("should include per-tier detail sections")
	}
}

// TestRenderRamp_ServerRole: a tier failed by its server role shows that
// role's pass rate beside the client's.
func TestRenderRamp_ServerRole(t *testing.T) {
	results := []BenchmarkResult{
		{CPSTarget: 1000, PassPercent: 100, Passed: false, Server: &BenchmarkResult{PassPercent: 40}},
	}
	out := RenderRamp(results, 2, false)
	if !strings.Contains(out, "| 100.0% | 40.0% |") {
		t.Errorf("the tier row should carry the server pass rate:\n%s", out)
	}
}

func TestRenderRamp_AllHeld(t *testing.T) {
	results := []BenchmarkResult{
		{CPSTarget: 1000, PassPercent: 100, Passed: true},
		{CPSTarget: 3000, PassPercent: 100, Passed: true},
	}
	out := RenderRamp(results, 2, false)
	if !strings.Contains(out, "All tiers held") {
		t.Error("a full clean ramp should say all tiers held")
	}
	if strings.Contains(out, "Wall:") {
		t.Error("no wall should be reported when all tiers pass")
	}
}

func TestRenderRamp_AbortedNotHeld(t *testing.T) {
	// Every tier's result Passed, but the ramp was aborted (ctx timeout) inside
	// the final tier — the report must not claim the ramp held.
	results := []BenchmarkResult{
		{CPSTarget: 1000, PassPercent: 100, Passed: true},
		{CPSTarget: 3000, PassPercent: 100, Passed: true},
	}
	out := RenderRamp(results, 2, true)
	if strings.Contains(out, "All tiers held") {
		t.Error("an aborted ramp must not report all tiers held")
	}
	if !strings.Contains(out, "aborted") {
		t.Error("an aborted ramp should be called out as aborted")
	}
}

func TestPeakUDPDropRate(t *testing.T) {
	sec := func(n int) time.Duration { return time.Duration(n) * time.Second }
	// Index 0 is the t=0 baseline; drops climb 0→5→5→30 (delta/s: 5, 0, 25).
	series := []TimeSample{
		{Elapsed: 0, UDPDrops: 0},
		{Elapsed: sec(1), UDPDrops: 5},
		{Elapsed: sec(2), UDPDrops: 5},
		{Elapsed: sec(3), UDPDrops: 30},
	}
	if got := peakUDPDropRate(series); got != 25 {
		t.Errorf("peakUDPDropRate = %v, want 25", got)
	}
	if got := peakUDPDropRate(series[:1]); got != 0 {
		t.Errorf("peakUDPDropRate(baseline only) = %v, want 0", got)
	}
}
