package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The case the whole format exists for: setup died, so there are no scenarios
// to describe. The report must still say what happened.
func TestFinalizeSetupDeath(t *testing.T) {
	r := RunReport{Totals: RunTotals{Selected: 40}}
	r.AddSetupError(errors.New(`setup "pee.provision" failed: auth: status 401`))
	r.AddSetupError(errors.New(`setup "pee.provision" failed: auth: status 401`))
	r.Finalize()

	assert.Equal(t, PhaseSetup, r.Phase)
	assert.False(t, r.Passed)
	assert.Equal(t, 40, r.Totals.Selected)
	assert.Equal(t, 0, r.Totals.Ran)
	// A cached setup failure reaches AddSetupError once per aborted scenario.
	assert.Contains(t, r.SetupError, "status 401")
}

// A tag filter that matches nothing runs cleanly and exits 0. Calling that a
// pass is how a typo promotes a release nobody tested.
func TestFinalizeNoScenariosIsNotAPass(t *testing.T) {
	r := RunReport{}
	r.Finalize()

	assert.Equal(t, PhaseComplete, r.Phase)
	assert.False(t, r.Passed, "a run with zero scenarios must not report passed")
	assert.Equal(t, 0, r.Totals.Selected)

	// jq's .scenarios[] cannot iterate null, and the run that ended before it
	// produced any scenario is exactly the one being read under pressure.
	b, err := json.Marshal(r)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"scenarios":[]`)
}

func TestFinalizeCountsAndVerdict(t *testing.T) {
	r := RunReport{
		Totals: RunTotals{Selected: 3},
		Scenarios: []ScenarioReport{
			{Name: "a", Passed: true},
			{Name: "b", Passed: false},
			{Name: "c", Passed: true},
		},
	}
	r.Finalize()

	assert.Equal(t, RunTotals{Selected: 3, Ran: 3, Passed: 2, Failed: 1}, r.Totals)
	assert.False(t, r.Passed)

	// All green, and nothing else went wrong.
	r.Scenarios[1].Passed = true
	r.Finalize()
	assert.True(t, r.Passed)

	// A run-level error (teardown, validation) fails the run even with every
	// scenario green — otherwise a broken teardown reads as a clean suite.
	r.AddError("tests/x.md: teardown: connection reset")
	r.Finalize()
	assert.False(t, r.Passed)
}

func TestAddErrorDedupes(t *testing.T) {
	r := RunReport{}
	r.AddError("%s: validation: %s", "a.md", "no steps")
	r.AddError("%s: validation: %s", "a.md", "no steps")
	r.AddError("%s: validation: %s", "b.md", "no steps")
	assert.Len(t, r.Errors, 2)
}

func TestSummarizeFunctionalReason(t *testing.T) {
	assertion := func(domain types.AssertDomain, subject, want, got string) AssertionResult {
		return AssertionResult{
			StepIndex: 3,
			Dialog:    "uac",
			Result: assertpkg.Result{
				Rule:   types.AssertRule{Domain: domain, Subject: subject, Operator: "==", Value: want},
				Passed: false,
				Actual: got,
			},
		}
	}

	tests := []struct {
		name string
		fr   FunctionalResult
		want string
	}{
		{
			name: "passing scenario has no reason",
			fr:   FunctionalResult{Name: "basic-call", Passed: true},
			want: "",
		},
		{
			// An assertion beats the step that carried it: the step says
			// "assertion failed", the assertion says which value was wrong.
			name: "assertion wins over its step",
			fr: FunctionalResult{
				Name:       "refer",
				Steps:      []StepResult{{Index: 3, Dialog: "uac", Label: "200 OK", Error: "assertion failed"}},
				Assertions: []AssertionResult{assertion(types.AssertHeader, "status", "200", "480")},
			},
			want: "assert header.status: expected 200, got 480",
		},
		{
			name: "step is the fallback when nothing asserted",
			fr: FunctionalResult{
				Name:  "tls-reuse",
				Steps: []StepResult{{Index: 2, Dialog: "uac", Label: "INVITE", Error: "dial tcp 10.0.0.1:5061: connection refused"}},
			},
			want: "step 2 (uac INVITE): dial tcp 10.0.0.1:5061: connection refused",
		},
		{
			name: "scenario error is the last resort",
			fr:   FunctionalResult{Name: "odd", Error: errors.New("no dialog established")},
			want: "no dialog established",
		},
		{
			// A wrapped SIP error can carry a whole message; one line of it
			// identifies the fault and the markdown report holds the rest.
			name: "multi-line errors are cut to their first line",
			fr: FunctionalResult{
				Name:  "verbose",
				Steps: []StepResult{{Index: 1, Dialog: "uac", Label: "INVITE", Error: "unexpected response\nSIP/2.0 500\nVia: ..."}},
			},
			want: "step 1 (uac INVITE): unexpected response",
		},
		{
			name: "failed with nothing recorded still says something",
			fr:   FunctionalResult{Name: "silent"},
			want: "failed with no recorded step or assertion error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SummarizeFunctional("tests/x.md", tt.fr)
			assert.Equal(t, tt.want, got.Reason)
			assert.Equal(t, "tests/x.md", got.File)
		})
	}
}

func TestSummarizeFunctionalCollectsDetail(t *testing.T) {
	fr := FunctionalResult{
		Name:     "refer",
		Duration: 12340 * time.Millisecond,
		Steps: []StepResult{
			{Index: 1, Dialog: "uac", Label: "INVITE", Passed: true},
			{Index: 2, Dialog: "uac", Label: "200 OK", Error: "assertion failed"},
			{Index: 3, Dialog: "uac", Label: "ACK", Error: "skipped"},
		},
		Assertions: []AssertionResult{
			{StepIndex: 2, Dialog: "uac", Result: assertpkg.Result{Passed: true}},
			{StepIndex: 2, Dialog: "uac", Result: assertpkg.Result{
				Rule:   types.AssertRule{Domain: types.AssertHeader, Subject: "status", Operator: "==", Value: "200"},
				Actual: "480",
			}},
		},
	}
	s := SummarizeFunctional("tests/refer.md", fr)

	assert.Equal(t, int64(12340), s.DurationMS, "durations are milliseconds, not nanoseconds")
	require.NotNil(t, s.FailedStep)
	assert.Equal(t, 2, s.FailedStep.Index, "the FIRST failing step, not the last")
	require.Len(t, s.FailedAssertions, 1, "passing assertions must not be reported")
	assert.Equal(t, "480", s.FailedAssertions[0].Actual)
}

func TestSummarizeBenchmarkReason(t *testing.T) {
	br := BenchmarkResult{
		Name:        "ramp-udp",
		Passed:      false,
		TotalCalls:  1000,
		Successful:  873,
		Failed:      127,
		PassPercent: 87.3,
		Threshold:   99,
		Latency:     LatencyStats{P95: 250 * time.Millisecond, P99: 900 * time.Millisecond},
		Failures: map[FailCategory]int{
			FailCategoryTransport: 22,
			FailCategorySIP:       105,
		},
		FailureDetails: map[FailCategory][]FailDetail{
			FailCategorySIP: {{Detail: "480 Temporarily Unavailable", Count: 105}},
		},
	}
	s := SummarizeBenchmark("bench/ramp-udp.md", br)

	// Most frequent category first, with the top category's actual message —
	// the difference between "sip: 105" and knowing what the far end said.
	assert.Equal(t,
		"pass rate 87.3% below threshold 99.0% (127/1000 calls failed); sip: 105 — 480 Temporarily Unavailable, transport: 22",
		s.Reason)
	require.NotNil(t, s.Benchmark)
	assert.Equal(t, int64(250), s.Benchmark.LatencyP95)
	assert.Equal(t, 105, s.Benchmark.Failures["sip"])

	br.Passed = true
	assert.Empty(t, SummarizeBenchmark("bench/ramp-udp.md", br).Reason)
}

// Equal counts must not render in map order, or the same run produces a
// different message each time and a diff of two runs is unreadable.
func TestBenchmarkReasonIsDeterministic(t *testing.T) {
	br := BenchmarkResult{
		TotalCalls: 10, Failed: 4, PassPercent: 60, Threshold: 99,
		Failures: map[FailCategory]int{
			FailCategoryTransport: 2, FailCategorySIP: 2,
			FailCategoryAssert: 2, FailCategoryRunner: 2,
		},
	}
	want := SummarizeBenchmark("x.md", br).Reason
	for i := 0; i < 20; i++ {
		assert.Equal(t, want, SummarizeBenchmark("x.md", br).Reason)
	}
	assert.Contains(t, want, "assertion: 2, runner: 2, sip: 2, transport: 2")
}

func TestWriteJSON(t *testing.T) {
	r := RunReport{Totals: RunTotals{Selected: 2}}
	r.AddSetupError(errors.New("auth: status 401"))
	r.Finalize()

	t.Run("empty path writes nothing", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, WriteJSON("", r, &buf))
		assert.Empty(t, buf.String())
	})

	t.Run("stdout is one prefixed line", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, WriteJSON("-", r, &buf))
		out := buf.String()

		// One line, because the consumer cuts it out of interleaved console
		// output with a line-oriented tool.
		assert.Equal(t, 1, strings.Count(out, "\n"))
		require.True(t, strings.HasPrefix(out, StdoutPrefix))

		var got RunReport
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSpace(out), StdoutPrefix)), &got))
		assert.Equal(t, PhaseSetup, got.Phase)
		assert.Equal(t, "auth: status 401", got.SetupError)
	})

	t.Run("path writes an indented file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "run.json")
		var buf bytes.Buffer
		require.NoError(t, WriteJSON(path, r, &buf))
		assert.Empty(t, buf.String(), "a file target must not also write to stdout")

		b, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Contains(t, string(b), "\n  \"phase\": \"setup\"")

		var got RunReport
		require.NoError(t, json.Unmarshal(b, &got))
		assert.Equal(t, r.SetupError, got.SetupError)
	})
}
