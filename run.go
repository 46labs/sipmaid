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

	// Benchmark overrides. Non-zero values replace the matching field on a
	// test's parsed BenchmarkConfig before validation. They tune existing
	// benchmark tests (mirroring `just e2e bench [cps] [calls]`); they do not
	// turn a functional test into a benchmark.
	benchCPS      int
	benchCalls    int
	benchDuration time.Duration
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

// Run executes sipmaid test scenarios from the given file paths or
// directories. Directories are expanded to *.md files. Returns an error if
// any test fails. The result is named for the cancellation check below.
func Run(ctx context.Context, args []string, opts ...RunOption) (err error) {
	cfg := &runConfig{
		output:   os.Stdout,
		registry: registry,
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
		return fmt.Errorf("no test files found")
	}

	hasFailure := false
	var asyncSetupErr error

	for _, f := range files {
		path := f.path
		data, err := os.ReadFile(path)
		if err != nil {
			_, _ = fmt.Fprintf(cfg.output, "✗ %s: %s\n", path, err)
			rep.AddError("%s: %s", path, err)
			hasFailure = true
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
		inheritSRTPRekey(td)

		if td.Benchmark != nil {
			// Run setup (same as functional path).
			var benchVars *variables.Variables
			var benchSetupFn setup.Func
			if td.Setup != nil && td.Setup.Run != "" {
				fn, ok := cfg.registry.Get(td.Setup.Run)
				if !ok {
					_, _ = fmt.Fprintf(cfg.output, "✗ %s: setup function %q not registered\n", path, td.Setup.Run)
					rep.AddSetupError(fmt.Errorf("setup function %q not registered", td.Setup.Run))
					hasFailure = true
					continue
				}
				benchSetupFn = fn
				params := marshalParams(td.Setup.Params)
				res, err := fn.Setup(ctx, params)
				if err != nil {
					_, _ = fmt.Fprintf(cfg.output, "✗ %s: setup %q failed: %s\n", path, td.Setup.Run, err)
					rep.AddSetupError(fmt.Errorf("setup %q failed: %w", td.Setup.Run, err))
					hasFailure = true
					continue
				}
				benchVars = res.Vars
			}
			if benchVars != nil {
				resolveParticipants(td, benchVars)
			}
			if rejectResolved(ctx, cfg, &rep, path, td, benchSetupFn) {
				hasFailure = true
				continue
			}

			// Build address map for target resolution.
			benchAddrMap := make(map[string]string)
			for _, p := range td.Participants {
				if p.Bind != "" {
					benchAddrMap[p.Name] = p.Bind
				}
				if p.Target != "" {
					benchAddrMap[p.Name] = p.Target
				}
			}

			// Build host overrides from setup vars.
			var benchHostOverrides map[string]string
			if benchVars != nil {
				benchHostOverrides = make(map[string]string)
				for k, v := range benchVars.All() {
					if after, ok := strings.CutPrefix(k, "host_override:"); ok {
						benchHostOverrides[after] = v
					}
				}
			}

			// Concurrent-dialog benchmark model: create ONE shared endpoint per
			// controlled participant, started once on its fixed port. The client
			// (the participant that sends the initial INVITE) is driven per call
			// via a Session; every other controlled participant is an autonomous
			// UAS responder — each inbound INVITE server-creates a Session on
			// which the participant's side of the test is run. This is what lets
			// many calls share one socket without rebinding the port per call.
			clientName := firstInviteSender(td)
			sharedEps := make(map[string]*endpoint.Diago)
			startErr := false
			for _, p := range td.Participants {
				if p.Type == types.ParticipantTypeDUT {
					continue
				}
				ep := endpoint.NewDiago(p.Name)
				pCfg := p
				if pCfg.Bind == "" {
					pCfg.Bind = "0.0.0.0:0"
				}
				if err := ep.Start(ctx, pCfg); err != nil {
					_, _ = fmt.Fprintf(cfg.output, "✗ %s: start %s: %v\n", td.Name, p.Name, err)
					rep.Scenarios = append(rep.Scenarios, report.ScenarioFailure(
						path, td.Name, fmt.Sprintf("start %s: %v", p.Name, err)))
					startErr = true
					break
				}
				ep.SetTargetResolver(func(name string) string { return benchAddrMap[name] })
				if len(benchHostOverrides) > 0 {
					ep.SetHostOverrides(benchHostOverrides)
				}
				sharedEps[p.Name] = ep
			}
			if startErr {
				for _, ep := range sharedEps {
					_ = ep.Stop()
				}
				hasFailure = true
				continue
			}

			// Server participants: autonomous responder running their side of
			// the test on each server-created call.
			for name, ep := range sharedEps {
				if name == clientName {
					continue
				}
				serverName, serverEp := name, ep
				serverEp.OnNewCall(func(s *endpoint.Session) {
					// Stop the server-created call when its side completes so it
					// is deregistered and its RTP port is released — otherwise
					// server calls accumulate for the endpoint's lifetime and a
					// long run exhausts ports. The shared socket stays up.
					defer func() { _ = s.Stop() }()
					// {from}/{to} come from the INVITE this call was created by, not
					// from the UAC that placed it: the benchmark tracks no UAC<->UAS
					// correlation, and a DUT may rewrite the numbers in between. A URI
					// with no user part is left unset, so it still warns rather than
					// resolving to "" as if the value were known.
					vars := variables.New()
					from, to := s.InitialInviteUsers()
					if from != "" {
						vars.Set("from", from)
					}
					if to != "" {
						vars.Set("to", to)
					}
					runner.New(td, map[string]endpoint.Endpoint{serverName: s}, vars).SkipForeignSteps().Run(ctx)
				})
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
					hasFailure = true
					continue
				}
				gen = g
			}

			if len(td.Benchmark.Tiers) > 0 {
				// Ramp mode: run each tier in sequence over the shared
				// endpoints, stopping at the first that fails.
				results := runner.RunRamp(ctx, td, callFactory, gen, td.Benchmark.Tiers, cfg.benchDuration)
				_, _ = fmt.Fprint(cfg.output, report.RenderRamp(results, len(td.Benchmark.Tiers), ctx.Err() != nil))
				// An incomplete ramp is a failure: it either hit a wall (a
				// failing tier stops the loop) or was aborted. ctx.Err() also
				// catches a cancel INSIDE the final tier, where the result count
				// still equals the tier count but the last tier was cut short.
				if len(results) != len(td.Benchmark.Tiers) || ctx.Err() != nil {
					hasFailure = true
				}
				for _, r := range results {
					if !r.Passed {
						hasFailure = true
					}
					rep.Scenarios = append(rep.Scenarios, report.SummarizeBenchmark(path, r))
				}
				// A ramp that stopped early ran fewer tiers than it has, and
				// every tier it DID run passed — so without this the report
				// would show all-green for a run that hit a wall.
				if len(results) != len(td.Benchmark.Tiers) {
					rep.AddError("%s: ramp stopped after %d of %d tiers",
						path, len(results), len(td.Benchmark.Tiers))
				}
			} else {
				br := runner.NewBenchmarkRunner(td, callFactory, gen)
				benchResult := br.Run(ctx)

				md := report.RenderBenchmark(benchResult)
				_, _ = fmt.Fprint(cfg.output, md)

				rep.Scenarios = append(rep.Scenarios, report.SummarizeBenchmark(path, benchResult))
				if !benchResult.Passed {
					hasFailure = true
				}
			}

			// Tear down the shared endpoints (closes the sockets).
			for _, ep := range sharedEps {
				_ = ep.Stop()
			}

			// Run teardown.
			if benchSetupFn != nil {
				if err := callTeardown(ctx, benchSetupFn, td, cfg.registry); err != nil {
					_, _ = fmt.Fprintf(cfg.output, "  teardown error: %v\n", err)
				}
			}
			continue
		}

		// Run setup if configured.
		var setupFn setup.Func
		var setupResult *setup.SetupResult
		if td.Setup != nil && td.Setup.Run != "" {
			fn, ok := cfg.registry.Get(td.Setup.Run)
			if !ok {
				_, _ = fmt.Fprintf(cfg.output, "✗ %s: setup function %q not registered\n", path, td.Setup.Run)
				rep.AddSetupError(fmt.Errorf("setup function %q not registered", td.Setup.Run))
				hasFailure = true
				continue
			}
			setupFn = fn

			params := marshalParams(td.Setup.Params)
			setupResult, err = fn.Setup(ctx, params)
			if err != nil {
				_, _ = fmt.Fprintf(cfg.output, "✗ %s: setup %q failed: %s\n", path, td.Setup.Run, err)
				rep.AddSetupError(fmt.Errorf("setup %q failed: %w", td.Setup.Run, err))
				hasFailure = true
				continue
			}
		}

		// Resolve variables into participant configs. setupResult is nil
		// when the scenario has no @setup.run — guard before dereferencing.
		if setupResult != nil && setupResult.Vars != nil {
			resolveParticipants(td, setupResult.Vars)
		}
		if rejectResolved(ctx, cfg, &rep, path, td, setupFn) {
			hasFailure = true
			continue
		}

		// Inherit MediaDefaults.SendCN onto controlled participants
		// that haven't opted in/out individually (cluster 5 #5).
		// SendCN=false is the zero value, so "scenario-wide on,
		// per-participant unset" behaves correctly.
		if td.MediaDefaults != nil && td.MediaDefaults.SendCN {
			for i := range td.Participants {
				if td.Participants[i].IsControlled() {
					td.Participants[i].SendCN = true
				}
			}
		}

		// Create diago endpoints for controlled participants.
		endpoints := make(map[string]endpoint.Endpoint)
		for _, p := range td.Participants {
			if p.IsControlled() {
				ep := endpoint.NewDiago(p.Name)
				// Before Start: a message can arrive as soon as it listens.
				ep.LogHeaders(len(td.Every) > 0)
				ep.TrackRTP(td.AssertsMedia("rtp_continuous") || td.AssertsMedia("ssrc_constant"))
				ep.AnswerRefreshes(td.SessionRefresh == "answer")
				endpoints[p.Name] = ep
			}
		}

		// Open per-endpoint capture writers BEFORE Start (so the first
		// outbound packet is recorded). On any open error we degrade to
		// "no capture for this scenario" rather than failing the test —
		// pcap export is a debug accelerator, not a correctness gate.
		captureWriters := openCaptureWriters(td, endpoints, cfg.output)
		// captureClosed guards against double-close in the explicit
		// teardown path below; the deferred close is the safety net
		// for panics or early-return paths.
		captureClosed := false
		closeCaptureWriters := func() {
			if captureClosed {
				return
			}
			captureClosed = true
			for _, w := range captureWriters {
				_ = w.Close()
			}
		}
		defer closeCaptureWriters()

		// Build address map from participant configs.
		addrMap := make(map[string]string)
		for _, p := range td.Participants {
			if p.Bind != "" {
				addrMap[p.Name] = p.Bind
			}
			if p.Target != "" {
				addrMap[p.Name] = p.Target
			}
		}

		// Start endpoints and set up target resolution.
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
				hasFailure = true
				startFailed = true
				continue
			}
			if dep, ok := ep.(*endpoint.Diago); ok {
				dep.SetTargetResolver(func(name string) string {
					return addrMap[name]
				})
				if setupResult != nil && setupResult.Vars != nil {
					overrides := make(map[string]string)
					for k, v := range setupResult.Vars.All() {
						if after, ok := strings.CutPrefix(k, "host_override:"); ok {
							overrides[after] = v
						}
					}
					if len(overrides) > 0 {
						dep.SetHostOverrides(overrides)
					}
				}
			}
		}
		stopEndpoints := func() {
			for _, ep := range endpoints {
				_ = ep.Stop()
			}
		}

		if startFailed {
			stopEndpoints()
			closeCaptureWriters()
			if err := callTeardown(ctx, setupFn, td, cfg.registry); err != nil {
				_, _ = fmt.Fprintf(cfg.output, "  teardown error: %s\n", err)
			}
			continue
		}

		// Run the test.
		var setupVars *variables.Variables
		if setupResult != nil {
			setupVars = setupResult.Vars
		}
		r := runner.New(td, endpoints, setupVars)
		result := r.Run(ctx)

		runner.Console(cfg.output, result)

		if result.Error != nil {
			_, _ = fmt.Fprintf(cfg.output, "  ERROR: %s\n", result.Error)
		}

		fr := convertResult(result, td)
		md := report.RenderFunctional(fr)
		_, _ = fmt.Fprint(cfg.output, md)

		if err := os.MkdirAll("results", 0755); err == nil {
			_ = os.WriteFile(filepath.Join("results", td.Name+".md"), []byte(md), 0644)
		}

		// scenarioAsyncErr is scoped to this iteration. asyncSetupErr outlives the
		// loop and is only assigned when a scenario actually has an async job, so
		// reading it here would attribute one scenario's async failure to every
		// later scenario that has no async job of its own.
		var scenarioAsyncErr error
		if setupResult != nil && setupResult.AsyncJobResult != nil {
			scenarioAsyncErr = <-setupResult.AsyncJobResult
			asyncSetupErr = scenarioAsyncErr
		}

		// Built after the async wait so a scenario failed by its async setup job
		// is reported as failed, not as a pass with an unrelated run-level error.
		sr := report.SummarizeFunctional(path, fr)
		if scenarioAsyncErr != nil {
			sr.Passed = false
			if sr.Reason == "" {
				sr.Reason = report.OneLine(fmt.Sprintf("async setup job failed: %s", scenarioAsyncErr))
			}
			rep.AddSetupError(scenarioAsyncErr)
		}
		rep.Scenarios = append(rep.Scenarios, sr)

		if !result.Passed || asyncSetupErr != nil {
			hasFailure = true
		}

		stopEndpoints()
		closeCaptureWriters()
		if err := callTeardown(ctx, setupFn, td, cfg.registry); err != nil {
			_, _ = fmt.Fprintf(cfg.output, "  teardown error: %s\n", err)
			rep.AddError("%s: teardown: %s", path, err)
			hasFailure = true
		}
	}

	if hasFailure {
		return errors.Join(fmt.Errorf("one or more tests failed"), asyncSetupErr)
	}
	return nil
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
func openCaptureWriters(td *types.TestDefinition, endpoints map[string]endpoint.Endpoint, _ io.Writer) []*capture.Writer {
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
	dir := filepath.Join("results", td.Name)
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

// convertResult maps a runner.Result to a report.FunctionalResult for markdown rendering.
func convertResult(r runner.Result, td *types.TestDefinition) report.FunctionalResult {
	fr := report.FunctionalResult{
		Name:     r.Name,
		Passed:   r.Passed,
		Duration: r.Duration,
		Dialogs:  r.Dialogs,
		Error:    r.Error,
	}
	for _, s := range r.Steps {
		fr.Steps = append(fr.Steps, report.StepResult{
			Index:    s.Index,
			Dialog:   s.Dialog,
			Label:    s.Expected,
			Duration: s.Duration,
			Passed:   s.Passed,
			Error:    errorString(s.Error),
		})
	}
	for _, a := range r.Assertions {
		fr.Assertions = append(fr.Assertions, report.AssertionResult{
			StepIndex: a.StepIndex,
			Dialog:    a.Dialog,
			Result:    a.Result,
		})
	}
	for _, rf := range r.Refreshes {
		fr.Refreshes = append(fr.Refreshes, report.Refresh{Participant: rf.Participant, Method: rf.Method, CSeq: rf.CSeq, At: rf.At})
	}
	for _, name := range r.Dialogs {
		if trans, ok := r.DialogTransitions[name]; ok {
			fr.DialogTransitions = append(fr.DialogTransitions, report.DialogTransition{
				Name:        name,
				Transitions: trans,
			})
		}
	}
	// Populate media results from media steps in the test definition.
	for i, s := range r.Steps {
		if i < len(td.Steps) && td.Steps[i].Type == types.StepTypeMedia {
			mr := report.MediaResult{
				Dialog:     s.Dialog,
				Duration:   s.Duration,
				AudioScore: s.AudioScore,
			}
			if td.Steps[i].Media != nil {
				mr.Participants = td.Steps[i].From + " / " + td.Steps[i].To
			}
			// Populate SRTP, Codec, Bidirectional, SSRCStable from assertion results.
			for _, a := range r.Assertions {
				if a.StepIndex != td.Steps[i].Index || a.Result.Rule.Domain != types.AssertMedia {
					continue
				}
				switch a.Result.Rule.Subject {
				case "srtp":
					if a.Result.Passed {
						mr.SRTP = a.Result.Rule.Value
					}
				case "crypto":
					if a.Result.Passed {
						if mr.SRTP != "" {
							mr.SRTP += " " + a.Result.Rule.Value
						} else {
							mr.SRTP = a.Result.Rule.Value
						}
					}
				case "codec":
					if a.Result.Passed {
						mr.Codec = a.Result.Rule.Value
					}
				case "bidirectional":
					mr.Bidirectional = a.Result.Passed
				case "ssrc_stable":
					mr.SSRCStable = a.Result.Passed
				}
			}
			fr.Media = append(fr.Media, mr)
		}
	}
	return fr
}

// errorString converts an error to a string, returning empty string for nil.
func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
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
	if err := callTeardown(ctx, setupFn, td, cfg.registry); err != nil {
		_, _ = fmt.Fprintf(cfg.output, "  teardown error: %s\n", err)
	}
	return true
}

// callTeardown invokes teardown logic. If a separate teardown hook is
// configured (td.Teardown.Run differs from the setup hook), it is looked up
// from the registry and its Teardown method is called. Otherwise the setup
// hook's own Teardown method is used.
//
// Separate teardown hooks (td.Teardown.Run != td.Setup.Run) must be independently
// stateless — they cannot depend on state created during Setup() since Setup() was
// never called on the teardown hook instance. This is a constraint of the setup.Func
// interface where Teardown() is designed to clean up its own Setup()'s resources.
//
// If the hook implements setup.FuncWithTeardownParams and @teardown.params is set,
// TeardownWithParams is called with the raw JSON. Otherwise the base Teardown() is used.
func callTeardown(ctx context.Context, setupFn setup.Func, td *types.TestDefinition, reg *setup.Registry) error {
	var fn setup.Func
	if td.Teardown != nil && td.Teardown.Run != "" {
		var ok bool
		fn, ok = reg.Get(td.Teardown.Run)
		if !ok {
			return fmt.Errorf("teardown hook %q not registered", td.Teardown.Run)
		}
	} else if setupFn != nil {
		fn = setupFn
	}

	if fn == nil {
		return nil
	}

	// If teardown params exist and the hook supports them, use TeardownWithParams.
	if td.Teardown != nil && td.Teardown.Params != nil {
		if fwp, ok := fn.(setup.FuncWithTeardownParams); ok {
			params := marshalParams(td.Teardown.Params)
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
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var tags []string
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t != "" {
			tags = append(tags, t)
		}
	}
	return tags
}

// inheritSRTPRekey copies a test's @srtp.rekey onto its controlled
// participants.
func inheritSRTPRekey(td *types.TestDefinition) {
	if td.MediaDefaults == nil || !td.MediaDefaults.SRTPRekey {
		return
	}
	for i := range td.Participants {
		if td.Participants[i].IsControlled() {
			td.Participants[i].SRTPRekey = true
		}
	}
}
