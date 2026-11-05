package report

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

// StdoutPrefix marks a JSON run report written to stdout. The suite's human
// output shares that stream — a Kubernetes Job has no second channel — so the
// consumer needs a stable anchor to cut the document back out:
//
//	sed -n 's/^SIPMAID_JSON //p' suite.log | jq .
//
// The whole report is one line for the same reason: a multi-line document
// cannot be recovered from interleaved output by any tool that reads a line at
// a time.
const StdoutPrefix = "SIPMAID_JSON "

// Run phases. A consumer that only reads Phase can already tell the two
// failures apart that matter most: the suite broke before it could test
// anything, or it tested and something failed.
const (
	// PhaseSetup means no scenario ran because setup failed. The scenario
	// list is empty and SetupError carries the cause.
	PhaseSetup = "setup"
	// PhaseComplete means the run reached the end of its file list. It says
	// nothing about the verdict — read Passed for that.
	PhaseComplete = "complete"
)

// RunReport is the machine-readable outcome of one sipmaid invocation.
//
// It describes the RUN, not the scenarios. That distinction is the whole point:
// a suite whose setup dies produces no scenario results at all, and a format
// that can only describe scenarios has nothing to say about the most common way
// a suite fails. Such a run still yields a complete, valid report here — one
// with Phase "setup" and SetupError set.
type RunReport struct {
	Phase      string `json:"phase"`
	Passed     bool   `json:"passed"`
	DurationMS int64  `json:"duration_ms"`

	Totals RunTotals `json:"totals"`

	// SetupError is the @setup.run failure, recorded once however many
	// scenarios it aborted. A setup hook is free to cache its first failure and
	// return it to every later scenario (pee's does), which writes one console
	// line per scenario for a single underlying fault.
	SetupError string `json:"setup_error,omitempty"`

	// Errors holds run-level faults that are not a scenario verdict and not a
	// setup failure: an unreadable file, a parse error, a validation error.
	Errors []string `json:"errors,omitempty"`

	Scenarios []ScenarioReport `json:"scenarios"`

	// Plans holds each plan's outcome, its skipped entries included.
	Plans []PlanReport `json:"plans,omitempty"`
}

// RunTotals counts scenarios by outcome. Selected counts scenarios that passed
// the tag filter and so were meant to run; Ran counts those that reached a
// verdict. Selected > 0 with Ran == 0 is the signature of a setup death, and
// Selected == 0 is the signature of a tag filter that matched nothing — a case
// that otherwise exits 0 and reads as a green run.
type RunTotals struct {
	Selected int `json:"selected"`
	Ran      int `json:"ran"`
	Passed   int `json:"passed"`
	Failed   int `json:"failed"`
	Skipped  int `json:"skipped"`
	// Checks counts plan checks; absent from a run with none.
	Checks CheckTotals `json:"checks,omitzero"`
}

// CheckTotals counts plan checks by outcome.
type CheckTotals struct {
	Ran     int `json:"ran"`
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
}

// ScenarioReport is one scenario's outcome.
type ScenarioReport struct {
	Name       string `json:"name"`
	File       string `json:"file"`
	Passed     bool   `json:"passed"`
	DurationMS int64  `json:"duration_ms"`

	// Reason is a single rendered line naming why this scenario failed, empty
	// when it passed. sipmaid derives it because sipmaid is what knows which
	// step or assertion broke first; a consumer assembling this from the nested
	// fields would be reimplementing that choice in jq or shell.
	Reason string `json:"reason,omitempty"`

	FailedStep       *StepReport       `json:"failed_step,omitempty"`
	FailedAssertions []AssertionReport `json:"failed_assertions,omitempty"`
	Benchmark        *BenchmarkSummary `json:"benchmark,omitempty"`

	// Plan names the plan the scenario ran in; empty when run alone.
	Plan string `json:"plan,omitempty"`

	// Dialogs are the Call-IDs the controlled participants' dialogs carried,
	// by participant then dialog name.
	Dialogs []CallID `json:"dialogs,omitempty"`
}

type StepReport struct {
	Index  int    `json:"index"`
	Dialog string `json:"dialog"`
	Label  string `json:"label"`
	Error  string `json:"error,omitempty"`
}

type AssertionReport struct {
	StepIndex int    `json:"step_index"`
	Dialog    string `json:"dialog"`
	Domain    string `json:"domain"`
	// Participant is the endpoint a media check judged; a "both" check
	// reports one entry per participant.
	Participant string `json:"participant,omitempty"`
	Subject     string `json:"subject"`
	Operator    string `json:"operator"`
	Expected    string `json:"expected"`
	Actual      string `json:"actual"`
	Error       string `json:"error,omitempty"`
}

// BenchmarkSummary is the gating subset of a BenchmarkResult. The per-second
// time series and ramp profile are deliberately absent: they are a few hundred
// samples that no alert reads, and the markdown report already carries them.
type BenchmarkSummary struct {
	TotalCalls  int            `json:"total_calls"`
	Successful  int            `json:"successful"`
	Failed      int            `json:"failed"`
	PassPercent float64        `json:"pass_percent"`
	Threshold   float64        `json:"threshold"`
	CPSTarget   int            `json:"cps_target"`
	CPSAchieved float64        `json:"cps_achieved"`
	LatencyP95  int64          `json:"latency_p95_ms"`
	LatencyP99  int64          `json:"latency_p99_ms"`
	Failures    map[string]int `json:"failures,omitempty"`
	Server      *ServerSummary `json:"server,omitempty"`
	ServerOnly  bool           `json:"server_only,omitempty"`
}

// ServerSummary is a benchmark's server role: the calls its server
// participants answered, judged against the same threshold.
type ServerSummary struct {
	TotalCalls  int            `json:"total_calls"`
	Successful  int            `json:"successful"`
	Failed      int            `json:"failed"`
	PassPercent float64        `json:"pass_percent"`
	Failures    map[string]int `json:"failures,omitempty"`
}

// AddSetupError records a setup failure. Only the first is kept: a hook that
// caches its failure returns the identical error for every later scenario, and
// a list of forty copies of one string is not more informative than one.
func (r *RunReport) AddSetupError(err error) {
	if err == nil || r.SetupError != "" {
		return
	}
	// Never empty: Finalize reads this field as the "setup died" sentinel.
	if msg := OneLine(err.Error()); msg != "" {
		r.SetupError = msg
	} else {
		r.SetupError = "setup failed with an empty error"
	}
}

// AddError records a run-level fault, skipping one already recorded verbatim.
// Capped in Finalize, not here: two faults differing only past the cap dedupe
// to one if capped first.
func (r *RunReport) AddError(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if slices.Contains(r.Errors, msg) {
		return
	}
	r.Errors = append(r.Errors, msg)
}

// Finalize derives the totals, the phase and the overall verdict from what was
// recorded. Call it once, after the run loop.
//
// A run is Passed only if every scenario passed AND nothing else went wrong AND
// at least one scenario ran. That last clause is the important one: a tag that
// matches nothing runs cleanly to completion, and calling that a pass is how a
// typo promotes a release nobody tested.
func (r *RunReport) Finalize() {
	// Never null: a consumer iterating .scenarios[] must not have to special-case
	// a run that ended before it produced any — which is exactly the run whose
	// report is being read under pressure.
	if r.Scenarios == nil {
		r.Scenarios = []ScenarioReport{}
	}
	// Capped here so AddError could dedupe on the full strings. Idempotent.
	for i, e := range r.Errors {
		r.Errors[i] = OneLine(e)
	}
	r.Totals.Ran = len(r.Scenarios)
	r.Totals.Passed, r.Totals.Failed = 0, 0
	for _, s := range r.Scenarios {
		if s.Passed {
			r.Totals.Passed++
		} else {
			r.Totals.Failed++
		}
	}
	if r.Totals.Selected < r.Totals.Ran {
		r.Totals.Selected = r.Totals.Ran
	}
	r.Totals.Checks = CheckTotals{}
	plansPassed := true
	for _, p := range r.Plans {
		plansPassed = plansPassed && p.Passed
		for _, e := range p.Entries {
			if e.Kind != PlanEntryCheck {
				continue
			}
			switch e.Status {
			case StatusPassed:
				r.Totals.Checks.Ran++
				r.Totals.Checks.Passed++
			case StatusFailed:
				r.Totals.Checks.Ran++
				r.Totals.Checks.Failed++
			default:
				r.Totals.Checks.Skipped++
			}
		}
	}
	ran := r.Totals.Ran + r.Totals.Checks.Ran

	r.Phase = PhaseComplete
	if ran == 0 && r.SetupError != "" {
		r.Phase = PhaseSetup
	}

	r.Passed = ran > 0 &&
		r.Totals.Failed == 0 &&
		r.Totals.Checks.Failed == 0 &&
		plansPassed &&
		r.SetupError == "" &&
		len(r.Errors) == 0
}

// WriteJSON writes the report to path. An empty path disables JSON output; the
// path "-" writes to stdout, one prefixed line (see StdoutPrefix).
func WriteJSON(path string, r RunReport, stdout io.Writer) error {
	if path == "" {
		return nil
	}
	b, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("marshal run report: %w", err)
	}
	if path == "-" {
		_, err = fmt.Fprintf(stdout, "%s%s\n", StdoutPrefix, b)
		return err
	}
	// Indented on disk: a file is read by a person at least as often as by a
	// tool, and nothing has to cut it out of a log line by line.
	b, err = json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal run report: %w", err)
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// SummarizeFunctional converts a rendered functional result into its scenario
// report, deriving Reason.
func SummarizeFunctional(file string, fr FunctionalResult) ScenarioReport {
	s := ScenarioReport{
		Name:       fr.Name,
		File:       file,
		Passed:     fr.Passed,
		DurationMS: fr.Duration.Milliseconds(),
		Dialogs:    fr.CallIDs,
	}
	if fr.Passed {
		return s
	}

	for _, a := range fr.Assertions {
		if a.Result.Passed {
			continue
		}
		// Capped: a body assertion's Actual is the whole part, and with "-" the
		// report is one log line that a log driver splits into invalid JSON.
		expFlat, actFlat := flatten(a.Result.Rule.Value), flatten(a.Result.Actual)
		expected, actual := OneLine(expFlat), OneLine(actFlat)
		// Two values can bound to the same excerpt; "expected X, got X" would
		// read as a broken harness rather than the mismatch it is.
		if expected == actual && a.Result.Rule.Value != a.Result.Actual {
			if expFlat == actFlat {
				actual += " (differs only in whitespace)"
			} else {
				actual += " (differs beyond this excerpt)"
			}
		}
		var participant string
		if a.Result.Rule.Domain == types.AssertMedia {
			participant = a.Result.Rule.Selector
		}
		s.FailedAssertions = append(s.FailedAssertions, AssertionReport{
			StepIndex:   a.StepIndex,
			Dialog:      a.Dialog,
			Domain:      string(a.Result.Rule.Domain),
			Participant: participant,
			Subject:     a.Result.Rule.Subject,
			Operator:    string(a.Result.Rule.Operator),
			Expected:    expected,
			Actual:      actual,
			Error:       flattenLine(a.Result.Error),
		})
	}
	for _, st := range fr.Steps {
		if st.Passed {
			continue
		}
		s.FailedStep = &StepReport{
			Index:  st.Index,
			Dialog: st.Dialog,
			Label:  st.Label,
			Error:  OneLine(errString(st.Error)),
		}
		break
	}

	s.Reason = functionalReason(s, fr.Error)
	return s
}

// functionalReason picks the one line that best explains a failure.
//
// A failed assertion wins over the step that carried it: the step reports
// "assertion failed", the assertion reports which value was wrong and what it
// actually was. The step is the fallback because a transport or timeout failure
// produces no assertion at all, and the scenario-level error is last because it
// is usually a restatement of one of the two.
func functionalReason(s ScenarioReport, runErr error) string {
	if len(s.FailedAssertions) > 0 {
		a := s.FailedAssertions[0]
		subject := a.Subject
		if a.Domain != "" {
			subject = a.Domain + "." + a.Subject
		}
		if a.Participant != "" {
			subject = a.Participant + " " + subject
		}
		actual := a.Actual
		if actual == "" {
			actual = "(nothing)"
		}
		return fmt.Sprintf("assert %s: expected %s, got %s", subject, a.Expected, actual)
	}
	if s.FailedStep != nil {
		label := strings.TrimSpace(s.FailedStep.Label)
		where := label
		if s.FailedStep.Dialog != "" {
			where = s.FailedStep.Dialog + " " + label
		}
		if s.FailedStep.Error != "" {
			return fmt.Sprintf("step %d (%s): %s", s.FailedStep.Index, where, OneLine(s.FailedStep.Error))
		}
		return fmt.Sprintf("step %d (%s) failed", s.FailedStep.Index, where)
	}
	if runErr != nil {
		return OneLine(runErr.Error())
	}
	return "failed with no recorded step or assertion error"
}

// SummarizeBenchmark converts a benchmark result into its scenario report.
func SummarizeBenchmark(file string, br BenchmarkResult) ScenarioReport {
	s := ScenarioReport{
		Name:       br.Name,
		File:       file,
		Passed:     br.Passed,
		DurationMS: br.Duration.Milliseconds(),
		Benchmark: &BenchmarkSummary{
			TotalCalls:  br.TotalCalls,
			Successful:  br.Successful,
			Failed:      br.Failed,
			PassPercent: br.PassPercent,
			Threshold:   br.Threshold,
			CPSTarget:   br.CPSTarget,
			CPSAchieved: br.CPSAchieved,
			LatencyP95:  br.Latency.P95.Milliseconds(),
			LatencyP99:  br.Latency.P99.Milliseconds(),
			Failures:    failureCounts(br),
			ServerOnly:  br.ServerOnly,
		},
	}
	if srv := br.Server; srv != nil {
		s.Benchmark.Server = &ServerSummary{
			TotalCalls:  srv.TotalCalls,
			Successful:  srv.Successful,
			Failed:      srv.Failed,
			PassPercent: srv.PassPercent,
			Failures:    failureCounts(*srv),
		}
	}
	if !br.Passed {
		var reasons []string
		if br.PassPercent < br.Threshold {
			reasons = append(reasons, benchmarkReason(br))
		}
		if srv := br.Server; srv != nil && !srv.Passed {
			reasons = append(reasons, "server role: "+benchmarkReason(*srv))
		}
		// A ramp tier that under-drove its load fails above the threshold.
		if len(reasons) == 0 {
			reasons = append(reasons, benchmarkReason(br))
		}
		s.Reason = strings.Join(reasons, "; ")
	}
	return s
}

// failureCounts is br's failure categories keyed by name, nil when none.
func failureCounts(br BenchmarkResult) map[string]int {
	if len(br.Failures) == 0 {
		return nil
	}
	out := make(map[string]int, len(br.Failures))
	for cat, n := range br.Failures {
		out[string(cat)] = n
	}
	return out
}

// benchmarkReason renders the pass rate against its threshold, plus the failure
// categories that account for the shortfall. The categories are what turn "the
// benchmark failed" into a direction to look in.
func benchmarkReason(br BenchmarkResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "pass rate %.1f%% below threshold %.1f%% (%d/%d calls failed)",
		br.PassPercent, br.Threshold, br.Failed, br.TotalCalls)

	if len(br.Failures) == 0 {
		return b.String()
	}
	cats := make([]string, 0, len(br.Failures))
	for cat := range br.Failures {
		cats = append(cats, string(cat))
	}
	// Most frequent first, then by name so equal counts render deterministically.
	slices.SortFunc(cats, func(a, b string) int {
		if c := cmp.Compare(br.Failures[FailCategory(b)], br.Failures[FailCategory(a)]); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	parts := make([]string, 0, len(cats))
	for _, c := range cats {
		part := fmt.Sprintf("%s: %d", c, br.Failures[FailCategory(c)])
		// The top category's most common message, which is the difference
		// between "transport: 22" and knowing the far end refused the connection.
		if d := br.FailureDetails[FailCategory(c)]; len(d) > 0 && len(parts) == 0 {
			part += " — " + OneLine(d[0].Detail)
		}
		parts = append(parts, part)
	}
	b.WriteString("; ")
	b.WriteString(strings.Join(parts, ", "))
	return b.String()
}

// ScenarioFailure builds a report for a scenario that never reached the runner
// — an endpoint that would not start, a number generator that would not build.
// It has no steps and no assertions, so the caller supplies the reason.
func ScenarioFailure(file, name, reason string) ScenarioReport {
	return ScenarioReport{Name: name, File: file, Passed: false, Reason: OneLine(reason)}
}

// flatten collapses a data value onto one line, uncapped. Cutting at the first
// newline would render two mismatched SDP bodies as `expected v=0, got v=0`.
func flatten(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// flattenLine is flatten plus the bound.
func flattenLine(s string) string {
	return OneLine(flatten(s))
}

// OneLine bounds a message — an error or a step failure — to its first
// non-blank line. A wrapped error can carry a whole embedded SIP message; the
// head identifies the fault and the full text stays in the markdown report.
func OneLine(s string) string {
	// Non-blank, because fmt.Errorf("\n%s", out) would reduce to "".
	s = strings.TrimSpace(s)
	for line := range strings.SplitSeq(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			s = line
			break
		}
	}
	return truncate(s)
}
