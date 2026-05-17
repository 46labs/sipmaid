package report

import (
	"testing"
	"time"
)

func TestBenchmarkTypes_Compile(t *testing.T) {
	// Verify FailCategory constants are defined.
	cats := []FailCategory{
		FailCategorySIP,
		FailCategoryAssert,
		FailCategoryTransport,
		FailCategoryRunner,
	}
	if len(cats) != 4 {
		t.Fatalf("expected 4 FailCategory constants, got %d", len(cats))
	}

	// Verify CallResult fields.
	cr := CallResult{
		Passed:   true,
		Duration: 10 * time.Millisecond,
		Category: FailCategorySIP,
		Detail:   "some detail",
	}
	if !cr.Passed {
		t.Error("CallResult.Passed should be true")
	}
	if cr.Duration != 10*time.Millisecond {
		t.Errorf("CallResult.Duration = %v, want 10ms", cr.Duration)
	}

	// Verify LatencyStats fields.
	ls := LatencyStats{
		P50: 50 * time.Millisecond,
		P95: 95 * time.Millisecond,
		P99: 99 * time.Millisecond,
		Max: 100 * time.Millisecond,
	}
	if ls.P50 != 50*time.Millisecond {
		t.Errorf("LatencyStats.P50 = %v, want 50ms", ls.P50)
	}

	// Verify RampPoint fields.
	rp := RampPoint{
		Elapsed: 1 * time.Second,
		CPS:     10.5,
	}
	if rp.CPS != 10.5 {
		t.Errorf("RampPoint.CPS = %v, want 10.5", rp.CPS)
	}

	// Verify BenchmarkResult fields.
	br := BenchmarkResult{
		Name:        "my-bench",
		Passed:      true,
		Duration:    30 * time.Second,
		TotalCalls:  100,
		Successful:  90,
		Failed:      10,
		PassPercent: 90.0,
		Threshold:   80.0,
		CPSTarget:   10,
		CPSAchieved: 9.8,
		Concurrency: 5,
		PeakConc:    7,
		Latency:     ls,
		Failures:    map[FailCategory]int{FailCategorySIP: 5, FailCategoryAssert: 5},
		RampProfile: []RampPoint{rp},
	}
	if br.Name != "my-bench" {
		t.Errorf("BenchmarkResult.Name = %q, want \"my-bench\"", br.Name)
	}
	if br.TotalCalls != 100 {
		t.Errorf("BenchmarkResult.TotalCalls = %d, want 100", br.TotalCalls)
	}
	if br.Failures[FailCategorySIP] != 5 {
		t.Errorf("BenchmarkResult.Failures[SIP] = %d, want 5", br.Failures[FailCategorySIP])
	}
	if len(br.RampProfile) != 1 {
		t.Errorf("BenchmarkResult.RampProfile len = %d, want 1", len(br.RampProfile))
	}
	_ = cr
	_ = br
}
