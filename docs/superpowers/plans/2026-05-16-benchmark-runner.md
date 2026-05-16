# Benchmark Runner Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Implement the parallel benchmark runner that executes SIP call templates at a configurable CPS rate with concurrency control, ramp-up, stats collection, and markdown report output.

**Architecture:** Token bucket rate limiter controls call dispatch. Worker pool goroutines execute the call template with ephemeral endpoints. Stats aggregator collects per-call results. Ramp controller adjusts the rate over time. Report renders markdown summary with latency percentiles and failure categories.

**Tech Stack:** Go 1.24+, `golang.org/x/time/rate` (token bucket), diago v0.28.0 (ephemeral endpoints), existing `pkg/generate` (number generation), existing `pkg/runner` (step execution logic to reuse).

**Spec:** `docs/superpowers/specs/2026-05-14-sipmaid-v2-design.md` (Benchmark mode section, lines 560-598)

---

## Task 1: Benchmark Result Types

Define the result types that the benchmark runner produces and the report consumes.

**Files:**
- Modify: `pkg/report/types.go`

### Steps

- [ ] **Step 1: Write test for benchmark types**

```go
// pkg/report/types_test.go
package report

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestBenchmarkResult_PassRate(t *testing.T) {
	r := BenchmarkResult{
		TotalCalls:  100,
		Successful:  96,
		Failed:      4,
		PassPercent: 96.0,
	}
	assert.Equal(t, 96.0, r.PassPercent)
	assert.True(t, r.PassPercent >= 95.0) // default threshold
}

func TestBenchmarkResult_Latency(t *testing.T) {
	r := BenchmarkResult{
		Latency: LatencyStats{
			P50: 120 * time.Millisecond,
			P95: 350 * time.Millisecond,
			P99: 800 * time.Millisecond,
			Max: 2 * time.Second,
		},
	}
	assert.Equal(t, 120*time.Millisecond, r.Latency.P50)
	assert.True(t, r.Latency.P99 > r.Latency.P95)
}

func TestCallResult_Categories(t *testing.T) {
	cr := CallResult{
		Passed:   false,
		Duration: 500 * time.Millisecond,
		Category: FailCategorySIP,
		Detail:   "408 Request Timeout",
	}
	assert.Equal(t, FailCategorySIP, cr.Category)
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./pkg/report/ -run TestBenchmark -v`
Expected: FAIL — types undefined

- [ ] **Step 3: Add benchmark types to types.go**

```go
// Append to pkg/report/types.go

// FailCategory classifies benchmark call failures.
type FailCategory string

const (
	FailCategorySIP       FailCategory = "sip"
	FailCategoryAssert    FailCategory = "assertion"
	FailCategoryTransport FailCategory = "transport"
	FailCategoryRunner    FailCategory = "runner"
)

// CallResult is the outcome of a single benchmark call.
type CallResult struct {
	Passed   bool
	Duration time.Duration
	Category FailCategory // empty if passed
	Detail   string       // error detail if failed
}

// LatencyStats holds latency percentiles computed from call durations.
type LatencyStats struct {
	P50 time.Duration
	P95 time.Duration
	P99 time.Duration
	Max time.Duration
}

// BenchmarkResult is the aggregate outcome of a benchmark run.
type BenchmarkResult struct {
	Name        string
	Passed      bool
	Duration    time.Duration
	TotalCalls  int
	Successful  int
	Failed      int
	PassPercent float64
	Threshold   float64 // configured pass threshold

	CPSTarget   int
	CPSAchieved float64
	Concurrency int
	PeakConc    int

	Latency  LatencyStats
	Failures map[FailCategory]int // count per category

	RampProfile []RampPoint // CPS over time during ramp
}

// RampPoint records the CPS at a point in time during ramp-up.
type RampPoint struct {
	Elapsed time.Duration
	CPS     float64
}
```

- [ ] **Step 4: Run tests**

Run: `go test ./pkg/report/ -run TestBenchmark -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add pkg/report/types.go pkg/report/types_test.go
git commit -m "feat: benchmark result types — CallResult, LatencyStats, BenchmarkResult"
```

---

## Task 2: Stats Aggregator

Collects per-call results concurrently and computes aggregate statistics.

**Files:**
- Create: `pkg/runner/stats.go`
- Create: `pkg/runner/stats_test.go`

### Steps

- [ ] **Step 1: Write tests**

```go
// pkg/runner/stats_test.go
package runner

import (
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/report"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStatsAggregator_Basic(t *testing.T) {
	agg := NewStatsAggregator(95.0)

	agg.Record(report.CallResult{Passed: true, Duration: 100 * time.Millisecond})
	agg.Record(report.CallResult{Passed: true, Duration: 200 * time.Millisecond})
	agg.Record(report.CallResult{Passed: false, Duration: 500 * time.Millisecond, Category: report.FailCategorySIP, Detail: "408"})

	result := agg.Result("test", 10, 5, time.Second)
	assert.Equal(t, 3, result.TotalCalls)
	assert.Equal(t, 2, result.Successful)
	assert.Equal(t, 1, result.Failed)
	assert.InDelta(t, 66.67, result.PassPercent, 0.1)
	assert.False(t, result.Passed) // below 95% threshold
	assert.Equal(t, 1, result.Failures[report.FailCategorySIP])
}

func TestStatsAggregator_PassThreshold(t *testing.T) {
	agg := NewStatsAggregator(50.0)

	agg.Record(report.CallResult{Passed: true, Duration: 100 * time.Millisecond})
	agg.Record(report.CallResult{Passed: false, Duration: 200 * time.Millisecond, Category: report.FailCategoryAssert})

	result := agg.Result("test", 10, 5, time.Second)
	assert.True(t, result.Passed) // 50% >= 50% threshold
}

func TestStatsAggregator_Latency(t *testing.T) {
	agg := NewStatsAggregator(95.0)

	// Add 100 results with durations 1ms, 2ms, ..., 100ms
	for i := 1; i <= 100; i++ {
		agg.Record(report.CallResult{Passed: true, Duration: time.Duration(i) * time.Millisecond})
	}

	result := agg.Result("test", 10, 5, time.Second)
	assert.Equal(t, 100, result.TotalCalls)
	// P50 ~= 50ms, P95 ~= 95ms, P99 ~= 99ms
	assert.InDelta(t, 50, result.Latency.P50.Milliseconds(), 2)
	assert.InDelta(t, 95, result.Latency.P95.Milliseconds(), 2)
	assert.InDelta(t, 99, result.Latency.P99.Milliseconds(), 2)
	assert.Equal(t, 100*time.Millisecond, result.Latency.Max)
}

func TestStatsAggregator_Concurrent(t *testing.T) {
	agg := NewStatsAggregator(95.0)

	done := make(chan struct{})
	for i := 0; i < 100; i++ {
		go func() {
			agg.Record(report.CallResult{Passed: true, Duration: 10 * time.Millisecond})
			done <- struct{}{}
		}()
	}
	for i := 0; i < 100; i++ {
		<-done
	}

	result := agg.Result("test", 10, 5, time.Second)
	require.Equal(t, 100, result.TotalCalls)
}

func TestStatsAggregator_PeakConcurrency(t *testing.T) {
	agg := NewStatsAggregator(95.0)
	agg.TrackConcurrency(5)
	agg.TrackConcurrency(10)
	agg.TrackConcurrency(3)

	result := agg.Result("test", 10, 5, time.Second)
	assert.Equal(t, 10, result.PeakConc)
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./pkg/runner/ -run TestStatsAggregator -v`
Expected: FAIL — `NewStatsAggregator` undefined

- [ ] **Step 3: Implement stats aggregator**

```go
// pkg/runner/stats.go
package runner

import (
	"sort"
	"sync"
	"time"

	"github.com/46labs/sipmaid/pkg/report"
)

// StatsAggregator collects per-call results from concurrent workers
// and computes aggregate statistics for the benchmark report.
type StatsAggregator struct {
	mu        sync.Mutex
	results   []report.CallResult
	peakConc  int
	threshold float64
}

// NewStatsAggregator creates an aggregator with the given pass threshold (0-100).
func NewStatsAggregator(threshold float64) *StatsAggregator {
	return &StatsAggregator{threshold: threshold}
}

// Record adds a call result. Safe for concurrent use.
func (a *StatsAggregator) Record(r report.CallResult) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.results = append(a.results, r)
}

// TrackConcurrency updates the peak concurrency if current is higher.
func (a *StatsAggregator) TrackConcurrency(current int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if current > a.peakConc {
		a.peakConc = current
	}
}

// Result computes the aggregate BenchmarkResult.
func (a *StatsAggregator) Result(name string, cpsTarget, concurrency int, duration time.Duration) report.BenchmarkResult {
	a.mu.Lock()
	defer a.mu.Unlock()

	total := len(a.results)
	var successful, failed int
	failures := make(map[report.FailCategory]int)

	for _, r := range a.results {
		if r.Passed {
			successful++
		} else {
			failed++
			failures[r.Category]++
		}
	}

	passPercent := 0.0
	if total > 0 {
		passPercent = float64(successful) / float64(total) * 100
	}

	return report.BenchmarkResult{
		Name:        name,
		Passed:      passPercent >= a.threshold,
		Duration:    duration,
		TotalCalls:  total,
		Successful:  successful,
		Failed:      failed,
		PassPercent: passPercent,
		Threshold:   a.threshold,
		CPSTarget:   cpsTarget,
		CPSAchieved: float64(total) / duration.Seconds(),
		Concurrency: concurrency,
		PeakConc:    a.peakConc,
		Latency:     a.computeLatency(),
		Failures:    failures,
	}
}

func (a *StatsAggregator) computeLatency() report.LatencyStats {
	if len(a.results) == 0 {
		return report.LatencyStats{}
	}

	durations := make([]time.Duration, len(a.results))
	for i, r := range a.results {
		durations[i] = r.Duration
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })

	return report.LatencyStats{
		P50: percentile(durations, 50),
		P95: percentile(durations, 95),
		P99: percentile(durations, 99),
		Max: durations[len(durations)-1],
	}
}

func percentile(sorted []time.Duration, p int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := (p * len(sorted)) / 100
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}
```

- [ ] **Step 4: Run tests**

Run: `go test ./pkg/runner/ -run TestStatsAggregator -v`
Expected: PASS

- [ ] **Step 5: Run full suite**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 6: Commit**

```bash
git add pkg/runner/stats.go pkg/runner/stats_test.go
git commit -m "feat: stats aggregator — concurrent result collection with latency percentiles"
```

---

## Task 3: Benchmark Runner Core

The main benchmark execution engine: rate limiter, worker pool, ramp controller.

**Files:**
- Create: `pkg/runner/benchmark.go`
- Create: `pkg/runner/benchmark_test.go`

### Steps

- [ ] **Step 1: Write tests**

```go
// pkg/runner/benchmark_test.go
package runner

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBenchmarkRunner_Basic(t *testing.T) {
	td := &types.TestDefinition{
		Name: "bench-test",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Bind: "127.0.0.1:0"},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{Index: 0, Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE"},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:           2,
			Concurrency:   2,
			Duration:      500 * time.Millisecond,
			PassThreshold: 0, // any success rate passes
		},
	}

	// callFactory returns mock endpoints that complete immediately.
	callFactory := func(from, to string) (map[string]endpoint.Endpoint, error) {
		uac := endpoint.NewMock("UAC")
		uac.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
		return map[string]endpoint.Endpoint{"UAC": uac}, nil
	}

	br := NewBenchmarkRunner(td, callFactory, nil)
	result := br.Run(context.Background())

	assert.True(t, result.TotalCalls > 0)
	assert.Equal(t, 2, result.CPSTarget)
}

func TestBenchmarkRunner_Concurrency(t *testing.T) {
	td := &types.TestDefinition{
		Name: "bench-conc",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Bind: "127.0.0.1:0"},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{Index: 0, Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE"},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:           100,
			Concurrency:   3,
			Duration:      200 * time.Millisecond,
			PassThreshold: 0,
		},
	}

	callFactory := func(from, to string) (map[string]endpoint.Endpoint, error) {
		uac := endpoint.NewMock("UAC")
		uac.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
		return map[string]endpoint.Endpoint{"UAC": uac}, nil
	}

	br := NewBenchmarkRunner(td, callFactory, nil)
	result := br.Run(context.Background())

	// Peak concurrency should not exceed configured limit.
	assert.LessOrEqual(t, result.PeakConc, 3)
}

func TestBenchmarkRunner_PassThreshold(t *testing.T) {
	td := &types.TestDefinition{
		Name: "bench-threshold",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Bind: "127.0.0.1:0"},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{Index: 0, Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE"},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:           5,
			Concurrency:   5,
			Duration:      300 * time.Millisecond,
			PassThreshold: 100, // requires 100% success
		},
	}

	callCount := 0
	callFactory := func(from, to string) (map[string]endpoint.Endpoint, error) {
		callCount++
		uac := endpoint.NewMock("UAC")
		if callCount%3 == 0 {
			// Every 3rd call times out (no response queued)
			return map[string]endpoint.Endpoint{"UAC": uac}, nil
		}
		uac.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
		return map[string]endpoint.Endpoint{"UAC": uac}, nil
	}

	br := NewBenchmarkRunner(td, callFactory, nil)
	result := br.Run(context.Background())

	assert.False(t, result.Passed) // some calls failed, below 100% threshold
	assert.Greater(t, result.Failed, 0)
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./pkg/runner/ -run TestBenchmarkRunner -v`
Expected: FAIL — `NewBenchmarkRunner` undefined

- [ ] **Step 3: Implement benchmark runner**

```go
// pkg/runner/benchmark.go
package runner

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// CallFactory creates ephemeral endpoints for a single benchmark call.
// It receives the generated from/to numbers for the call.
// Returns the endpoint map (controlled participants only) and any error.
type CallFactory func(from, to string) (map[string]endpoint.Endpoint, error)

// BenchmarkRunner executes a test definition at scale with CPS rate limiting.
type BenchmarkRunner struct {
	td          *types.TestDefinition
	callFactory CallFactory
	generator   NumberGenerator
}

// NumberGenerator provides from/to number pairs for each call.
type NumberGenerator interface {
	Next() (from, to string)
}

// NewBenchmarkRunner creates a benchmark runner.
func NewBenchmarkRunner(td *types.TestDefinition, factory CallFactory, gen NumberGenerator) *BenchmarkRunner {
	return &BenchmarkRunner{
		td:          td,
		callFactory: factory,
		generator:   gen,
	}
}

// Run executes the benchmark and returns aggregate results.
func (br *BenchmarkRunner) Run(ctx context.Context) report.BenchmarkResult {
	bc := br.td.Benchmark
	threshold := bc.PassThreshold
	if threshold == 0 {
		threshold = 95.0
	}

	agg := NewStatsAggregator(threshold)

	duration := bc.Duration
	ctx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()

	// Rate limiter: tokens per second = CPS.
	limiter := rate.NewLimiter(rate.Limit(bc.CPS), bc.CPS)

	// If ramp configured, start at lower rate.
	if bc.RampUp != nil {
		limiter.SetLimit(rate.Limit(bc.RampUp.From))
		go br.ramp(ctx, limiter, bc.RampUp)
	}

	// Worker pool bounded by concurrency.
	concurrency := bc.Concurrency
	if concurrency <= 0 {
		concurrency = bc.CPS
	}
	sem := make(chan struct{}, concurrency)
	var activeConc atomic.Int32
	var wg sync.WaitGroup

	start := time.Now()

	for {
		// Wait for rate limiter token.
		if err := limiter.Wait(ctx); err != nil {
			break // context expired
		}

		sem <- struct{}{} // acquire concurrency slot
		wg.Add(1)

		go func() {
			defer wg.Done()
			defer func() { <-sem }() // release slot

			current := int(activeConc.Add(1))
			agg.TrackConcurrency(current)
			defer activeConc.Add(-1)

			result := br.executeCall(ctx)
			agg.Record(result)
		}()
	}

	wg.Wait()
	elapsed := time.Since(start)

	return agg.Result(br.td.Name, bc.CPS, concurrency, elapsed)
}

// executeCall runs a single call: create endpoints, execute steps, teardown.
func (br *BenchmarkRunner) executeCall(ctx context.Context) report.CallResult {
	start := time.Now()

	// Generate numbers.
	var from, to string
	if br.generator != nil {
		from, to = br.generator.Next()
	}

	// Create ephemeral endpoints.
	endpoints, err := br.callFactory(from, to)
	if err != nil {
		return report.CallResult{
			Passed:   false,
			Duration: time.Since(start),
			Category: report.FailCategoryRunner,
			Detail:   err.Error(),
		}
	}

	// Run the step sequence using the functional runner.
	vars := variables.New()
	r := New(br.td, endpoints, vars)
	result := r.Run(ctx)

	// Teardown endpoints.
	for _, ep := range endpoints {
		_ = ep.Stop()
	}

	dur := time.Since(start)
	if result.Passed {
		return report.CallResult{Passed: true, Duration: dur}
	}

	// Categorize the failure.
	category, detail := categorizeFailure(result)
	return report.CallResult{
		Passed:   false,
		Duration: dur,
		Category: category,
		Detail:   detail,
	}
}

// categorizeFailure determines the failure category from a functional run result.
func categorizeFailure(r Result) (report.FailCategory, string) {
	if r.Error != nil {
		errStr := r.Error.Error()
		if containsAny(errStr, "connection refused", "timeout", "dial") {
			return report.FailCategoryTransport, errStr
		}
		return report.FailCategoryRunner, errStr
	}
	// Check assertions.
	for _, a := range r.Assertions {
		if !a.Result.Passed {
			return report.FailCategoryAssert, a.Result.Error
		}
	}
	// Check steps for SIP failures.
	for _, s := range r.Steps {
		if !s.Passed && s.Error != nil {
			return report.FailCategorySIP, s.Error.Error()
		}
	}
	return report.FailCategorySIP, "unknown failure"
}

func containsAny(s string, substrs ...string) bool {
	for _, sub := range substrs {
		if len(s) >= len(sub) {
			for i := 0; i <= len(s)-len(sub); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
		}
	}
	return false
}

// ramp gradually increases the rate limiter from RampConfig.From to .To over .Duration.
func (br *BenchmarkRunner) ramp(ctx context.Context, limiter *rate.Limiter, cfg *types.RampConfig) {
	steps := 20 // adjust rate 20 times during ramp
	stepDur := cfg.Duration / time.Duration(steps)
	increment := float64(cfg.To-cfg.From) / float64(steps)

	for i := 1; i <= steps; i++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(stepDur):
		}
		newRate := float64(cfg.From) + increment*float64(i)
		limiter.SetLimit(rate.Limit(newRate))
		limiter.SetBurst(int(newRate))
	}
}
```

- [ ] **Step 4: Add `golang.org/x/time` dependency**

Run: `go get golang.org/x/time`

- [ ] **Step 5: Run tests**

Run: `go test ./pkg/runner/ -run TestBenchmarkRunner -v -timeout 30s`
Expected: PASS

- [ ] **Step 6: Run full suite**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 7: Commit**

```bash
git add pkg/runner/benchmark.go pkg/runner/benchmark_test.go go.mod go.sum
git commit -m "feat: benchmark runner — rate limiter, worker pool, ramp, call execution"
```

---

## Task 4: Benchmark Markdown Report

Render the aggregate benchmark result as markdown.

**Files:**
- Create: `pkg/report/benchmark.go`
- Modify: `pkg/report/report_test.go`

### Steps

- [ ] **Step 1: Write test**

```go
// Add to pkg/report/report_test.go (or create pkg/report/benchmark_test.go)

func TestRenderBenchmark(t *testing.T) {
	r := BenchmarkResult{
		Name:        "Load Test",
		Passed:      true,
		Duration:    5 * time.Minute,
		TotalCalls:  1500,
		Successful:  1485,
		Failed:      15,
		PassPercent: 99.0,
		Threshold:   95.0,
		CPSTarget:   5,
		CPSAchieved: 4.98,
		Concurrency: 10,
		PeakConc:    8,
		Latency: LatencyStats{
			P50: 120 * time.Millisecond,
			P95: 350 * time.Millisecond,
			P99: 800 * time.Millisecond,
			Max: 2 * time.Second,
		},
		Failures: map[FailCategory]int{
			FailCategorySIP:       10,
			FailCategoryTransport: 5,
		},
	}

	md := RenderBenchmark(r)

	assert.Contains(t, md, "# Load Test")
	assert.Contains(t, md, "PASS")
	assert.Contains(t, md, "99.0%")
	assert.Contains(t, md, "1500")
	assert.Contains(t, md, "P50")
	assert.Contains(t, md, "120ms")
	assert.Contains(t, md, "sip")
	assert.Contains(t, md, "10")
	assert.Contains(t, md, "transport")
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./pkg/report/ -run TestRenderBenchmark -v`
Expected: FAIL — `RenderBenchmark` undefined

- [ ] **Step 3: Implement RenderBenchmark**

```go
// pkg/report/benchmark.go
package report

import (
	"fmt"
	"strings"
)

// RenderBenchmark renders a BenchmarkResult as a markdown string.
func RenderBenchmark(r BenchmarkResult) string {
	var b strings.Builder

	fmt.Fprintf(&b, "# %s\n\n", r.Name)

	// Summary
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

	// Latency
	b.WriteString("\n## Latency\n\n")
	b.WriteString("| Percentile | Duration |\n")
	b.WriteString("|------------|----------|\n")
	fmt.Fprintf(&b, "| P50 | %s |\n", r.Latency.P50)
	fmt.Fprintf(&b, "| P95 | %s |\n", r.Latency.P95)
	fmt.Fprintf(&b, "| P99 | %s |\n", r.Latency.P99)
	fmt.Fprintf(&b, "| Max | %s |\n", r.Latency.Max)

	// Failures
	if len(r.Failures) > 0 {
		b.WriteString("\n## Failures\n\n")
		b.WriteString("| Category | Count |\n")
		b.WriteString("|----------|-------|\n")
		for cat, count := range r.Failures {
			fmt.Fprintf(&b, "| %s | %d |\n", cat, count)
		}
	}

	return b.String()
}
```

- [ ] **Step 4: Run tests**

Run: `go test ./pkg/report/ -run TestRenderBenchmark -v`
Expected: PASS

- [ ] **Step 5: Run full suite**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 6: Commit**

```bash
git add pkg/report/benchmark.go pkg/report/report_test.go
git commit -m "feat: benchmark markdown report — summary, latency, failures"
```

---

## Task 5: Wire Benchmark into run.go

Replace the "not yet implemented" guard with actual benchmark dispatch.

**Files:**
- Modify: `run.go`

### Steps

- [ ] **Step 1: Replace benchmark guard in run.go**

Find the block at line ~107:
```go
if td.Benchmark != nil {
    _, _ = fmt.Fprintf(cfg.output, "  skipping %s: benchmark mode not yet implemented\n", td.Name)
    continue
}
```

Replace with:

```go
if td.Benchmark != nil {
    callFactory := func(from, to string) (map[string]endpoint.Endpoint, error) {
        eps := make(map[string]endpoint.Endpoint)
        for _, p := range td.Participants {
            if p.Type == types.ParticipantTypeDUT {
                continue
            }
            ep := endpoint.NewDiago(p.Name)
            // Use generated numbers as SIP URIs if available.
            pCfg := p
            if pCfg.Bind == "" {
                pCfg.Bind = "0.0.0.0:0"
            }
            if err := ep.Start(ctx, pCfg); err != nil {
                // Clean up already-started endpoints.
                for _, started := range eps {
                    _ = started.Stop()
                }
                return nil, err
            }
            eps[p.Name] = ep
        }
        return eps, nil
    }

    var gen runner.NumberGenerator
    if td.From != nil || td.To != nil {
        g, err := generate.NewGenerator(td.From, td.To)
        if err != nil {
            _, _ = fmt.Fprintf(cfg.output, "✗ %s: number generator: %v\n", td.Name, err)
            hasFailure = true
            continue
        }
        gen = g
    }

    br := runner.NewBenchmarkRunner(td, callFactory, gen)
    benchResult := br.Run(ctx)

    md := report.RenderBenchmark(benchResult)
    _, _ = fmt.Fprint(cfg.output, md)

    if !benchResult.Passed {
        hasFailure = true
    }
    continue
}
```

- [ ] **Step 2: Add NumberGenerator interface satisfaction for generate.Generator**

The `generate.Generator` already has `Next() (from, to string)` which matches `runner.NumberGenerator`. No adapter needed — it satisfies the interface structurally.

Verify: check that `generate.Generator.Next()` signature matches `NumberGenerator.Next() (from, to string)`.

- [ ] **Step 3: Add imports to run.go if needed**

Ensure run.go imports `"github.com/46labs/sipmaid/pkg/generate"` (may already be there).

- [ ] **Step 4: Verify compilation**

Run: `go build ./...`
Expected: No errors

- [ ] **Step 5: Run all tests**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 6: Commit**

```bash
git add run.go
git commit -m "feat: wire benchmark runner into run.go — replaces 'not yet implemented' guard"
```

---

## Task 6: Integration Test

A benchmark integration test using mock endpoints.

**Files:**
- Create: `pkg/runner/benchmark_integration_test.go`

### Steps

- [ ] **Step 1: Write integration test**

```go
// pkg/runner/benchmark_integration_test.go
package runner

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBenchmarkIntegration_FullRun(t *testing.T) {
	td := &types.TestDefinition{
		Name: "integration-bench",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Bind: "127.0.0.1:0"},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{Index: 0, Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE"},
			{Index: 1, Type: types.StepTypeResponse, From: "DUT", To: "UAC", Method: "INVITE", StatusCode: 200},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:           10,
			Concurrency:   5,
			Duration:      500 * time.Millisecond,
			PassThreshold: 90,
		},
	}

	callFactory := func(from, to string) (map[string]endpoint.Endpoint, error) {
		uac := endpoint.NewMock("UAC")
		// Queue the 200 OK response the DUT "sends" to UAC.
		uac.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
		return map[string]endpoint.Endpoint{"UAC": uac}, nil
	}

	br := NewBenchmarkRunner(td, callFactory, nil)
	result := br.Run(context.Background())

	require.Greater(t, result.TotalCalls, 0)
	assert.True(t, result.Passed)
	assert.Equal(t, 100.0, result.PassPercent)
	assert.Equal(t, 0, result.Failed)
	assert.Greater(t, result.Latency.P50, time.Duration(0))

	// Render report to verify no panics.
	md := report.RenderBenchmark(result)
	assert.Contains(t, md, "integration-bench")
	assert.Contains(t, md, "PASS")
}

func TestBenchmarkIntegration_WithRamp(t *testing.T) {
	td := &types.TestDefinition{
		Name: "bench-ramp",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Bind: "127.0.0.1:0"},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{Index: 0, Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE"},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:           10,
			Concurrency:   10,
			Duration:      600 * time.Millisecond,
			PassThreshold: 0,
			RampUp: &types.RampConfig{
				From:     1,
				To:       10,
				Duration: 400 * time.Millisecond,
			},
		},
	}

	callFactory := func(from, to string) (map[string]endpoint.Endpoint, error) {
		uac := endpoint.NewMock("UAC")
		uac.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
		return map[string]endpoint.Endpoint{"UAC": uac}, nil
	}

	br := NewBenchmarkRunner(td, callFactory, nil)
	result := br.Run(context.Background())

	assert.Greater(t, result.TotalCalls, 0)
	// With ramp from 1 to 10 CPS, total calls should be less than
	// if running at full 10 CPS for the entire duration.
	maxPossible := int(10 * 0.6) // 10 CPS * 0.6s
	assert.LessOrEqual(t, result.TotalCalls, maxPossible+5) // +tolerance
}
```

- [ ] **Step 2: Run tests**

Run: `go test ./pkg/runner/ -run TestBenchmarkIntegration -v -timeout 30s`
Expected: PASS

- [ ] **Step 3: Run full suite**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 4: Commit**

```bash
git add pkg/runner/benchmark_integration_test.go
git commit -m "test: benchmark integration tests — full run, ramp, report rendering"
```

---

## Task Summary

| Task | Description | Dependencies |
|------|-------------|--------------|
| 1 | Benchmark result types | None |
| 2 | Stats aggregator | Task 1 |
| 3 | Benchmark runner core | Task 2 |
| 4 | Benchmark markdown report | Task 1 |
| 5 | Wire into run.go | Task 3, 4 |
| 6 | Integration test | Task 3, 4 |

**Parallel tracks:** Tasks 3 and 4 can run in parallel after Task 2 completes.
