package runner

import (
	"context"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

const defaultPassThreshold = 95.0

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
	bulk        *types.TestDefinition // td without media work, for unsampled calls
	callFactory CallFactory
	generator   NumberGenerator
	responders  []*Responder
	vars        *variables.Variables // the run's, under each call's {from}/{to}
}

// NewBenchmarkRunner creates a BenchmarkRunner that runs td at the scale
// described by td.Benchmark, calling factory to create ephemeral endpoints
// for each call and gen to obtain phone number pairs (gen may be nil).
func NewBenchmarkRunner(td *types.TestDefinition, factory CallFactory, gen NumberGenerator) *BenchmarkRunner {
	return &BenchmarkRunner{
		td:          td,
		bulk:        stripMediaWork(td),
		callFactory: factory,
		generator:   gen,
	}
}

// WithVars resolves {key} in each call's steps from vars, the run's
// variables; a call's {from} and {to} win.
func (br *BenchmarkRunner) WithVars(vars *variables.Variables) *BenchmarkRunner {
	br.vars = vars
	return br
}

// WithResponders records the server calls rs answer during each Run as the
// result's Server.
func (br *BenchmarkRunner) WithResponders(rs ...*Responder) *BenchmarkRunner {
	br.responders = rs
	return br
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

	mediaSamplePct := 1.0
	if bc.MediaSamplePct != nil {
		mediaSamplePct = *bc.MediaSamplePct
	}
	if !slices.ContainsFunc(br.td.Steps, func(s types.Step) bool { return s.Type == types.StepTypeMedia }) {
		mediaSamplePct = 0 // a call with no media step has no media to sample
	}

	// Defense-in-depth: a benchmark with no stop condition must not spin.
	// Validation rejects this on the Run()/CLI path; this guards callers that
	// build a BenchmarkRunner directly (e.g. library consumers).
	if bc.Duration <= 0 && bc.Calls <= 0 {
		return NewStatsAggregator(threshold).Result(br.td.Name, cps, concurrency, 0)
	}

	run := &benchRun{
		br:     br,
		agg:    NewStatsAggregator(threshold),
		server: NewStatsAggregator(threshold),
		// A burst of 10 ms of calls: a second's worth would start each run
		// with cps INVITEs at once and overflow the peer's socket.
		limiter:        rate.NewLimiter(rate.Limit(cps), max(1, cps/100)),
		sem:            make(chan struct{}, concurrency),
		mediaSamplePct: mediaSamplePct,
		maxCalls:       bc.Calls,
	}
	for _, rs := range br.responders {
		rs.attach(run)
	}

	start := time.Now()
	s := newSampler(start, run)
	go s.loop()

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

	run.dispatch(ctx, runCtx)

	// Stop the sampler before touching series ourselves, then snapshot.
	s.stop()

	// Boundary sample at the end of dispatch, BEFORE draining: in-flight is
	// still at load, so the series has a full-concurrency sample at the window
	// edge even if the last ticker was coalesced/dropped.
	s.series = append(s.series, s.snap())

	run.workers.Wait()
	// A server call is recorded on the run current when its INVITE arrived;
	// its role ends after its client's last step.
	for _, rs := range br.responders {
		rs.detach()
	}
	run.served.Wait()

	// Post-drain sample: calls that completed during the drain finish after the
	// last tick, so without this the series tail (and the aggregate-vs-series
	// reconciliation) would undercount. Its InFlight is ~0, marking the drain.
	s.series = append(s.series, s.snap())

	res := run.agg.Result(br.td.Name, cps, concurrency, time.Since(start))
	res.TimeSeries = s.series
	if total, _, _, _ := run.server.Snapshot(); total > 0 {
		server := run.server.Result(br.td.Name, cps, concurrency, res.Duration)
		res.Server = &server
		res.Passed = res.Passed && server.Passed
	}
	return res
}

// benchRun is one BenchmarkRunner.Run in flight: the limits and counters its
// dispatch loop, workers and sampler share.
type benchRun struct {
	br  *BenchmarkRunner
	agg *StatsAggregator
	// server tallies the server calls answered during the run; served
	// counts those still running.
	server *StatsAggregator
	served sync.WaitGroup
	// srvMu guards open (the server calls in flight), first (the first
	// one's arrival) and closed (Serve has stopped recording them).
	srvMu  sync.Mutex
	open   int
	first  time.Time
	closed bool
	// arrived, set by Serve, wakes its loop as a server call starts or ends.
	arrived chan struct{}
	limiter *rate.Limiter
	// sem limits in-flight calls to the concurrency: acquiring a slot sends
	// one in, releasing drains one out. It is the authoritative in-flight gate.
	sem chan struct{}
	// workers counts the call goroutines, which outlive their slot by the
	// audit.
	workers        sync.WaitGroup
	mediaSamplePct float64
	// maxCalls caps dispatch; 0 means unbounded (duration-gated).
	maxCalls int
	// inFlight counts the goroutines running calls; dispatched counts the
	// calls handed to workers. The sampler reads both.
	inFlight, dispatched atomic.Int64
}

// beginServed counts a server call in.
func (run *benchRun) beginServed() {
	run.srvMu.Lock()
	run.open++
	if run.first.IsZero() {
		run.first = time.Now()
	}
	run.server.TrackConcurrency(run.open)
	run.srvMu.Unlock()
	run.signal()
}

// endServed counts a server call out, recording judged's result unless
// Serve has closed the run.
func (run *benchRun) endServed(judged func() report.CallResult) {
	run.srvMu.Lock()
	if !run.closed {
		run.server.Record(judged())
	}
	run.open--
	run.srvMu.Unlock()
	run.signal()
}

// closeServed stops recording server calls and returns how many are still
// in flight.
func (run *benchRun) closeServed() int {
	run.srvMu.Lock()
	defer run.srvMu.Unlock()
	run.closed = true
	return run.open
}

// signal wakes Serve's loop, when it runs one.
func (run *benchRun) signal() {
	if run.arrived == nil {
		return
	}
	select {
	case run.arrived <- struct{}{}:
	default:
	}
}

// dispatch blocks on the rate limiter and a semaphore slot, then starts a
// worker per call, until runCtx ends or maxCalls are dispatched.
func (run *benchRun) dispatch(ctx, runCtx context.Context) {
	for run.maxCalls <= 0 || int(run.dispatched.Load()) < run.maxCalls {
		if err := run.limiter.Wait(runCtx); err != nil {
			// Context expired (duration elapsed) or cancelled.
			return
		}

		// Acquire a semaphore slot (blocks at the concurrency limit); the
		// select also bails out when the run context is done.
		select {
		case run.sem <- struct{}{}:
		case <-runCtx.Done():
			return
		}
		run.dispatched.Add(1)

		// Increment inFlight while still on the dispatch goroutine, so the
		// count is stable before the worker goroutine starts executing.
		current := int(run.inFlight.Add(1))
		run.agg.TrackConcurrency(current)

		// Capture snapshot of generator output before goroutine.
		var from, to string
		if run.br.generator != nil {
			from, to = run.br.generator.Next()
		}

		// Determine if this call should be media-sampled.
		sampleMedia := run.mediaSamplePct > 0 && rand.Float64()*100 < run.mediaSamplePct

		run.workers.Go(func() {
			// The slot frees when the call is over, not after the audit's
			// quiet wait, which would otherwise cap the CPS.
			release := sync.OnceFunc(func() {
				run.inFlight.Add(-1)
				<-run.sem
			})
			defer release()
			run.agg.Record(run.br.executeCall(ctx, from, to, sampleMedia, run.agg, release))
		})
	}
}

// sampler snapshots the run's counters every second, so the report exposes
// the steady-state window (achieved and successful CPS, in-flight, transport
// failures) rather than only an aggregate that may spike then collapse.
// series is owned by the sampling goroutine until stop returns, then by the
// caller; no lock needed.
type sampler struct {
	start  time.Time
	run    *benchRun
	series []report.TimeSample
	done   chan struct{}
	ended  chan struct{}
}

// newSampler seeds a t=0 baseline holding the current host-net counters so
// the first real sample's per-second deltas of cumulative-since-boot
// counters (UDP errors) and levels (conntrack) are correct rather than
// showing the boot total as a spike. The render treats index 0 as the
// baseline.
func newSampler(start time.Time, run *benchRun) *sampler {
	baseHN := readHostNet()
	return &sampler{
		start: start,
		run:   run,
		series: []report.TimeSample{{
			UDPDrops:  baseHN.udpRcvbufErrors,
			Conntrack: baseHN.conntrack,
		}},
		done:  make(chan struct{}),
		ended: make(chan struct{}),
	}
}

// snap is the counters now, at the real elapsed time (tick-drop safe).
func (s *sampler) snap() report.TimeSample {
	_, succ, fail, xf := s.run.agg.Snapshot()
	hn := readHostNet()
	return report.TimeSample{
		Elapsed:    time.Since(s.start),
		Dispatched: int(s.run.dispatched.Load()),
		Succeeded:  succ,
		Failed:     fail,
		XportFail:  xf,
		InFlight:   int(s.run.inFlight.Load()),
		UDPDrops:   hn.udpRcvbufErrors,
		Conntrack:  hn.conntrack,
		Goroutines: runtime.NumGoroutine(),
		RSSMB:      selfRSSMB(),
	}
}

// loop appends a sample every second until stop.
func (s *sampler) loop() {
	defer close(s.ended)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			s.series = append(s.series, s.snap())
		}
	}
}

// stop ends the sampling goroutine and waits for it; the caller then owns
// series.
func (s *sampler) stop() {
	close(s.done)
	<-s.ended
}

// executeCall creates ephemeral endpoints via the factory, runs the client
// role once, stops all endpoints, and returns the call judged on agg. ended
// runs once the call is over (Runner.OnCallEnd).
func (br *BenchmarkRunner) executeCall(ctx context.Context, from, to string, sampleMedia bool, agg *StatsAggregator, ended func()) report.CallResult {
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

	td := br.bulk
	if sampleMedia {
		td = br.td
	}
	return judge(runRole(ctx, td, eps, br.vars, from, to, ended), sampleMedia, agg)
}

// runRole runs the steps of td that eps' participants own, for one call
// placed from from to to, with base (the run's variables, may be nil) under
// them.
func runRole(ctx context.Context, td *types.TestDefinition, eps map[string]endpoint.Endpoint, base *variables.Variables, from, to string, ended func()) report.FunctionalResult {
	// A number left unset still warns, rather than resolving to "".
	vars := variables.New()
	if base != nil {
		vars.Merge(base)
	}
	if from != "" {
		vars.Set("from", from)
	}
	if to != "" {
		vars.Set("to", to)
	}
	return New(td, eps, vars).SkipForeignSteps().MediaDiagnostic().OnCallEnd(ended).Run(ctx)
}

// judge turns one role's run of a call into its CallResult, timed by its
// steps. On a call with media the media outcome is a sample on agg; it does
// not decide the verdict (Runner.MediaDiagnostic).
func judge(result report.FunctionalResult, withMedia bool, agg *StatsAggregator) report.CallResult {
	if withMedia {
		agg.RecordMediaSample(mediaPassed(result))
	}
	cr := report.CallResult{Passed: result.Passed, Duration: result.StepsDuration}
	if !cr.Passed {
		cr.Category, cr.Detail = categorizeFailure(result)
	}
	return cr
}

// mediaPassed reports whether every media step and media assertion passed.
func mediaPassed(result report.FunctionalResult) bool {
	for _, s := range result.Steps {
		if s.IsMedia && !s.Passed {
			return false
		}
	}
	for _, a := range result.Assertions {
		if a.Result.Rule.Domain == types.AssertMedia && !a.Result.Passed {
			return false
		}
	}
	return true
}

// categorizeFailure inspects a runner Result and returns the most appropriate
// FailCategory and a short description. Media outcomes are left out: they
// are samples, not the verdict.
func categorizeFailure(result report.FunctionalResult) (report.FailCategory, string) {
	if result.Error != nil {
		errStr := result.Error.Error()
		if containsAny(errStr, "connection refused", "timeout", "dial") {
			return report.FailCategoryTransport, errStr
		}
		return report.FailCategoryRunner, errStr
	}

	// Check step errors for transport indicators.
	for _, sr := range result.Steps {
		if sr.Error != nil && !sr.IsMedia {
			errStr := sr.Error.Error()
			if containsAny(errStr, "connection refused", "timeout", "dial") {
				return report.FailCategoryTransport, errStr
			}
		}
	}

	// Check assertion failures.
	for _, ar := range result.Assertions {
		if !ar.Result.Passed && ar.Result.Rule.Domain != types.AssertMedia {
			return report.FailCategoryAssert, ar.Result.Error
		}
	}

	// Step failure without a recognized error — treat as SIP-level failure.
	for _, sr := range result.Steps {
		if !sr.Passed && sr.Error != nil && !sr.IsMedia {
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
func stripMediaWork(td *types.TestDefinition) *types.TestDefinition {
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
