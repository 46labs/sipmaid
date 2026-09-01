package report

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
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
	Subject   string `json:"subject"`
	Operator  string `json:"operator"`
	Expected  string `json:"expected"`
	Actual    string `json:"actual"`
	Error     string `json:"error,omitempty"`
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
}

// AddSetupError records a setup failure. Only the first is kept: a hook that
// caches its failure returns the identical error for every later scenario, and
// a list of forty copies of one string is not more informative than one.
func (r *RunReport) AddSetupError(err error) {
	if err == nil || r.SetupError != "" {
		return
	}
	r.SetupError = err.Error()
}

// AddError records a run-level fault, skipping one already recorded verbatim.
func (r *RunReport) AddError(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	for _, e := range r.Errors {
		if e == msg {
			return
		}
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

	r.Phase = PhaseComplete
	if r.Totals.Ran == 0 && r.SetupError != "" {
		r.Phase = PhaseSetup
	}

	r.Passed = r.Totals.Ran > 0 &&
		r.Totals.Failed == 0 &&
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
	}
	if fr.Passed {
		return s
	}

	for _, a := range fr.Assertions {
		if a.Result.Passed {
			continue
		}
		s.FailedAssertions = append(s.FailedAssertions, AssertionReport{
			StepIndex: a.StepIndex,
			Dialog:    a.Dialog,
			Domain:    string(a.Result.Rule.Domain),
			Subject:   a.Result.Rule.Subject,
			Operator:  string(a.Result.Rule.Operator),
			Expected:  a.Result.Rule.Value,
			Actual:    a.Result.Actual,
			Error:     a.Result.Error,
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
			Error:  st.Error,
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
			return fmt.Sprintf("step %d (%s): %s", s.FailedStep.Index, where, firstLine(s.FailedStep.Error))
		}
		return fmt.Sprintf("step %d (%s) failed", s.FailedStep.Index, where)
	}
	if runErr != nil {
		return firstLine(runErr.Error())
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
		},
	}
	if len(br.Failures) > 0 {
		s.Benchmark.Failures = make(map[string]int, len(br.Failures))
		for cat, n := range br.Failures {
			s.Benchmark.Failures[string(cat)] = n
		}
	}
	if !br.Passed {
		s.Reason = benchmarkReason(br)
	}
	return s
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
	sort.Slice(cats, func(i, j int) bool {
		ci, cj := br.Failures[FailCategory(cats[i])], br.Failures[FailCategory(cats[j])]
		if ci != cj {
			return ci > cj
		}
		return cats[i] < cats[j]
	})
	parts := make([]string, 0, len(cats))
	for _, c := range cats {
		part := fmt.Sprintf("%s: %d", c, br.Failures[FailCategory(c)])
		// The top category's most common message, which is the difference
		// between "transport: 22" and knowing the far end refused the connection.
		if d := br.FailureDetails[FailCategory(c)]; len(d) > 0 && len(parts) == 0 {
			part += " — " + firstLine(d[0].Detail)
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
	return ScenarioReport{Name: name, File: file, Passed: false, Reason: reason}
}

// firstLine keeps a reason to one line and one screen. A wrapped Go error can
// carry an embedded SIP message; the head of it identifies the fault, and the
// full text is in the console output and the markdown report either way.
func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxDetailLen {
		s = string(r[:maxDetailLen]) + "…"
	}
	return s
}
