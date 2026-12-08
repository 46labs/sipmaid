package sipmaid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/46labs/sipmaid/pkg/capture"
	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/generate"
	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/runner"
	"github.com/46labs/sipmaid/pkg/setup"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/validate"
	"github.com/46labs/sipmaid/pkg/variables"
)

// RunOption configures a Run invocation.
type RunOption func(*runConfig)

type runConfig struct {
	tags     []string
	output   io.Writer
	registry *setup.Registry
	jsonPath string
	// resultsDir holds scenario reports, plan reports and pcaps; "results".
	resultsDir string

	// Benchmark overrides. Non-zero values replace the matching field on a
	// test's parsed BenchmarkConfig before validation. They tune existing
	// benchmark tests (mirroring `just e2e bench [cps] [calls]`); they do not
	// turn a functional test into a benchmark.
	benchCPS      int
	benchCalls    int
	benchDuration time.Duration

	// vars are the command line's variables (WithVars); they win over a
	// plan's and a setup hook's.
	vars *variables.Variables

	// as names the participants this process runs (WithAs); empty runs
	// every controlled participant.
	as []string

	// planReports holds the plan reports this run wrote.
	planReports map[string]bool

	// entryFailure is the scenario's setup failure, a plan entry's reason;
	// the run report dedupes setup errors.
	entryFailure string
}

// WithTags filters test execution to scenarios matching at least one tag.
func WithTags(tags ...string) RunOption {
	return func(c *runConfig) {
		c.tags = tags
	}
}

// WithOutput sets the writer for test result output. Defaults to os.Stdout.
func WithOutput(w io.Writer) RunOption {
	return func(c *runConfig) {
		c.output = w
	}
}

// WithJSON enables the machine-readable run report and sets where it goes. An
// empty path (the default) disables it; "-" writes one prefixed line to the
// output writer. See report.RunReport.
func WithJSON(path string) RunOption {
	return func(c *runConfig) {
		c.jsonPath = path
	}
}

// WithResultsDir sets where reports and pcaps are written, "results" by
// default. Runs started at once from one directory each need their own.
func WithResultsDir(dir string) RunOption {
	return func(c *runConfig) {
		c.resultsDir = dir
	}
}

// WithRegistry overrides the setup registry used for this run. If not set, the
// global registry (populated via RegisterSetup) is used.
func WithRegistry(r *setup.Registry) RunOption {
	return func(c *runConfig) {
		c.registry = r
	}
}

// WithBenchmarkCPS overrides the calls-per-second of any benchmark test in
// this run. A value <= 0 leaves the test file's value unchanged.
func WithBenchmarkCPS(cps int) RunOption {
	return func(c *runConfig) {
		c.benchCPS = cps
	}
}

// WithBenchmarkCalls overrides the max call count of any benchmark test in this
// run. A value <= 0 leaves the test file's value unchanged.
func WithBenchmarkCalls(calls int) RunOption {
	return func(c *runConfig) {
		c.benchCalls = calls
	}
}

// WithBenchmarkDuration overrides the duration of any benchmark test in this
// run. A value <= 0 leaves the test file's value unchanged.
func WithBenchmarkDuration(d time.Duration) RunOption {
	return func(c *runConfig) {
		c.benchDuration = d
	}
}

// applyBenchmarkOverrides applies non-zero CLI/API overrides to a parsed test's
// benchmark config, before validation. It only tunes tests that already carry a
// benchmark config; it never promotes a functional test to a benchmark.
func applyBenchmarkOverrides(td *types.TestDefinition, cfg *runConfig) {
	if td.Benchmark == nil {
		return
	}
	if cfg.benchCPS > 0 {
		td.Benchmark.CPS = cfg.benchCPS
	}
	if cfg.benchCalls > 0 {
		td.Benchmark.Calls = cfg.benchCalls
	}
	if cfg.benchDuration > 0 {
		td.Benchmark.Duration = cfg.benchDuration
	}
}

// WithVars sets {key} to value for the run, over the plan's and the setup
// hook's variables.
func WithVars(vars map[string]string) RunOption {
	return func(c *runConfig) {
		if c.vars == nil {
			c.vars = variables.New()
		}
		for k, v := range vars {
			c.vars.Set(k, v)
		}
	}
}

// WithAs runs only the named participants. The scenario's other controlled
// participants run elsewhere: this process sends to their target (or bind)
// and judges only its own side.
func WithAs(names ...string) RunOption {
	return func(c *runConfig) {
		c.as = names
	}
}

// withCLIVars is vars with the command line's variables merged on top, nil
// when there are neither.
func (c *runConfig) withCLIVars(vars *variables.Variables) *variables.Variables {
	if c.vars == nil {
		return vars
	}
	out := variables.New()
	if vars != nil {
		out.Merge(vars)
	}
	out.Merge(c.vars)
	return out
}

// applyAs sets td.Local to as, before validation.
func applyAs(td *types.TestDefinition, as []string) {
	if len(as) > 0 {
		td.Local = as
	}
}

// Run executes sipmaid test scenarios from the given file paths or
// directories. Directories are expanded to *.md files. Returns an error if
// any test fails. The result is named for the cancellation check below.
func Run(ctx context.Context, args []string, opts ...RunOption) (err error) {
	cfg := &runConfig{
		output:      os.Stdout,
		registry:    registry,
		resultsDir:  "results",
		planReports: map[string]bool{},
	}
	for _, o := range opts {
		o(cfg)
	}

	// Written from a defer so every path out of this function produces a report,
	// including a setup death that never reaches a scenario. A report that only
	// appears once a run has scenarios to describe would be missing on exactly
	// the failures it was added to explain.
	//
	// Registered before the argument checks below for the same reason: an
	// unreadable path and an empty directory are the two ways a run ends before
	// it starts, and a consumer that finds no report at all cannot tell those
	// from a crash.
	rep := report.RunReport{}
	runStart := time.Now()
	defer func() {
		// A cancelled run is not a green run, wherever the cancel landed —
		// including after the last scenario passed, where the loop sets no
		// failure at all. Report and return value move together.
		if ctx.Err() != nil {
			rep.AddError("run cancelled: %s", ctx.Err())
			if err == nil {
				err = fmt.Errorf("run cancelled: %w", ctx.Err())
			}
		}
		rep.DurationMS = time.Since(runStart).Milliseconds()
		rep.Finalize()
		// Not folded into err: whether an unwritable report fails the run is a
		// separate decision.
		if writeErr := report.WriteJSON(cfg.jsonPath, rep, cfg.output); writeErr != nil {
			_, _ = fmt.Fprintf(cfg.output, "  json report: %s\n", writeErr)
		}
	}()

	files, err := collectFiles(args)
	if err != nil {
		rep.AddError("%s", err)
		return err
	}
	if len(files) == 0 {
		rep.AddError("no test files found")
		return errors.New("no test files found")
	}

	hasFailure := false
	var asyncSetupErr error
	planNames := map[string]string{}
	// halted is set by a plan teardown that timed out: its hook may still be
	// running against shared state, so the run starts nothing more.
	halted := false

	for _, f := range files {
		path := f.path
		if halted {
			_, _ = fmt.Fprintf(cfg.output, "— %s: skipped (previous plan teardown still running)\n", path)
			rep.Totals.Skipped++
			// A named plan is still reported, skipped, with no hook called.
			if data, err := os.ReadFile(path); err == nil && parser.IsPlan(string(data)) && !f.fromDir {
				reportPlan(cfg, &rep, skippedPlan(path, data, "previous plan teardown still running"))
			}
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			_, _ = fmt.Fprintf(cfg.output, "✗ %s: %s\n", path, err)
			rep.AddError("%s: %s", path, err)
			hasFailure = true
			continue
		}

		if parser.IsPlan(string(data)) {
			// A directory that holds a plan and its scenarios would run each
			// scenario twice; a plan runs when named.
			if f.fromDir {
				_, _ = fmt.Fprintf(cfg.output, "— %s: skipped (plan; name it to run)\n", path)
				rep.Totals.Skipped++
				continue
			}
			res := runPlan(ctx, cfg, &rep, path, data, planNames)
			written := reportPlan(cfg, &rep, res)
			hasFailure = hasFailure || !res.passed || !written
			halted = res.teardownTimedOut
			continue
		}

		td, err := parser.Parse(string(data))
		if err != nil {
			// A directory of scenarios normally also holds prose markdown (a
			// README). Carrying no Mermaid content at all makes it not-a-test,
			// so skip it rather than failing the whole run. Naming the file
			// explicitly still reports the error — that is a user mistake.
			//
			// The skip is narrow and loud on purpose. A scenario whose fence is
			// mistyped ("```mermai") also fails to parse, and silently dropping
			// THAT would turn a broken test into a green suite — the same
			// false-green this branch exists to avoid in the other direction.
			// isProseMarkdown keeps such a file in the failure path, and the
			// skip that does happen is printed so it is never invisible.
			if f.fromDir && errors.Is(err, parser.ErrNoMermaidBlock) && isProseMarkdown(data) {
				_, _ = fmt.Fprintf(cfg.output, "— %s: skipped (no mermaid block)\n", path)
				rep.Totals.Skipped++
				continue
			}
			_, _ = fmt.Fprintf(cfg.output, "✗ %s: %s\n", path, err)
			rep.AddError("%s: %s", path, err)
			hasFailure = true
			continue
		}

		// Apply benchmark overrides before validation so that, e.g., --calls
		// can satisfy the stop-condition rule in place of @duration.
		applyBenchmarkOverrides(td, cfg)
		applyAs(td, cfg.as)

		valErrs := validate.Validate(td)
		if len(valErrs) > 0 {
			for _, e := range valErrs {
				_, _ = fmt.Fprintf(cfg.output, "  validation: %s\n", e)
				rep.AddError("%s: validation: %s", path, e)
			}
			hasFailure = true
			continue
		}

		for _, w := range td.Warnings {
			_, _ = fmt.Fprintf(cfg.output, "  warning: %s\n", w)
		}

		if len(cfg.tags) > 0 && !matchesTags(td.Tags, cfg.tags) {
			continue
		}
		// Counted here, past the filter: Selected means "meant to run", so
		// Selected > Ran is a run that was cut short rather than one narrowed.
		rep.Totals.Selected++

		// Before the benchmark branch, so both paths re-key as asked.
		inheritDefaults(td)

		if td.Benchmark != nil {
			if !runBenchmark(ctx, cfg, &rep, path, td, nil) {
				hasFailure = true
			}
			continue
		}
		passed, asyncErr := runFunctional(ctx, cfg, &rep, path, td, nil)
		if asyncErr != nil {
			asyncSetupErr = asyncErr
		}
		if !passed || asyncSetupErr != nil {
			hasFailure = true
		}
	}

	// A refused report write is a run error without a failed scenario.
	if hasFailure || len(rep.Errors) > 0 {
		return errors.Join(errors.New("one or more tests failed"), asyncSetupErr)
	}
	return nil
}

// unregisteredActions names the scenario's @action hooks reg lacks, each once.
func unregisteredActions(reg *setup.Registry, td *types.TestDefinition) []string {
	var missing []string
	for _, step := range td.Steps {
		for _, a := range step.Actions {
			if _, ok := reg.GetAction(a.Name); !ok && !slices.Contains(missing, a.Name) {
				missing = append(missing, a.Name)
			}
		}
	}
	return missing
}

// runSetup runs the scenario's @setup.run hook, resolves its variables over
// base (a plan's, nil outside one) into the participants and re-validates
// them. On a failure it reports it, tears down what setup provisioned and
// returns ok false.
func runSetup(ctx context.Context, cfg *runConfig, rep *report.RunReport, path string, td *types.TestDefinition, base *variables.Variables) (fn setup.Func, res *setup.SetupResult, vars *variables.Variables, ok bool) {
	if missing := unregisteredActions(cfg.registry, td); len(missing) > 0 {
		cfg.entryFailure = fmt.Sprintf("@action %s not registered", strings.Join(missing, ", "))
		_, _ = fmt.Fprintf(cfg.output, "✗ %s: %s\n", path, cfg.entryFailure)
		rep.AddSetupError(errors.New(cfg.entryFailure))
		return nil, nil, nil, false
	}
	if td.Setup != nil && td.Setup.Run != "" {
		f, ok := cfg.registry.Get(td.Setup.Run)
		if !ok {
			_, _ = fmt.Fprintf(cfg.output, "✗ %s: setup function %q not registered\n", path, td.Setup.Run)
			cfg.entryFailure = fmt.Sprintf("setup function %q not registered", td.Setup.Run)
			rep.AddSetupError(errors.New(cfg.entryFailure))
			return nil, nil, nil, false
		}
		fn = f
		var err error
		res, err = fn.Setup(ctx, marshalParams(td.Setup.Params))
		if err != nil {
			_, _ = fmt.Fprintf(cfg.output, "✗ %s: setup %q failed: %s\n", path, td.Setup.Run, err)
			cfg.entryFailure = report.OneLine(fmt.Sprintf("setup %q failed: %s", td.Setup.Run, err))
			rep.AddSetupError(fmt.Errorf("setup %q failed: %w", td.Setup.Run, err))
			return nil, nil, nil, false
		}
	}
	// res is nil without a @setup.run.
	if res != nil {
		vars = res.Vars
	}
	vars = cfg.withCLIVars(entryVars(base, vars))
	if vars != nil {
		resolveParticipants(td, vars)
	}
	if rejectResolved(ctx, cfg, rep, path, td, fn) {
		return nil, nil, nil, false
	}
	return fn, res, vars, true
}

// entryVars is a plan entry's fresh variable set: a copy of the plan's, the
// scenario hook's merged on top (docs/specs/2026-10-21-test-plans-design.md,
// section 2). Outside a plan it is the scenario's own.
func entryVars(plan, scenario *variables.Variables) *variables.Variables {
	if plan == nil {
		return scenario
	}
	vars := variables.New()
	vars.Merge(plan)
	if scenario != nil {
		vars.Merge(scenario)
	}
	return vars
}

// awaitAsync waits for a setup's async job, or for ctx: a cancelled run must
// still reach its cleanup.
func awaitAsync(ctx context.Context, res *setup.SetupResult) error {
	if res == nil || res.AsyncJobResult == nil {
		return nil
	}
	select {
	case err := <-res.AsyncJobResult:
		return err
	case <-ctx.Done():
		return errors.New("async job: cancelled")
	}
}

// runBenchmark runs a benchmark scenario on shared endpoints: one per
// controlled participant, started once on its fixed port. The participant
// that sends the initial INVITE is driven per call via a Session; every
// other controlled participant is an autonomous UAS responder, running its
// side of the test on each server-created Session. This is what lets many
// calls share one socket without rebinding the port per call. It returns
// whether the benchmark passed. base is a plan's variables, nil outside one.
func runBenchmark(ctx context.Context, cfg *runConfig, rep *report.RunReport, path string, td *types.TestDefinition, base *variables.Variables) (passed bool) {
	setupFn, setupResult, vars, ok := runSetup(ctx, cfg, rep, path, td, base)
	if !ok {
		return false
	}
	addrMap := addressMap(td)
	overrides := hostOverrides(vars)

	clientName := firstInviteSender(td)
	// Without its client the process serves: a signal stops it judging new
	// calls, not its listeners or the calls it has; the deferred Stop
	// closes them after the drain.
	serve := !td.Runs(clientName)
	callCtx := ctx
	var srv *runner.Server
	if serve {
		callCtx = context.WithoutCancel(ctx)
		srv = runner.NewServer(td)
	}
	sharedEps := make(map[string]*endpoint.Diago)
	var responders []*runner.Responder
	// Every exit stops the shared endpoints and tears setup down.
	defer func() {
		for _, ep := range sharedEps {
			_ = ep.Stop()
		}
		if err := callTeardown(context.WithoutCancel(ctx), setupFn, td.Teardown, cfg.registry); err != nil {
			_, _ = fmt.Fprintf(cfg.output, "  teardown error: %v\n", err)
			rep.AddError("%s: teardown: %s", path, err)
			passed = false
		}
	}()
	for _, p := range td.Participants {
		if !td.Runs(p.Name) {
			continue
		}
		ep := endpoint.NewDiago(p.Name)
		// Before Start: a message can arrive as soon as it listens.
		ep.SetTargetResolver(func(name string) string { return addrMap[name] })
		if status, ok := types.OptionsStatus(td.OptionsAnswer, p.Name); ok {
			ep.AnswerOptions(status)
		}
		if len(overrides) > 0 {
			ep.SetHostOverrides(overrides)
		}
		if p.Name != clientName {
			// A server participant: it runs its side of the test on each
			// call its endpoint creates for an inbound INVITE.
			rs := runner.NewResponder(td, p.Name, vars)
			responders = append(responders, rs)
			if srv != nil {
				srv.Add(rs)
			}
			ep.OnNewCall(func(s *endpoint.Session) { rs.Serve(callCtx, s) })
		}
		pCfg := p
		if pCfg.Bind == "" {
			pCfg.Bind = "0.0.0.0:0"
		}
		if err := ep.Start(callCtx, pCfg); err != nil {
			_, _ = fmt.Fprintf(cfg.output, "✗ %s: start %s: %v\n", td.Name, p.Name, err)
			rep.Scenarios = append(rep.Scenarios, report.ScenarioFailure(
				path, td.Name, fmt.Sprintf("start %s: %v", p.Name, err)))
			return false
		}
		sharedEps[p.Name] = ep
	}

	callFactory := func(from, to string, withMedia bool) (map[string]endpoint.Endpoint, error) {
		clientEp := sharedEps[clientName]
		if clientEp == nil {
			return nil, fmt.Errorf("benchmark: no client endpoint %q", clientName)
		}
		return map[string]endpoint.Endpoint{clientName: clientEp.OpenCall("default", withMedia)}, nil
	}

	var gen runner.NumberGenerator
	if td.From != nil || td.To != nil {
		g, err := generate.NewGenerator(td.From, td.To)
		if err != nil {
			_, _ = fmt.Fprintf(cfg.output, "✗ %s: number generator: %v\n", td.Name, err)
			rep.Scenarios = append(rep.Scenarios, report.ScenarioFailure(
				path, td.Name, fmt.Sprintf("number generator: %v", err)))
			return false
		}
		gen = g
	}

	passed = true
	var results []report.BenchmarkResult
	switch {
	case serve:
		calls, duration := serveLimits(td, cfg.benchDuration)
		res := srv.Serve(ctx, calls, duration)
		_, _ = fmt.Fprint(cfg.output, report.RenderBenchmark(res))
		results = []report.BenchmarkResult{res}
	case len(td.Benchmark.Tiers) > 0:
		// Ramp mode: run each tier in sequence over the shared
		// endpoints, stopping at the first that fails.
		results = runner.RunRamp(ctx, td, callFactory, gen, vars, td.Benchmark.Tiers, cfg.benchDuration, responders...)
		_, _ = fmt.Fprint(cfg.output, report.RenderRamp(results, len(td.Benchmark.Tiers), ctx.Err() != nil))
		// An incomplete ramp is a failure: it either hit a wall (a
		// failing tier stops the loop) or was aborted. ctx.Err() also
		// catches a cancel INSIDE the final tier, where the result count
		// still equals the tier count but the last tier was cut short.
		if len(results) != len(td.Benchmark.Tiers) || ctx.Err() != nil {
			passed = false
		}
		// A ramp that stopped early ran fewer tiers than it has, and
		// every tier it DID run passed — so without this the report
		// would show all-green for a run that hit a wall.
		if len(results) != len(td.Benchmark.Tiers) {
			rep.AddError("%s: ramp stopped after %d of %d tiers",
				path, len(results), len(td.Benchmark.Tiers))
		}
	default:
		br := runner.NewBenchmarkRunner(td, callFactory, gen).WithVars(vars).WithResponders(responders...)
		benchResult := br.Run(ctx)

		md := report.RenderBenchmark(benchResult)
		_, _ = fmt.Fprint(cfg.output, md)
		results = []report.BenchmarkResult{benchResult}
	}

	// As runFunctional does: a failed async setup job fails the benchmark.
	asyncErr := awaitAsync(ctx, setupResult)
	if asyncErr != nil {
		rep.AddSetupError(asyncErr)
		passed = false
	}
	// An @options.answer reply that did not go out fails the benchmark.
	var answerErr error
	for name, ep := range sharedEps {
		for _, a := range ep.AutoAnswered() {
			if a.Err != nil {
				answerErr = errors.Join(answerErr, fmt.Errorf("%s: answering %s CSeq %d: %w", name, a.Method, a.CSeq, a.Err))
			}
		}
	}
	if answerErr != nil {
		_, _ = fmt.Fprintf(cfg.output, "✗ %s: %v\n", td.Name, answerErr)
		passed = false
	}
	for _, r := range results {
		sr := report.SummarizeBenchmark(path, r)
		if asyncErr != nil {
			failScenario(&sr, "async setup job failed: "+asyncErr.Error())
		}
		if answerErr != nil {
			failScenario(&sr, answerErr.Error())
		}
		passed = passed && sr.Passed
		rep.Scenarios = append(rep.Scenarios, sr)
	}
	return passed
}

// serveLimits is the call cap and duration a server-only run stops on: the
// benchmark's, or for a ramp, whose tier boundaries the server cannot see,
// the tiers' durations summed (each durationOverride when set).
func serveLimits(td *types.TestDefinition, durationOverride time.Duration) (calls int, duration time.Duration) {
	if len(td.Benchmark.Tiers) == 0 {
		return td.Benchmark.Calls, td.Benchmark.Duration
	}
	for _, t := range td.Benchmark.Tiers {
		if durationOverride > 0 {
			duration += durationOverride
		} else {
			duration += t.Duration
		}
	}
	return 0, duration
}

// failScenario marks a scenario report failed, with reason unless it has one.
func failScenario(sr *report.ScenarioReport, reason string) {
	sr.Passed = false
	if sr.Reason == "" {
		sr.Reason = report.OneLine(reason)
	}
}

// runFunctional runs one functional scenario: setup, one endpoint per
// controlled participant, the Runner, its reports, then teardown. It returns
// whether the scenario passed and its async setup job's error, if any. base
// is a plan's variables, nil outside one.
func runFunctional(ctx context.Context, cfg *runConfig, rep *report.RunReport, path string, td *types.TestDefinition, base *variables.Variables) (passed bool, asyncErr error) {
	setupFn, setupResult, setupVars, ok := runSetup(ctx, cfg, rep, path, td, base)
	if !ok {
		return false, nil
	}
	addrMap := addressMap(td)
	overrides := hostOverrides(setupVars)

	// Create diago endpoints for controlled participants.
	endpoints := make(map[string]endpoint.Endpoint)
	ledger := endpoint.NewSendLedger()
	for _, p := range td.Participants {
		if td.Runs(p.Name) {
			ep := endpoint.NewDiago(p.Name)
			ep.SetSendLedger(ledger)
			// Before Start: a message can arrive as soon as it listens.
			ep.LogHeaders(len(td.Every) > 0)
			ep.TrackRTP(td.AssertsMedia("rtp_continuous") || td.AssertsMedia("ssrc_constant") || td.AssertsMedia("rtp_max_gap") || td.AssertsMedia("rtp_absent"))
			ep.TrackFrames(td.AssertsMedia("frames_in_order"))
			ep.AnswerRefreshes(td.SessionRefresh == "answer")
			if td.TracksCopies(p.Name) {
				ep.CountCopies()
			}
			if status, ok := types.OptionsStatus(td.OptionsAnswer, p.Name); ok {
				ep.AnswerOptions(status)
			}
			ep.SetTargetResolver(func(name string) string { return addrMap[name] })
			if len(overrides) > 0 {
				ep.SetHostOverrides(overrides)
			}
			endpoints[p.Name] = ep
		}
	}

	// Open per-endpoint capture writers BEFORE Start (so the first
	// outbound packet is recorded). On any open error we degrade to
	// "no capture for this scenario" rather than failing the test —
	// pcap export is a debug accelerator, not a correctness gate.
	captureWriters := openCaptureWriters(td, endpoints, cfg.resultsDir)
	defer func() {
		for _, w := range captureWriters {
			_ = w.Close()
		}
	}()
	stopEndpoints := func() {
		for _, ep := range endpoints {
			_ = ep.Stop()
		}
	}

	startFailed := false
	for _, p := range td.Participants {
		ep, ok := endpoints[p.Name]
		if !ok {
			continue
		}
		if err := ep.Start(ctx, p); err != nil {
			_, _ = fmt.Fprintf(cfg.output, "✗ %s: failed to start %s: %s\n", path, p.Name, err)
			// Only the first: this loop keeps going after a failure, so a
			// scenario whose two endpoints both fail to bind would otherwise
			// appear twice and inflate the run's scenario count.
			if !startFailed {
				rep.Scenarios = append(rep.Scenarios, report.ScenarioFailure(
					path, td.Name, fmt.Sprintf("failed to start %s: %s", p.Name, err)))
			}
			startFailed = true
		}
	}
	if startFailed {
		stopEndpoints()
		if err := callTeardown(context.WithoutCancel(ctx), setupFn, td.Teardown, cfg.registry); err != nil {
			_, _ = fmt.Fprintf(cfg.output, "  teardown error: %s\n", err)
		}
		return false, nil
	}

	// Run the test.
	r := runner.New(td, endpoints, setupVars).WithActions(cfg.registry)
	if td.Split() {
		r.SkipForeignSteps()
	}
	result := r.Run(ctx)

	report.Console(cfg.output, result)

	if result.Error != nil {
		_, _ = fmt.Fprintf(cfg.output, "  ERROR: %s\n", result.Error)
	}

	md := report.RenderFunctional(result)
	_, _ = fmt.Fprint(cfg.output, md)

	mdPath := filepath.Join(cfg.resultsDir, td.Name+".md")
	switch {
	case cfg.planReports[mdPath]:
		_, _ = fmt.Fprintf(cfg.output, "✗ %s: report %s is a plan's report in this run; not written\n", path, mdPath)
		rep.AddError("%s: report %s is a plan's report in this run; not written", path, mdPath)
	default:
		err := os.MkdirAll(cfg.resultsDir, 0o755)
		if err == nil {
			err = os.WriteFile(mdPath, []byte(md), 0o644)
		}
		if err != nil {
			_, _ = fmt.Fprintf(cfg.output, "✗ %s: report %s: %v\n", path, mdPath, err)
			rep.AddError("%s: report %s: %s", path, mdPath, err)
		}
	}

	asyncErr = awaitAsync(ctx, setupResult)

	// Built after the async wait so a scenario failed by its async setup job
	// is reported as failed, not as a pass with an unrelated run-level error.
	sr := report.SummarizeFunctional(path, result)
	if asyncErr != nil {
		failScenario(&sr, "async setup job failed: "+asyncErr.Error())
		rep.AddSetupError(asyncErr)
	}
	rep.Scenarios = append(rep.Scenarios, sr)
	passed = result.Passed

	stopEndpoints()
	if err := callTeardown(context.WithoutCancel(ctx), setupFn, td.Teardown, cfg.registry); err != nil {
		_, _ = fmt.Fprintf(cfg.output, "  teardown error: %s\n", err)
		rep.AddError("%s: teardown: %s", path, err)
		passed = false
	}
	return passed, asyncErr
}

// addressMap is each participant's wire address for target resolution: its
// target, else its bind.
func addressMap(td *types.TestDefinition) map[string]string {
	m := make(map[string]string)
	for _, p := range td.Participants {
		if p.Bind != "" {
			m[p.Name] = p.Bind
		}
		if p.Target != "" {
			m[p.Name] = p.Target
		}
	}
	return m
}

// hostOverrides are the `host_override:<host>` setup variables: hostnames
// that will not resolve locally (a DUT's Contact or Record-Route in local
// dev) mapped to the address to use. Nil without variables.
func hostOverrides(vars *variables.Variables) map[string]string {
	if vars == nil {
		return nil
	}
	overrides := make(map[string]string)
	for k, v := range vars.All() {
		if after, ok := strings.CutPrefix(k, "host_override:"); ok {
			overrides[after] = v
		}
	}
	return overrides
}

// openCaptureWriters creates a per-endpoint pcap writer under
// results/<test-name>/<endpoint>.pcap and wires it into each endpoint
// via SetCapture. Returns the open writers so callers can close them
// at test teardown.
//
// No-op when td.CaptureDisabled is true (the scenario opted out via
// `%% @capture none`). On any open error the per-endpoint writer is
// skipped and a log line is emitted — capture is a debug accelerator
// and must not fail the test.
func openCaptureWriters(td *types.TestDefinition, endpoints map[string]endpoint.Endpoint, resultsDir string) []*capture.Writer {
	if td == nil || td.CaptureDisabled {
		return nil
	}
	if len(endpoints) == 0 {
		return nil
	}
	if td.Name == "" {
		// Scenario has no @name annotation — skip capture rather than
		// littering ./results with un-attributable files.
		return nil
	}
	dir := filepath.Join(resultsDir, td.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("capture: mkdir %q: %v", dir, err)
		return nil
	}
	writers := make([]*capture.Writer, 0, len(endpoints))
	for name, ep := range endpoints {
		path := filepath.Join(dir, name+".pcap")
		w, err := capture.New(path)
		if err != nil {
			log.Printf("capture: open %q: %v", path, err)
			continue
		}
		ep.SetCapture(w)
		writers = append(writers, w)
	}
	return writers
}

// marshalParams converts SetupConfig.Params to json.RawMessage. If a "_raw"
// key exists (set by the parser for inline JSON), it is used directly.
// Otherwise the full map is marshaled.
func marshalParams(params map[string]string) json.RawMessage {
	if params == nil {
		return json.RawMessage("{}")
	}
	if raw, ok := params["_raw"]; ok {
		return json.RawMessage(raw)
	}
	b, err := json.Marshal(params)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}

// resolveParticipants replaces {var} placeholders in participant settings
// with values from the setup variables.
func resolveParticipants(td *types.TestDefinition, vars *variables.Variables) {
	for i := range td.Participants {
		for _, s := range td.Participants[i].Settings() {
			*s.Value = vars.Resolve(*s.Value)
		}
	}
}

// rejectResolved re-validates the participants after setup variables
// resolved into them, which Validate could not see. On errors it reports
// them, tears setup down and returns true.
func rejectResolved(ctx context.Context, cfg *runConfig, rep *report.RunReport, path string, td *types.TestDefinition, setupFn setup.Func) bool {
	errs := validate.Participants(td)
	for _, e := range errs {
		_, _ = fmt.Fprintf(cfg.output, "  validation (after setup): %s\n", e)
		rep.AddError("%s: validation (after setup): %s", path, e)
	}
	if len(errs) == 0 {
		return false
	}
	if err := callTeardown(context.WithoutCancel(ctx), setupFn, td.Teardown, cfg.registry); err != nil {
		_, _ = fmt.Fprintf(cfg.output, "  teardown error: %s\n", err)
	}
	return true
}

// callTeardown invokes teardown logic. If a separate teardown hook is
// configured (teardown.Run differs from the setup hook), it is looked up
// from the registry and its Teardown method is called. Otherwise the setup
// hook's own Teardown method is used.
//
// Separate teardown hooks (teardown.Run != the setup hook) must be independently
// stateless — they cannot depend on state created during Setup() since Setup() was
// never called on the teardown hook instance. This is a constraint of the setup.Func
// interface where Teardown() is designed to clean up its own Setup()'s resources.
//
// If the hook implements setup.FuncWithTeardownParams and @teardown.params is set,
// TeardownWithParams is called with the raw JSON. Otherwise the base Teardown() is used.
func callTeardown(ctx context.Context, setupFn setup.Func, teardown *types.SetupConfig, reg *setup.Registry) error {
	var fn setup.Func
	if teardown != nil && teardown.Run != "" {
		var ok bool
		fn, ok = reg.Get(teardown.Run)
		if !ok {
			return fmt.Errorf("teardown hook %q not registered", teardown.Run)
		}
	} else if setupFn != nil {
		fn = setupFn
	}

	if fn == nil {
		return nil
	}

	// If teardown params exist and the hook supports them, use TeardownWithParams.
	if teardown != nil && teardown.Params != nil {
		if fwp, ok := fn.(setup.FuncWithTeardownParams); ok {
			params := marshalParams(teardown.Params)
			return fwp.TeardownWithParams(ctx, params)
		}
	}

	return fn.Teardown(ctx)
}

// collectedFile is one discovered test file. fromDir records whether it came
// from expanding a directory argument rather than being named on the command
// line — the run loop uses that to decide whether a non-scenario `.md` (a
// README sitting next to the tests) is a skip or a failure.
type collectedFile struct {
	path    string
	fromDir bool
}

// isProseMarkdown reports whether a file that failed to yield a Mermaid block
// is plain documentation rather than a scenario someone got wrong. A scenario
// always names the diagram type, so the absence of "sequenceDiagram" anywhere
// in the file is the signal: a mistyped fence, a truncated file, or a bad
// indent all leave that word behind and stay in the failure path.
func isProseMarkdown(data []byte) bool {
	return !bytes.Contains(data, []byte("sequenceDiagram"))
}

// collectFiles expands directories to *.md files and returns all file paths.
func collectFiles(args []string) ([]collectedFile, error) {
	var files []collectedFile

	for _, arg := range args {
		info, err := os.Stat(arg)
		if err != nil {
			return nil, fmt.Errorf("cannot access %s: %w", arg, err)
		}

		if info.IsDir() {
			matches, err := filepath.Glob(filepath.Join(arg, "*.md"))
			if err != nil {
				return nil, fmt.Errorf("glob failed for %s: %w", arg, err)
			}
			for _, m := range matches {
				files = append(files, collectedFile{path: m, fromDir: true})
			}
		} else {
			files = append(files, collectedFile{path: arg})
		}
	}

	return files, nil
}

// matchesTags returns true if the test has at least one tag in the filter.
// firstInviteSender returns the participant that sends the initial INVITE — the
// benchmark's client, driven per call. Falls back to the first Send step's
// sender, then the first controlled participant.
func firstInviteSender(td *types.TestDefinition) string {
	for _, s := range td.Steps {
		if s.Type == types.StepTypeSend && strings.EqualFold(s.Method, "INVITE") {
			return s.From
		}
	}
	for _, s := range td.Steps {
		if s.Type == types.StepTypeSend {
			return s.From
		}
	}
	for _, p := range td.Participants {
		if p.Type != types.ParticipantTypeDUT {
			return p.Name
		}
	}
	return ""
}

func matchesTags(testTags, filter []string) bool {
	tagSet := make(map[string]bool, len(testTags))
	for _, t := range testTags {
		tagSet[t] = true
	}
	for _, f := range filter {
		if tagSet[f] {
			return true
		}
	}
	return false
}

// ParseTags splits a comma-separated tag string into a slice of trimmed tags.
func ParseTags(s string) []string {
	return parser.ParseTags(s)
}

// inheritDefaults copies the scenario-wide media defaults onto the
// controlled participants: @srtp.rekey for every run, @media.send_cn for a
// functional one only, as a benchmark endpoint's CN generator would read the
// current call.
func inheritDefaults(td *types.TestDefinition) {
	md := td.MediaDefaults
	if md == nil {
		return
	}
	for i := range td.Participants {
		p := &td.Participants[i]
		if !p.IsControlled() {
			continue
		}
		if md.SRTPRekey {
			p.SRTPRekey = true
		}
		if md.SendCN && td.Benchmark == nil {
			p.SendCN = true
		}
	}
}
