package sipmaid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/setup"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/validate"
	"github.com/46labs/sipmaid/pkg/variables"
)

// plannedEntry is a spliced plan entry and whether the tag filter selected
// it; a scenario's ref is relative to the plan's directory, path to the run's.
type plannedEntry struct {
	types.SplicedEntry
	selected  bool
	ref, path string
}

// preflightPlan checks everything the plan at path needs before its setup
// runs: parse, includes, benchmark overrides, validation, tag selection and
// the registry (docs/specs/2026-10-21-test-plans-design.md, section 4). Any
// error means no hook may be called; the plan comes back named either way
// when it parsed.
func preflightPlan(cfg *runConfig, path string, data []byte) (*types.Plan, []plannedEntry, []string) {
	p, err := parsePlan(path, data)
	if err != nil {
		return p, nil, strings.Split(err.Error(), "\n")
	}
	spliced, valErrs := validate.ValidatePlan(path, p, func(td *types.TestDefinition) {
		applyBenchmarkOverrides(td, cfg)
		applyAs(td, cfg.as)
	})
	var errs []string
	for _, e := range valErrs {
		errs = append(errs, e.String())
	}
	errs = append(errs, resolvePlanHooks(cfg.registry, p, spliced)...)
	if len(errs) > 0 {
		return p, nil, errs
	}
	entries := selectEntries(spliced, cfg.tags)
	if dir, err := filepath.Abs(filepath.Dir(path)); err == nil {
		for i := range entries {
			e := &entries[i]
			if e.Kind != types.PlanEntryRun {
				continue
			}
			e.ref, e.path = e.File, e.File
			if rel, err := filepath.Rel(dir, e.File); err == nil {
				e.ref, e.path = filepath.ToSlash(rel), filepath.Join(filepath.Dir(path), rel)
			}
		}
	}
	return p, entries, nil
}

// resolvePlanHooks names every hook and check the plan calls that the
// registry lacks.
func resolvePlanHooks(reg *setup.Registry, p *types.Plan, spliced []types.SplicedEntry) []string {
	var errs []string
	need := func(where string, c *types.SetupConfig) {
		if c == nil || c.Run == "" {
			return
		}
		if _, ok := reg.Get(c.Run); !ok {
			errs = append(errs, fmt.Sprintf("%s: setup function %q not registered", where, c.Run))
		}
	}
	need("@setup.run", p.Setup)
	need("@teardown.run", p.Teardown)
	for _, e := range spliced {
		switch {
		case e.Kind == types.PlanEntryRun && e.Scenario != nil:
			need(e.Path+": @setup.run", e.Scenario.Setup)
			need(e.Path+": @teardown.run", e.Scenario.Teardown)
			for _, name := range unregisteredActions(reg, e.Scenario) {
				errs = append(errs, fmt.Sprintf("%s: @action %q not registered", e.Path, name))
			}
		case e.Kind == types.PlanEntryCheck:
			if _, ok := reg.GetCheck(e.Check); !ok {
				errs = append(errs, fmt.Sprintf("@check %s: check not registered", e.Check))
			}
		}
	}
	return errs
}

// selectEntries applies the tag filter: a scenario by its own @tags, a check
// with after= when all its scenarios are selected, any other check by its
// tags= (an untagged one only with no filter).
func selectEntries(spliced []types.SplicedEntry, filter []string) []plannedEntry {
	out := make([]plannedEntry, len(spliced))
	selected := map[string]bool{}
	for i, e := range spliced {
		sel := len(filter) == 0
		switch {
		case e.Kind == types.PlanEntryRun:
			sel = sel || matchesTags(e.Scenario.Tags, filter)
			if sel {
				selected[e.Scenario.Name] = true
			}
		case len(e.After) > 0:
			sel = true
			for _, a := range e.After {
				sel = sel && selected[a]
			}
		default:
			sel = sel || matchesTags(e.Tags, filter)
		}
		out[i] = plannedEntry{SplicedEntry: e, selected: sel}
	}
	return out
}

// defaultTeardownTimeout bounds plan teardown without @teardown.timeout.
const defaultTeardownTimeout = 5 * time.Minute

// Plan phases: how far a plan got.
const (
	planPhasePreflight = "preflight"
	planPhaseSetup     = "setup"
	planPhaseComplete  = "complete"
)

// entryOutcome is how one plan entry ended.
type entryOutcome struct {
	status   string
	reason   string
	duration time.Duration
}

// planResult is one plan's run.
type planResult struct {
	path    string
	plan    *types.Plan // nil when the plan did not parse
	phase   string
	errs    []string // preflight
	entries []plannedEntry
	// outcomes runs parallel to entries; empty after a failed preflight.
	outcomes []entryOutcome
	// cancelled is a run stopped before the plan's setup, which never ran.
	cancelled        bool
	setupErr         error
	asyncErr         error
	teardownErr      error
	teardownTimedOut bool
	passed           bool
}

// runPlan runs the plan at path: preflight, setup once, the entries in order,
// the async job, then teardown under its bound
// (docs/specs/2026-10-21-test-plans-design.md, section 4). names holds the
// plans already run, by name, to their paths.
func runPlan(ctx context.Context, cfg *runConfig, rep *report.RunReport, path string, data []byte, names map[string]string) *planResult {
	res := &planResult{path: path, phase: planPhasePreflight}
	p, entries, errs := preflightPlan(cfg, path, data)
	if p != nil {
		if prev, dup := names[p.Name]; dup {
			errs = append(errs, fmt.Sprintf("plan name %q is already used by %s", p.Name, prev))
		} else {
			names[p.Name] = path
		}
	}
	res.plan = p
	_, _ = fmt.Fprintf(cfg.output, "▶ plan %s\n", path)
	if len(errs) > 0 {
		res.errs = errs
		for _, e := range errs {
			_, _ = fmt.Fprintf(cfg.output, "  preflight: %s\n", e)
		}
		return res
	}
	res.entries = entries
	res.outcomes = make([]entryOutcome, len(entries))
	for _, e := range entries {
		if e.Kind != types.PlanEntryRun {
			continue
		}
		// As a scenario run alone prints them, before tag selection.
		for _, w := range e.Scenario.Warnings {
			_, _ = fmt.Fprintf(cfg.output, "  warning: %s: %s\n", e.Path, w)
		}
		if e.selected {
			rep.Totals.Selected++
		}
	}

	res.phase = planPhaseSetup
	if ctx.Err() != nil {
		// A stopped run provisions nothing more.
		res.cancelled = true
		res.setupErr = fmt.Errorf("run cancelled: %w", ctx.Err())
		res.skipAll("run cancelled")
		return res
	}
	var fn setup.Func
	var setupRes *setup.SetupResult
	if p.Setup != nil && p.Setup.Run != "" {
		fn, _ = cfg.registry.Get(p.Setup.Run) // preflight resolved it
		var err error
		if setupRes, err = fn.Setup(ctx, marshalParams(p.Setup.Params)); err != nil {
			res.setupErr = err
			_, _ = fmt.Fprintf(cfg.output, "✗ plan %s: setup %q failed: %s\n", p.Name, p.Setup.Run, err)
			rep.AddSetupError(fmt.Errorf("plan %s: setup %q failed: %w", p.Name, p.Setup.Run, err))
			res.skipAll("plan setup failed")
			return res
		}
	}
	res.phase = planPhaseComplete
	var planVars *variables.Variables
	if setupRes != nil {
		planVars = setupRes.Vars
	}
	planVars = cfg.withCLIVars(planVars)

	runPlanEntries(ctx, cfg, rep, res, planVars)

	res.asyncErr = awaitAsync(ctx, setupRes)
	res.teardownErr, res.teardownTimedOut = planTeardown(ctx, cfg, p, fn)
	if res.asyncErr != nil {
		_, _ = fmt.Fprintf(cfg.output, "✗ plan %s: async setup job: %s\n", p.Name, res.asyncErr)
		rep.AddSetupError(fmt.Errorf("plan %s: async setup job: %w", p.Name, res.asyncErr))
	}
	if res.teardownErr != nil {
		_, _ = fmt.Fprintf(cfg.output, "✗ plan %s: teardown: %s\n", p.Name, res.teardownErr)
	}

	ran := false
	res.passed = res.asyncErr == nil && res.teardownErr == nil
	for _, o := range res.outcomes {
		ran = ran || o.status != report.StatusSkipped
		res.passed = res.passed && o.status != report.StatusFailed
	}
	// A cancel that skipped selected entries is not a pass.
	res.passed = res.passed && ran && ctx.Err() == nil
	return res
}

// skipAll skips every entry for reason; a filtered entry keeps "filtered".
func (res *planResult) skipAll(reason string) {
	for i, e := range res.entries {
		res.outcomes[i] = entryOutcome{status: report.StatusSkipped, reason: reason}
		if !e.selected {
			res.outcomes[i].reason = "filtered"
		}
	}
}

// runPlanEntries runs the selected entries in order, recording each outcome.
func runPlanEntries(ctx context.Context, cfg *runConfig, rep *report.RunReport, res *planResult, planVars *variables.Variables) {
	stopped := false
	scenarioStatus := map[string]string{} // scenario @name to its outcome
	for i, e := range res.entries {
		out := &res.outcomes[i]
		switch {
		case !e.selected:
			*out = entryOutcome{status: report.StatusSkipped, reason: "filtered"}
		case stopped:
			*out = entryOutcome{status: report.StatusSkipped, reason: "on_failure stop: an earlier entry failed"}
		case ctx.Err() != nil:
			*out = entryOutcome{status: report.StatusSkipped, reason: "run cancelled"}
		default:
			if why := unmetAfter(e, scenarioStatus); why != "" {
				*out = entryOutcome{status: report.StatusSkipped, reason: why}
				break
			}
			start := time.Now()
			if e.Kind == types.PlanEntryRun {
				*out = runPlanScenario(ctx, cfg, rep, e, res.plan.Name, planVars)
			} else {
				*out = runPlanCheck(ctx, cfg, e, planVars)
			}
			out.duration = time.Since(start)
		}
		if out.status == report.StatusSkipped && e.selected {
			_, _ = fmt.Fprintf(cfg.output, "— %s: skipped (%s)\n", entryLabel(e), out.reason)
		}
		if e.Kind == types.PlanEntryRun {
			scenarioStatus[e.Scenario.Name] = out.status
		}
		stopped = stopped || (out.status == report.StatusFailed && res.plan.OnFailure == types.OnFailureStop)
	}
}

// unmetAfter is why a check cannot run: an after= scenario that did not pass.
func unmetAfter(e plannedEntry, status map[string]string) string {
	for _, a := range e.After {
		switch status[a] {
		case report.StatusPassed:
		case report.StatusFailed:
			return fmt.Sprintf("after=%s: the scenario failed", a)
		default:
			return fmt.Sprintf("after=%s: the scenario did not run", a)
		}
	}
	return ""
}

// entryLabel names an entry on the console.
func entryLabel(e plannedEntry) string {
	if e.Kind == types.PlanEntryCheck {
		return "check " + e.Check + " (" + e.Node + ")"
	}
	return e.path
}

// runPlanScenario runs a @run entry with the plan's variables under its own.
func runPlanScenario(ctx context.Context, cfg *runConfig, rep *report.RunReport, e plannedEntry, plan string, planVars *variables.Variables) entryOutcome {
	td := e.Scenario
	inheritDefaults(td)
	first, firstErr := len(rep.Scenarios), len(rep.Errors)
	cfg.entryFailure = ""
	var passed bool
	if td.Benchmark != nil {
		passed = runBenchmark(ctx, cfg, rep, e.path, td, planVars)
	} else {
		var asyncErr error
		passed, asyncErr = runFunctional(ctx, cfg, rep, e.path, td, planVars)
		passed = passed && asyncErr == nil
	}
	for i := first; i < len(rep.Scenarios); i++ {
		rep.Scenarios[i].Plan = plan
	}
	if passed {
		return entryOutcome{status: report.StatusPassed}
	}
	return entryOutcome{status: report.StatusFailed, reason: failureReason(rep, first, firstErr, cfg.entryFailure)}
}

// failureReason is why a scenario entry failed: its first failed scenario
// report, else its setup failure, else the first run error it recorded.
func failureReason(rep *report.RunReport, first, firstErr int, entryFailure string) string {
	for _, sr := range rep.Scenarios[first:] {
		if !sr.Passed && sr.Reason != "" {
			return sr.Reason
		}
	}
	if entryFailure != "" {
		return entryFailure
	}
	if len(rep.Errors) > firstErr {
		return report.OneLine(rep.Errors[firstErr])
	}
	return "failed"
}

// runPlanCheck calls a @check with its own copy of the plan's variables.
func runPlanCheck(ctx context.Context, cfg *runConfig, e plannedEntry, planVars *variables.Variables) entryOutcome {
	c, _ := cfg.registry.GetCheck(e.Check) // preflight resolved it
	params := e.Params
	if params == nil {
		params = json.RawMessage("{}")
	}
	vars := variables.New()
	if planVars != nil {
		vars.Merge(planVars)
	}
	if err := c.Check(ctx, params, vars); err != nil {
		_, _ = fmt.Fprintf(cfg.output, "✗ %s: %s\n", entryLabel(e), err)
		return entryOutcome{status: report.StatusFailed, reason: report.OneLine(err.Error())}
	}
	_, _ = fmt.Fprintf(cfg.output, "✓ %s\n", entryLabel(e))
	return entryOutcome{status: report.StatusPassed}
}

// planTeardown runs the plan's teardown on its own goroutine, under a context
// that outlives the run's cancel and ends at the @teardown.timeout bound. A
// hook that ignores its context is abandoned at the bound: timedOut is true
// and the hook may still be running.
func planTeardown(ctx context.Context, cfg *runConfig, p *types.Plan, setupFn setup.Func) (err error, timedOut bool) {
	if setupFn == nil && (p.Teardown == nil || p.Teardown.Run == "") {
		return nil, false
	}
	bound := p.TeardownTimeout
	if bound == 0 {
		bound = defaultTeardownTimeout
	}
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bound)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- callTeardown(tctx, setupFn, p.Teardown, cfg.registry) }()
	select {
	case err = <-done:
		return err, false
	case <-tctx.Done():
		return fmt.Errorf("teardown timed out after %s", bound), true
	}
}

// parsePlan parses the plan at path, named for its file when it has no
// @name; the plan is partial when err is set.
func parsePlan(path string, data []byte) (*types.Plan, error) {
	p, err := parser.ParsePlan(string(data))
	if p != nil && p.Name == "" {
		p.Name = fileName(path)
	}
	return p, err
}

func fileName(path string) string {
	return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
}

// skippedPlan is a plan the run did not start, reported failed in preflight.
func skippedPlan(path string, data []byte, reason string) *planResult {
	p, _ := parsePlan(path, data)
	return &planResult{path: path, plan: p, phase: planPhasePreflight, errs: []string{"skipped: " + reason}}
}

// report is the plan's entry in the run report.
func (res *planResult) report() report.PlanReport {
	pr := report.PlanReport{
		Path:          res.path,
		Name:          fileName(res.path),
		Phase:         res.phase,
		Passed:        res.passed,
		Error:         strings.Join(res.errs, "; "),
		SetupError:    errText(res.setupErr),
		AsyncError:    errText(res.asyncErr),
		TeardownError: errText(res.teardownErr),
		Entries:       []report.PlanEntry{},
	}
	if p := res.plan; p != nil {
		pr.Name = p.Name
		hasSetup := p.Setup != nil && p.Setup.Run != ""
		setupRan := res.phase == planPhaseComplete
		if hasSetup {
			switch {
			case res.phase == planPhasePreflight || res.cancelled:
				pr.SetupStatus = report.StatusSkipped
			case res.setupErr != nil || res.asyncErr != nil:
				pr.SetupStatus = report.StatusFailed
			default:
				pr.SetupStatus = report.StatusPassed
			}
		}
		if hasSetup || (p.Teardown != nil && p.Teardown.Run != "") {
			switch {
			case !setupRan:
				pr.TeardownStatus = report.StatusSkipped
			case res.teardownErr != nil:
				pr.TeardownStatus = report.StatusFailed
			default:
				pr.TeardownStatus = report.StatusPassed
			}
		}
	}
	for i, e := range res.entries {
		o := res.outcomes[i]
		pe := report.PlanEntry{
			Kind: report.PlanEntryScenario, Ref: e.ref, Node: e.Node, Include: e.Include, SourceNode: e.SourceNode,
			Status: o.status, Reason: o.reason, DurationMS: o.duration.Milliseconds(),
		}
		if e.Kind == types.PlanEntryCheck {
			pe.Kind, pe.Ref = report.PlanEntryCheck, e.Check
		}
		pr.Entries = append(pr.Entries, pe)
	}
	return pr
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	if s := report.OneLine(err.Error()); s != "" {
		return s
	}
	return "failed with an empty error"
}

// reportPlan adds the plan to the run report, prints its summary and writes
// results/plans/<name>.md; false when the write was refused or failed.
func reportPlan(cfg *runConfig, rep *report.RunReport, res *planResult) bool {
	pr := res.report()
	rep.Plans = append(rep.Plans, pr)

	counts := map[string]int{}
	for _, e := range pr.Entries {
		counts[e.Status]++
	}
	mark, verdict := "✓", "passed"
	if !pr.Passed {
		mark, verdict = "✗", "FAILED in "+pr.Phase
	}
	_, _ = fmt.Fprintf(cfg.output, "%s plan %s %s: %d passed, %d failed, %d skipped\n",
		mark, pr.Name, verdict, counts[report.StatusPassed], counts[report.StatusFailed], counts[report.StatusSkipped])

	var chart string
	var declared map[string]bool
	if res.plan != nil {
		chart, declared = res.plan.Chart, res.plan.Declared
	}
	dir := filepath.Join(cfg.resultsDir, "plans")
	path := filepath.Join(dir, pr.Name+".md")
	fail := func(format string, args ...any) bool {
		msg := fmt.Sprintf(format, args...)
		_, _ = fmt.Fprintf(cfg.output, "✗ %s\n", msg)
		rep.AddError("%s", msg)
		return false
	}
	if cfg.planReports[path] {
		return fail("%s: plan report %s was written earlier in this run; not written", res.path, path)
	}
	// Only an earlier plan report is replaced, never a file an author wrote.
	switch old, err := os.ReadFile(path); {
	case err == nil && !strings.HasPrefix(string(old), report.PlanReportMarker):
		return fail("%s: %s exists and is not a plan report; not written", res.path, path)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return fail("%s: plan report: %s; not written", res.path, err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fail("%s: plan report: %s", res.path, err)
	}
	if err := os.WriteFile(path, []byte(report.RenderPlan(pr, chart, declared)), 0o644); err != nil {
		return fail("%s: plan report: %s", res.path, err)
	}
	cfg.planReports[path] = true
	return true
}
