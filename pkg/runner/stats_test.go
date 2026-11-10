package runner

import (
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/report"
)

// TestStatsAggregator_BasicRecordAndResult verifies 3 calls (2 pass, 1 fail).
func TestStatsAggregator_BasicRecordAndResult(t *testing.T) {
	t.Parallel()

	agg := NewStatsAggregator(80.0)

	agg.Record(report.CallResult{Passed: true, Duration: 10 * time.Millisecond})
	agg.Record(report.CallResult{Passed: true, Duration: 20 * time.Millisecond})
	agg.Record(report.CallResult{
		Passed:   false,
		Duration: 30 * time.Millisecond,
		Category: report.FailCategorySIP,
		Detail:   "timeout",
	})

	res := agg.Result("test-bench", 10, 3, 3*time.Second)

	if res.Name != "test-bench" {
		t.Errorf("Name = %q, want \"test-bench\"", res.Name)
	}
	if res.TotalCalls != 3 {
		t.Errorf("TotalCalls = %d, want 3", res.TotalCalls)
	}
	if res.Successful != 2 {
		t.Errorf("Successful = %d, want 2", res.Successful)
	}
	if res.Failed != 1 {
		t.Errorf("Failed = %d, want 1", res.Failed)
	}
	wantPct := 2.0 / 3.0 * 100
	if res.PassPercent < wantPct-0.01 || res.PassPercent > wantPct+0.01 {
		t.Errorf("PassPercent = %.4f, want ~%.4f", res.PassPercent, wantPct)
	}
	// 66.7% < 80% threshold → not passed
	if res.Passed {
		t.Error("Passed should be false when PassPercent < threshold")
	}
	if res.Threshold != 80.0 {
		t.Errorf("Threshold = %v, want 80.0", res.Threshold)
	}
	if res.CPSTarget != 10 {
		t.Errorf("CPSTarget = %d, want 10", res.CPSTarget)
	}
	if res.Concurrency != 3 {
		t.Errorf("Concurrency = %d, want 3", res.Concurrency)
	}
	// CPSAchieved = 3 / 3s = 1.0
	if res.CPSAchieved < 0.99 || res.CPSAchieved > 1.01 {
		t.Errorf("CPSAchieved = %v, want ~1.0", res.CPSAchieved)
	}
	if res.Failures[report.FailCategorySIP] != 1 {
		t.Errorf("Failures[SIP] = %d, want 1", res.Failures[report.FailCategorySIP])
	}
}

// TestStatsAggregator_PassThreshold verifies 50% threshold with 50% success = pass.
func TestStatsAggregator_PassThreshold(t *testing.T) {
	t.Parallel()

	agg := NewStatsAggregator(50.0)

	agg.Record(report.CallResult{Passed: true, Duration: 5 * time.Millisecond})
	agg.Record(report.CallResult{
		Passed:   false,
		Duration: 5 * time.Millisecond,
		Category: report.FailCategoryAssert,
	})

	res := agg.Result("threshold-bench", 5, 1, 1*time.Second)

	if res.PassPercent < 49.99 || res.PassPercent > 50.01 {
		t.Errorf("PassPercent = %v, want 50.0", res.PassPercent)
	}
	if !res.Passed {
		t.Error("Passed should be true when PassPercent == threshold")
	}
}

// TestStatsAggregator_LatencyPercentiles verifies percentile calculation
// with 100 calls of duration 1ms..100ms.
func TestStatsAggregator_LatencyPercentiles(t *testing.T) {
	t.Parallel()

	agg := NewStatsAggregator(0.0)

	for i := 1; i <= 100; i++ {
		agg.Record(report.CallResult{
			Passed:   true,
			Duration: time.Duration(i) * time.Millisecond,
		})
	}

	res := agg.Result("latency-bench", 0, 0, 100*time.Second)

	// P50: index at 50% of 100 = index 49 (0-based) = 50ms
	if res.Latency.P50 < 49*time.Millisecond || res.Latency.P50 > 51*time.Millisecond {
		t.Errorf("P50 = %v, want ~50ms", res.Latency.P50)
	}
	// P95: index at 95% of 100 = index 94 = 95ms
	if res.Latency.P95 < 94*time.Millisecond || res.Latency.P95 > 96*time.Millisecond {
		t.Errorf("P95 = %v, want ~95ms", res.Latency.P95)
	}
	// P99: index at 99% of 100 = index 98 = 99ms
	if res.Latency.P99 < 98*time.Millisecond || res.Latency.P99 > 100*time.Millisecond {
		t.Errorf("P99 = %v, want ~99ms", res.Latency.P99)
	}
	// Max = 100ms
	if res.Latency.Max != 100*time.Millisecond {
		t.Errorf("Max = %v, want 100ms", res.Latency.Max)
	}
}

// TestStatsAggregator_ConcurrentSafety records from 100 goroutines concurrently.
func TestStatsAggregator_ConcurrentSafety(t *testing.T) {
	t.Parallel()

	agg := NewStatsAggregator(50.0)

	const n = 100
	var wg sync.WaitGroup
	wg.Add(n)
	for i := range n {
		go func(i int) {
			defer wg.Done()
			agg.Record(report.CallResult{
				Passed:   i%2 == 0,
				Duration: time.Duration(i+1) * time.Millisecond,
			})
		}(i)
	}
	wg.Wait()

	res := agg.Result("concurrent-bench", 0, 0, 1*time.Second)
	if res.TotalCalls != n {
		t.Errorf("TotalCalls = %d, want %d", res.TotalCalls, n)
	}
}

// TestStatsAggregator_PeakConcurrency verifies peak concurrency tracking.
func TestStatsAggregator_PeakConcurrency(t *testing.T) {
	t.Parallel()

	agg := NewStatsAggregator(0.0)

	agg.TrackConcurrency(3)
	agg.TrackConcurrency(7)
	agg.TrackConcurrency(5)
	agg.TrackConcurrency(2)

	res := agg.Result("peak-bench", 0, 4, 1*time.Second)
	if res.PeakConc != 7 {
		t.Errorf("PeakConc = %d, want 7", res.PeakConc)
	}
}

// TestStatsAggregator_FailureDetails covers the diagnostic histogram behind
// each category count: ranking, deterministic tie-break, empty-detail handling,
// and the distinct-key cap that keeps a high-cardinality run bounded.
func TestStatsAggregator_FailureDetails(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		results []report.CallResult
		cat     report.FailCategory
		want    []report.FailDetail
	}{
		{
			name: "ordered by count descending",
			results: []report.CallResult{
				{Category: report.FailCategorySIP, Detail: "rare"},
				{Category: report.FailCategorySIP, Detail: "common"},
				{Category: report.FailCategorySIP, Detail: "common"},
				{Category: report.FailCategorySIP, Detail: "common"},
			},
			cat: report.FailCategorySIP,
			want: []report.FailDetail{
				{Detail: "common", Count: 3},
				{Detail: "rare", Count: 1},
			},
		},
		{
			name: "equal counts tie-break on message",
			results: []report.CallResult{
				{Category: report.FailCategorySIP, Detail: "zulu"},
				{Category: report.FailCategorySIP, Detail: "alpha"},
			},
			cat: report.FailCategorySIP,
			want: []report.FailDetail{
				{Detail: "alpha", Count: 1},
				{Detail: "zulu", Count: 1},
			},
		},
		{
			name: "empty details are not tracked",
			results: []report.CallResult{
				{Category: report.FailCategorySIP, Detail: ""},
				{Category: report.FailCategorySIP, Detail: "real"},
			},
			cat:  report.FailCategorySIP,
			want: []report.FailDetail{{Detail: "real", Count: 1}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agg := NewStatsAggregator(100.0)
			for _, r := range tt.results {
				r.Passed = false
				agg.Record(r)
			}
			got := agg.Result("t", 1, 1, time.Second).FailureDetails[tt.cat]
			if len(got) != len(tt.want) {
				t.Fatalf("got %d details %+v, want %d", len(got), got, len(tt.want))
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Errorf("detail[%d] = %+v, want %+v", i, got[i], tt.want[i])
				}
			}
		})
	}

	t.Run("distinct keys are capped", func(t *testing.T) {
		agg := NewStatsAggregator(100.0)
		// Every message unique — without the cap this grows one entry per call.
		for i := range maxDistinctDetails * 3 {
			agg.Record(report.CallResult{
				Passed:   false,
				Category: report.FailCategorySIP,
				Detail:   "unique-" + strconv.Itoa(i),
			})
		}
		res := agg.Result("t", 1, 1, time.Second)
		if got := len(res.FailureDetails[report.FailCategorySIP]); got != maxDistinctDetails {
			t.Errorf("tracked %d distinct details, want cap of %d", got, maxDistinctDetails)
		}
		// The category total must still count every failed call.
		if got := res.Failures[report.FailCategorySIP]; got != maxDistinctDetails*3 {
			t.Errorf("category count = %d, want %d — the cap must not lose calls", got, maxDistinctDetails*3)
		}
	})

	t.Run("no failures yields no details map", func(t *testing.T) {
		agg := NewStatsAggregator(100.0)
		agg.Record(report.CallResult{Passed: true, Duration: time.Millisecond})
		if res := agg.Result("t", 1, 1, time.Second); res.FailureDetails != nil {
			t.Errorf("FailureDetails = %+v, want nil on a clean run", res.FailureDetails)
		}
	})
}
