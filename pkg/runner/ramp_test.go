package runner

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
)

func TestTierHeld(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		passed     bool
		totalCalls int
		targetCPS  int
		dur        time.Duration
		want       bool
	}{
		{"passed + full dispatch", true, 100, 100, time.Second, true},
		{"passed + 95% dispatch (within band)", true, 95, 100, time.Second, true},
		{"passed but under-drove target", true, 50, 100, time.Second, false},
		{"failed on success rate", false, 100, 100, time.Second, false},
		{"no expected load (zero duration)", true, 0, 100, 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := report.BenchmarkResult{Passed: tc.passed, TotalCalls: tc.totalCalls}
			if got := tierHeld(res, tc.targetCPS, tc.dur); got != tc.want {
				t.Errorf("tierHeld = %v, want %v", got, tc.want)
			}
		})
	}
}

// failFactory makes every call fail (factory error), so any tier using it drops
// below threshold.
func failFactory(_, _ string, _ bool) (map[string]endpoint.Endpoint, error) {
	return nil, errors.New("factory boom")
}

func rampTiers() []types.RampTier {
	return []types.RampTier{
		{CPS: 100, Concurrency: 10, Duration: 100 * time.Millisecond},
		{CPS: 200, Concurrency: 20, Duration: 100 * time.Millisecond},
		{CPS: 300, Concurrency: 30, Duration: 100 * time.Millisecond},
	}
}

//nolint:paralleltest // mutates rampSettle
func TestRunRamp_AllTiersRun(t *testing.T) {
	old := rampSettle
	rampSettle = 0
	defer func() { rampSettle = old }()

	tiers := rampTiers()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	results := RunRamp(ctx, minimalTD(), successFactory, nil, nil, tiers, 0)
	if len(results) != len(tiers) {
		t.Fatalf("all tiers pass → expected %d results, got %d", len(tiers), len(results))
	}
	for i, r := range results {
		if !r.Passed {
			t.Errorf("tier %d expected PASS, got FAIL (%.1f%%)", i+1, r.PassPercent)
		}
		if r.CPSTarget != tiers[i].CPS {
			t.Errorf("tier %d CPSTarget=%d, want %d (per-tier override not applied)", i+1, r.CPSTarget, tiers[i].CPS)
		}
	}
}

//nolint:paralleltest // mutates rampSettle
func TestRunRamp_StopsAtWall(t *testing.T) {
	old := rampSettle
	rampSettle = 0
	defer func() { rampSettle = old }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	results := RunRamp(ctx, minimalTD(), failFactory, nil, nil, rampTiers(), 0)
	if len(results) != 1 {
		t.Fatalf("ramp must stop at the first failing tier → 1 result, got %d", len(results))
	}
	if results[0].Passed {
		t.Error("tier 1 with the failing factory should not have passed")
	}
}
