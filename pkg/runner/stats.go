package runner

import (
	"sort"
	"sync"
	"time"

	"github.com/46labs/sipmaid/pkg/report"
)

// StatsAggregator collects CallResult values concurrently and computes
// aggregate benchmark statistics on demand.
type StatsAggregator struct {
	mu           sync.Mutex
	results      []report.CallResult
	peakConc     int
	threshold    float64
	mediaSampled int
	mediaPassed  int
	mediaFailed  int
	// Running counters maintained on Record so the per-second sampler's
	// Snapshot is O(1) rather than rescanning results each tick.
	nSuccess   int
	nFailed    int
	nXportFail int // FailCategoryTransport: dial/refused/timeout — the drop signal
}

// NewStatsAggregator returns a StatsAggregator with the given pass threshold
// (percentage, e.g. 95.0 means 95%).
func NewStatsAggregator(threshold float64) *StatsAggregator {
	return &StatsAggregator{threshold: threshold}
}

// Record appends a CallResult. Safe for concurrent use.
func (a *StatsAggregator) Record(r report.CallResult) {
	a.mu.Lock()
	a.results = append(a.results, r)
	if r.Passed {
		a.nSuccess++
	} else {
		a.nFailed++
		if r.Category == report.FailCategoryTransport {
			a.nXportFail++ // dial/timeout/refused — network-level drop signal
		}
	}
	a.mu.Unlock()
}

// Snapshot returns the current cumulative counts without finalizing the run.
// Safe for concurrent use — the per-second sampler calls it each tick.
// xportFail counts transport failures (dial/timeout/refused), not timeouts
// specifically — the category does not distinguish them.
func (a *StatsAggregator) Snapshot() (total, successful, failed, xportFail int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.results), a.nSuccess, a.nFailed, a.nXportFail
}

// RecordMediaSample records a media sampling result. Safe for concurrent use.
func (a *StatsAggregator) RecordMediaSample(passed bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mediaSampled++
	if passed {
		a.mediaPassed++
	} else {
		a.mediaFailed++
	}
}

// TrackConcurrency updates the peak concurrency if current exceeds it.
// Safe for concurrent use.
func (a *StatsAggregator) TrackConcurrency(current int) {
	a.mu.Lock()
	if current > a.peakConc {
		a.peakConc = current
	}
	a.mu.Unlock()
}

// Result computes and returns the aggregate BenchmarkResult.
// name, cpsTarget, concurrency, and duration are metadata supplied by the caller.
func (a *StatsAggregator) Result(name string, cpsTarget, concurrency int, duration time.Duration) report.BenchmarkResult {
	a.mu.Lock()
	results := make([]report.CallResult, len(a.results))
	copy(results, a.results)
	peakConc := a.peakConc
	a.mu.Unlock()

	total := len(results)
	successful := 0
	failures := make(map[report.FailCategory]int)

	var durations []time.Duration
	for _, r := range results {
		if r.Passed {
			successful++
		} else {
			failures[r.Category]++
		}
		durations = append(durations, r.Duration)
	}

	failed := total - successful

	var passPercent float64
	if total > 0 {
		passPercent = float64(successful) / float64(total) * 100
	}

	passed := passPercent >= a.threshold

	var cpsAchieved float64
	if duration.Seconds() > 0 {
		cpsAchieved = float64(total) / duration.Seconds()
	}

	latency := computeLatency(durations)

	return report.BenchmarkResult{
		Name:         name,
		Passed:       passed,
		Duration:     duration,
		TotalCalls:   total,
		Successful:   successful,
		Failed:       failed,
		PassPercent:  passPercent,
		Threshold:    a.threshold,
		CPSTarget:    cpsTarget,
		CPSAchieved:  cpsAchieved,
		Concurrency:  concurrency,
		PeakConc:     peakConc,
		Latency:      latency,
		Failures:     failures,
		MediaSampled: a.mediaSampled,
		MediaPassed:  a.mediaPassed,
		MediaFailed:  a.mediaFailed,
	}
}

// computeLatency returns LatencyStats for the given slice of durations.
// The slice is sorted in place.
func computeLatency(durations []time.Duration) report.LatencyStats {
	if len(durations) == 0 {
		return report.LatencyStats{}
	}

	sort.Slice(durations, func(i, j int) bool {
		return durations[i] < durations[j]
	})

	n := len(durations)
	idx := func(pct float64) int {
		i := int(float64(n) * pct / 100)
		if i >= n {
			i = n - 1
		}
		return i
	}

	return report.LatencyStats{
		P50: durations[idx(50)],
		P95: durations[idx(95)],
		P99: durations[idx(99)],
		Max: durations[n-1],
	}
}
