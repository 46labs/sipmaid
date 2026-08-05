package runner

import (
	"context"
	"math/rand/v2"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

const defaultPassThreshold = 95.0
const rampSteps = 20

// CallFactory creates ephemeral endpoints for a single benchmark call.
// from and to are the phone numbers for this call (empty string if no
// NumberGenerator is configured). withMedia is the per-call media-sampling
// decision: when false the factory opens signaling-only calls (no per-call RTP
// socket, no SDP offer) so the unsampled bulk does not exhaust ports.
type CallFactory func(from, to string, withMedia bool) (map[string]endpoint.Endpoint, error)

// NumberGenerator provides from/to number pairs for each call.
type NumberGenerator interface {
	Next() (from, to string)
}

// BenchmarkRunner executes a test definition at scale with CPS rate limiting.
type BenchmarkRunner struct {
	td          *types.TestDefinition
	callFactory CallFactory
	generator   NumberGenerator
}

// NewBenchmarkRunner creates a BenchmarkRunner that runs td at the scale
// described by td.Benchmark, calling factory to create ephemeral endpoints
// for each call and gen to obtain phone number pairs (gen may be nil).
func NewBenchmarkRunner(td *types.TestDefinition, factory CallFactory, gen NumberGenerator) *BenchmarkRunner {
	return &BenchmarkRunner{
		td:          td,
		callFactory: factory,
		generator:   gen,
	}
}

// Run executes the benchmark until the configured duration elapses or ctx is
// cancelled, then returns aggregate statistics.
func (br *BenchmarkRunner) Run(ctx context.Context) report.BenchmarkResult {
	bc := br.td.Benchmark
	if bc == nil {
		bc = &types.BenchmarkConfig{}
	}

	threshold := bc.PassThreshold
	if threshold == 0 {
		threshold = defaultPassThreshold
	}

	cps := bc.CPS
	if cps <= 0 {
		cps = 1
	}

	concurrency := bc.Concurrency
	if concurrency <= 0 {
		concurrency = cps
	}

	mediaSamplePct := bc.MediaSamplePct
	if mediaSamplePct == 0 {
		mediaSamplePct = 1.0 // default 1% per spec
	} else if mediaSamplePct < 0 {
		mediaSamplePct = 0 // negative disables sampling entirely
	}

	// Defense-in-depth: a benchmark with no stop condition must not spin.
	// Validation rejects this on the Run()/CLI path; this guards callers that
	// build a BenchmarkRunner directly (e.g. library consumers).
	if bc.Duration <= 0 && bc.Calls <= 0 {
		return NewStatsAggregator(threshold).Result(br.td.Name, cps, concurrency, 0)
	}

	agg := NewStatsAggregator(threshold)

	// Token-bucket rate limiter.
	limiter := rate.NewLimiter(rate.Limit(cps), cps)

	// If ramp-up is configured, start at RampUp.From and spawn a goroutine
	// that linearly increases the rate to RampUp.To over RampUp.Duration.
	if bc.RampUp != nil && bc.RampUp.From > 0 && bc.RampUp.To > 0 {
		limiter.SetLimit(rate.Limit(bc.RampUp.From))
		limiter.SetBurst(bc.RampUp.To) // burst must accommodate target rate
		rampCtx, rampCancel := context.WithCancel(ctx)
		defer rampCancel()
		go func() {
			stepDur := bc.RampUp.Duration / rampSteps
			fromRate := float64(bc.RampUp.From)
			toRate := float64(bc.RampUp.To)
			delta := (toRate - fromRate) / float64(rampSteps)
			for i := 0; i < rampSteps; i++ {
				select {
				case <-rampCtx.Done():
					return
				case <-time.After(stepDur):
				}
				newRate := fromRate + delta*float64(i+1)
				limiter.SetLimit(rate.Limit(newRate))
			}
		}()
	}

	// Semaphore channel — limits in-flight calls to bc.Concurrency.
	// We use a buffered channel of empty structs; acquiring a slot sends one
	// in, releasing drains one out. This is the authoritative in-flight gate.
	sem := make(chan struct{}, concurrency)

	// inFlight is updated atomically inside the goroutine body (after the
	// semaphore is already acquired on the calling goroutine side), so it
	// accurately reflects the number of goroutines currently running calls.
	var inFlight int64
	// dispatchedTotal mirrors dispatched so the per-second sampler can read it
	// atomically (dispatched itself is single-goroutine and un-atomic).
	var dispatchedTotal int64

	start := time.Now()

	// Per-second sampler: snapshot cumulative counters every second so the
	// report exposes the steady-state window (achieved/successful CPS,
	// in-flight, transport failures) rather than only an aggregate that may
	// spike then collapse. series is owned solely by this goroutine until
	// sampleFinished closes, then by the caller — no lock needed.
	//
	// Seed a t=0 baseline holding the current host-net counters so the first
	// real sample's per-second deltas of cumulative-since-boot counters (UDP
	// errors) and levels (conntrack) are correct rather than showing the
	// boot-total as a spike. The render treats index 0 as the baseline.
	baseHN := readHostNet()
	series := []report.TimeSample{{
		UDPDrops:  baseHN.udpRcvbufErrors,
		Conntrack: baseHN.conntrack,
	}}
	sampleDone := make(chan struct{})
	sampleFinished := make(chan struct{})
	go func() {
		defer close(sampleFinished)
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-sampleDone:
				return
			case <-t.C:
				_, succ, fail, xf := agg.Snapshot()
				hn := readHostNet()
				series = append(series, report.TimeSample{
					Elapsed:    time.Since(start), // real elapsed, tick-drop safe
					Dispatched: int(atomic.LoadInt64(&dispatchedTotal)),
					Succeeded:  succ,
					Failed:     fail,
					XportFail:  xf,
					InFlight:   int(atomic.LoadInt64(&inFlight)),
					UDPDrops:   hn.udpRcvbufErrors,
					Conntrack:  hn.conntrack,
					Goroutines: runtime.NumGoroutine(),
					RSSMB:      selfRSSMB(),
				})
			}
		}
	}()

	// Duration gates the dispatch window. When Duration is 0 the run is
	// count-gated (bc.Calls), so use a plain cancellable context with no
	// deadline — WithTimeout(ctx, 0) would fire immediately and dispatch
	// nothing.
	var runCtx context.Context
	var runCancel context.CancelFunc
	if bc.Duration > 0 {
		runCtx, runCancel = context.WithTimeout(ctx, bc.Duration)
	} else {
		runCtx, runCancel = context.WithCancel(ctx)
	}
	defer runCancel()

	// maxCalls caps dispatch; 0 means unbounded (duration-gated). dispatched is
	// only touched by this single dispatch goroutine, so no atomics needed.
	maxCalls := bc.Calls
	dispatched := 0

	// Main dispatch loop: block on rate limiter, then spawn a worker. The loop
	// condition caps dispatch at maxCalls (0 = unbounded, duration-gated).
	for maxCalls <= 0 || dispatched < maxCalls {
		if err := limiter.Wait(runCtx); err != nil {
			// Context expired (duration elapsed) or cancelled.
			break
		}

		// Acquire semaphore slot (blocks if concurrency limit reached).
		// Use select so we can also bail out if the run context is done.
		select {
		case sem <- struct{}{}:
		case <-runCtx.Done():
			goto done
		}
		dispatched++
		atomic.AddInt64(&dispatchedTotal, 1)

		// Increment inFlight while still on the dispatch goroutine, so the
		// count is stable before the worker goroutine starts executing.
		current := int(atomic.AddInt64(&inFlight, 1))
		agg.TrackConcurrency(current)

		// Capture snapshot of generator output before goroutine.
		var from, to string
		if br.generator != nil {
			from, to = br.generator.Next()
		}

		// Determine if this call should be media-sampled.
		sampleMedia := mediaSamplePct > 0 && rand.Float64()*100 < mediaSamplePct

		go func(from, to string, sampleMedia bool) {
			defer func() {
				atomic.AddInt64(&inFlight, -1)
				<-sem
			}()

			cr := br.executeCall(ctx, from, to, sampleMedia, agg)
			agg.Record(cr)
		}(from, to, sampleMedia)
	}

done:
	// Stop the sampler before touching series ourselves, then snapshot.
	close(sampleDone)
	<-sampleFinished // sampler has stopped touching series

	snap := func() report.TimeSample {
		_, succ, fail, xf := agg.Snapshot()
		hn := readHostNet()
		return report.TimeSample{
			Elapsed:    time.Since(start),
			Dispatched: int(atomic.LoadInt64(&dispatchedTotal)),
			Succeeded:  succ,
			Failed:     fail,
			XportFail:  xf,
			InFlight:   int(atomic.LoadInt64(&inFlight)),
			UDPDrops:   hn.udpRcvbufErrors,
			Conntrack:  hn.conntrack,
			Goroutines: runtime.NumGoroutine(),
			RSSMB:      selfRSSMB(),
		}
	}

	// Boundary sample at the end of dispatch, BEFORE draining: in-flight is
	// still at load, so the series has a full-concurrency sample at the window
	// edge even if the last ticker was coalesced/dropped.
	series = append(series, snap())

	// Wait for all in-flight workers to finish by filling the semaphore.
	for i := 0; i < concurrency; i++ {
		sem <- struct{}{}
	}

	// Post-drain sample: calls that completed during the drain finish after the
	// last tick, so without this the series tail (and the aggregate-vs-series
	// reconciliation) would undercount. Its InFlight is ~0, marking the drain.
	series = append(series, snap())

	res := agg.Result(br.td.Name, cps, concurrency, time.Since(start))
	res.TimeSeries = series
	return res
}

// executeCall creates ephemeral endpoints via the factory, runs the test
// definition once, stops all endpoints, and returns a categorized CallResult.
//
// If sampleMedia is false, media assertions are stripped from the TD before
// running (they don't execute at all). If sampleMedia is true, media assertions
// run but their failures are non-gating — they're tracked separately via agg.
func (br *BenchmarkRunner) executeCall(ctx context.Context, from, to string, sampleMedia bool, agg *StatsAggregator) report.CallResult {
	start := time.Now()

	eps, err := br.callFactory(from, to, sampleMedia)
	if err != nil {
		return report.CallResult{
			Passed:   false,
			Duration: time.Since(start),
			Category: report.FailCategoryRunner,
			Detail:   "factory error: " + err.Error(),
		}
	}

	// Stop all endpoints when done regardless of outcome.
	defer func() {
		for _, ep := range eps {
			_ = ep.Stop()
		}
	}()

	// Inject per-call variables: generated numbers and call duration.
	vars := variables.New()
	if from != "" {
		vars.Set("from", from)
	}
	if to != "" {
		vars.Set("to", to)
	}
	if br.td.Benchmark != nil && br.td.Benchmark.CallDuration != nil {
		cd := br.td.Benchmark.CallDuration
		dur := cd.Min
		if cd.Max > cd.Min {
			dur = cd.Min + time.Duration(rand.Int64N(int64(cd.Max-cd.Min)))
		}
		vars.Set("call.duration", dur.String())
	}

	// Build a TD copy with media RTP work stripped (hold preserved) for
	// unsampled calls; sampled calls run the full media step.
	td := br.td
	if !sampleMedia {
		td = br.stripMediaWork(td)
	}

	result := New(td, eps, vars).SkipForeignSteps().Run(ctx)

	duration := time.Since(start)

	// If this call was media-sampled, check all media outcomes (step + assertions).
	if sampleMedia {
		mediaAllPassed := true
		for _, s := range result.Steps {
			if s.IsMedia && !s.Passed {
				mediaAllPassed = false
				break
			}
		}
		if mediaAllPassed {
			for _, a := range result.Assertions {
				if a.Result.Rule.Domain == types.AssertMedia && !a.Result.Passed {
					mediaAllPassed = false
					break
				}
			}
		}
		agg.RecordMediaSample(mediaAllPassed)

		// Re-evaluate pass/fail excluding media assertions (non-gating).
		result = br.excludeMediaFromResult(result)
	}

	if result.Passed {
		return report.CallResult{
			Passed:   true,
			Duration: duration,
		}
	}

	// Categorize the failure.
	category, detail := categorizeFailure(result)
	return report.CallResult{
		Passed:   false,
		Duration: duration,
		Category: category,
		Detail:   detail,
	}
}

// categorizeFailure inspects a runner Result and returns the most appropriate
// FailCategory and a short description.
func categorizeFailure(result Result) (report.FailCategory, string) {
	if result.Error != nil {
		errStr := result.Error.Error()
		if containsAny(errStr, "connection refused", "timeout", "dial") {
			return report.FailCategoryTransport, errStr
		}
		return report.FailCategoryRunner, errStr
	}

	// Check step errors for transport indicators.
	for _, sr := range result.Steps {
		if sr.Error != nil {
			errStr := sr.Error.Error()
			if containsAny(errStr, "connection refused", "timeout", "dial") {
				return report.FailCategoryTransport, errStr
			}
		}
	}

	// Check assertion failures.
	for _, ar := range result.Assertions {
		if !ar.Result.Passed {
			return report.FailCategoryAssert, ar.Result.Error
		}
	}

	// Step failure without a recognized error — treat as SIP-level failure.
	for _, sr := range result.Steps {
		if !sr.Passed && sr.Error != nil {
			return report.FailCategorySIP, sr.Error.Error()
		}
	}

	return report.FailCategorySIP, "call failed"
}

// containsAny returns true if s contains any of the provided substrings.
func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// stripMediaWork returns a shallow copy of the TD with the RTP work removed
// from media steps but their HOLD preserved. Unsampled benchmark calls do no
// playback, recording, audio comparison, or assertions — but a media step that
// carries a Duration is neutered to a duration-only step, which executeMedia
// honors as a plain no-RTP wait (runner.go: the len(plays)==0 && Duration>0
// branch). Deleting the step entirely would collapse the call's hold, so
// steady-state concurrency (= CPS × hold) would never build. A media step with
// no duration has nothing to hold and is dropped.
func (br *BenchmarkRunner) stripMediaWork(td *types.TestDefinition) *types.TestDefinition {
	cp := *td
	cp.Steps = make([]types.Step, 0, len(td.Steps))
	for _, step := range td.Steps {
		if step.Type == types.StepTypeMedia {
			if step.Media != nil && step.Media.Duration > 0 {
				// Keep only the hold: direction + duration, no play/record/
				// verify/assertions. executeMedia then just waits it out.
				step.Media = &types.MediaConfig{
					Direction: step.Media.Direction,
					Duration:  step.Media.Duration,
				}
				cp.Steps = append(cp.Steps, step)
			}
			continue
		}
		cp.Steps = append(cp.Steps, step)
	}
	return &cp
}

// excludeMediaFromResult re-evaluates the runner Result treating all media
// failures (step execution + assertions) as non-gating. Returns a modified
// Result where Passed reflects only non-media outcomes.
func (br *BenchmarkRunner) excludeMediaFromResult(r Result) Result {
	if r.Passed {
		return r
	}

	hasNonMediaFailure := r.Error != nil
	for _, s := range r.Steps {
		if !s.Passed && !s.IsMedia && !s.Skipped {
			hasNonMediaFailure = true
			break
		}
	}
	if !hasNonMediaFailure {
		for _, a := range r.Assertions {
			if !a.Result.Passed && a.Result.Rule.Domain != types.AssertMedia {
				hasNonMediaFailure = true
				break
			}
		}
	}

	if !hasNonMediaFailure {
		r.Passed = true
	}
	return r
}
