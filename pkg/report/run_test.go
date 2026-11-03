package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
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
				Steps:      []StepResult{{Index: 3, Dialog: "uac", Label: "200 OK", Error: errors.New("assertion failed")}},
				Assertions: []AssertionResult{assertion(types.AssertHeader, "status", "200", "480")},
			},
			want: "assert header.status: expected 200, got 480",
		},
		{
			name: "step is the fallback when nothing asserted",
			fr: FunctionalResult{
				Name:  "tls-reuse",
				Steps: []StepResult{{Index: 2, Dialog: "uac", Label: "INVITE", Error: errors.New("dial tcp 10.0.0.1:5061: connection refused")}},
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
				Steps: []StepResult{{Index: 1, Dialog: "uac", Label: "INVITE", Error: errors.New("unexpected response\nSIP/2.0 500\nVia: ...")}},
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
			{Index: 2, Dialog: "uac", Label: "200 OK", Error: errors.New("assertion failed")},
			{Index: 3, Dialog: "uac", Label: "ACK", Error: errors.New("skipped")},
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

// TestSummarizeBenchmarkServer: a server role below the threshold is the
// reason a benchmark whose client calls all passed failed.
func TestSummarizeBenchmarkServer(t *testing.T) {
	br := BenchmarkResult{
		TotalCalls: 3, Successful: 3, PassPercent: 100, Threshold: 100,
		Server: &BenchmarkResult{
			TotalCalls: 3, Failed: 3, Threshold: 100,
			Failures:       map[FailCategory]int{FailCategoryAssert: 3},
			FailureDetails: map[FailCategory][]FailDetail{FailCategoryAssert: {{Detail: "X-Never-Sent not present", Count: 3}}},
		},
	}
	s := SummarizeBenchmark("bench/x.md", br)
	assert.Equal(t, "server role: pass rate 0.0% below threshold 100.0% (3/3 calls failed); assertion: 3 — X-Never-Sent not present", s.Reason)
	require.NotNil(t, s.Benchmark.Server)
	assert.Equal(t, 3, s.Benchmark.Server.Failed)
	assert.Equal(t, 3, s.Benchmark.Server.Failures["assertion"])

	md := RenderBenchmark(br)
	assert.Contains(t, md, "## Server role")
	assert.Contains(t, md, "**Calls answered:** 3 (success: 0, failed: 3)")
	assert.Contains(t, md, "| assertion | 3 | 3 × X-Never-Sent not present |")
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
	for range 20 {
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

// With "-" the report is one log line, which a log driver splits into invalid
// JSON if a scenario can put a whole SDP body in it.
func TestSummarizeFunctionalBoundsFreeFormStrings(t *testing.T) {
	// compareString sets Actual to the whole part, so this is realistic.
	body := "v=0\r\no=- 1 1 IN IP4 10.0.0.1\r\n" + strings.Repeat("a=rtpmap:0 PCMU/8000\r\n", 200)

	fr := FunctionalResult{
		Name:  "multipart",
		Steps: []StepResult{{Index: 1, Dialog: "uac", Label: "200 OK", Error: errors.New("assertion failed\n" + body)}},
		Assertions: []AssertionResult{{StepIndex: 1, Dialog: "uac", Result: assertpkg.Result{
			Rule:   types.AssertRule{Domain: types.AssertBody, Selector: "application/sdp", Subject: "content", Operator: types.AssertContains, Value: body},
			Actual: body,
			Error:  "application/sdp part content does not contain " + body,
		}}},
	}
	s := SummarizeFunctional("tests/multipart.md", fr)

	require.Len(t, s.FailedAssertions, 1)
	for name, got := range map[string]string{
		"reason":             s.Reason,
		"assertion.actual":   s.FailedAssertions[0].Actual,
		"assertion.expected": s.FailedAssertions[0].Expected,
		"assertion.error":    s.FailedAssertions[0].Error,
		"step.error":         s.FailedStep.Error,
	} {
		assert.NotContains(t, got, "\n", "%s must be one line", name)
		assert.LessOrEqual(t, len([]rune(got)), 2*maxDetailLen+64, "%s must be bounded", name)
	}

	b, err := json.Marshal(s)
	require.NoError(t, err)
	assert.Less(t, len(b), 2048, "one scenario must not be able to blow the log line: %d bytes", len(b))
}

// Two SDP bodies share their first line, so cutting there would render
// "expected v=0, got v=0" — bounded, and useless.
func TestSummarizeFunctionalKeepsTheDifferenceVisible(t *testing.T) {
	want := "v=0\r\nm=audio 10000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"
	got := "v=0\r\nm=audio 10000 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\n"

	s := SummarizeFunctional("tests/sdp.md", FunctionalResult{
		Name: "codec",
		Assertions: []AssertionResult{{StepIndex: 1, Result: assertpkg.Result{
			Rule:   types.AssertRule{Domain: types.AssertBody, Subject: "content", Operator: types.AssertEquals, Value: want},
			Actual: got,
		}}},
	})

	require.Len(t, s.FailedAssertions, 1)
	a := s.FailedAssertions[0]
	assert.NotEqual(t, a.Expected, a.Actual, "the two bodies differ; the report must not collapse them to the same string")
	assert.Contains(t, a.Expected, "PCMU/8000")
	assert.Contains(t, a.Actual, "PCMA/8000")
	assert.Contains(t, s.Reason, "PCMA/8000", "the reason must carry the value that was actually wrong")
	assert.NotContains(t, s.Reason, "\n")
}

// Two bodies sharing a prefix longer than the cap bound to the same excerpt,
// and "expected X, got X" reads as a broken harness rather than a mismatch.
func TestSummarizeFunctionalNamesADifferenceItCannotShow(t *testing.T) {
	prefix := "v=0\r\no=- 1 1 IN IP4 10.0.0.1\r\n" + strings.Repeat("a=rtpmap:0 PCMU/8000\r\n", 20)

	s := SummarizeFunctional("tests/sdp.md", FunctionalResult{
		Name: "long-prefix",
		Assertions: []AssertionResult{{StepIndex: 1, Result: assertpkg.Result{
			Rule:   types.AssertRule{Domain: types.AssertBody, Subject: "content", Operator: types.AssertEquals, Value: prefix + "a=sendrecv\r\n"},
			Actual: prefix + "a=inactive\r\n",
		}}}})

	require.Len(t, s.FailedAssertions, 1)
	a := s.FailedAssertions[0]
	require.Greater(t, len([]rune(prefix)), maxDetailLen, "the shared prefix must exceed the cap for this case to exist")
	assert.NotEqual(t, a.Expected, a.Actual, "a mismatch must not be reported as two identical values")
	assert.Contains(t, a.Actual, "differs beyond this excerpt")
	assert.Contains(t, s.Reason, "differs beyond this excerpt")

	// The guard must not fire on an equal pair.
	same := SummarizeFunctional("t.md", FunctionalResult{
		Name: "same",
		Assertions: []AssertionResult{{StepIndex: 1, Result: assertpkg.Result{
			Rule:   types.AssertRule{Domain: types.AssertHeader, Subject: "status", Operator: types.AssertEquals, Value: "200"},
			Actual: "200",
		}}}})
	assert.NotContains(t, same.FailedAssertions[0].Actual, "differs beyond")

	// Difference is inside the excerpt, erased by normalizing.
	ws := SummarizeFunctional("t.md", FunctionalResult{
		Name: "whitespace",
		Assertions: []AssertionResult{{StepIndex: 1, Result: assertpkg.Result{
			Rule:   types.AssertRule{Domain: types.AssertBody, Subject: "content", Operator: types.AssertEquals, Value: "a b"},
			Actual: "a  b",
		}}},
	})
	assert.Contains(t, ws.FailedAssertions[0].Actual, "differs only in whitespace")
	assert.NotContains(t, ws.FailedAssertions[0].Actual, "beyond this excerpt")
}

// A provisioning hook can wrap a whole HTTP response body into setup_error.
func TestAddSetupErrorAndAddErrorAreBounded(t *testing.T) {
	r := RunReport{}
	r.AddSetupError(errors.New("provision failed: 500\n" + strings.Repeat("body ", 400)))
	r.AddError("%s: teardown: %s", "tests/x.md", "reset\n"+strings.Repeat("z", 400))
	r.Finalize()

	assert.NotContains(t, r.SetupError, "\n")
	assert.LessOrEqual(t, len([]rune(r.SetupError)), maxDetailLen+1)
	require.Len(t, r.Errors, 1)
	assert.NotContains(t, r.Errors[0], "\n")
	assert.LessOrEqual(t, len([]rune(r.Errors[0])), maxDetailLen+1)

	b, err := json.Marshal(r)
	require.NoError(t, err)
	assert.Less(t, len(b), 1024, "a report of one huge setup error must stay small: %d bytes", len(b))
}

// SetupError is Finalize's "setup died" sentinel, so it must survive an error
// whose first line is blank.
func TestAddSetupErrorSurvivesBlankFirstLines(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "leading newline", err: errors.New("\n\nauth: token exchange: status 401"), want: "auth: token exchange: status 401"},
		{name: "leading blank line", err: errors.New("   \nprovision: no capacity"), want: "provision: no capacity"},
		{name: "nothing printable", err: errors.New(" \n\t "), want: "setup failed with an empty error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := RunReport{Totals: RunTotals{Selected: 3}}
			r.AddSetupError(tt.err)
			r.Finalize()

			assert.Equal(t, tt.want, r.SetupError)
			assert.Equal(t, PhaseSetup, r.Phase, "an empty setup error must not reclassify the run as complete")
			assert.False(t, r.Passed)
		})
	}
}

// The cap must not be what decides two faults are the same fault.
func TestAddErrorDedupesBeforeBounding(t *testing.T) {
	dir := "tests/" + strings.Repeat("nested/", 30)
	r := RunReport{}
	r.AddError("%s: validation: %s", dir+"a.md", "no steps")
	r.AddError("%s: validation: %s", dir+"b.md", "no steps")
	r.AddError("%s: validation: %s", dir+"b.md", "no steps")
	r.Finalize()

	require.Greater(t, len(dir), maxDetailLen, "the shared prefix must exceed the cap for this case to exist")
	assert.Len(t, r.Errors, 2, "two distinct files are two faults; only the exact repeat collapses")
	for _, e := range r.Errors {
		assert.LessOrEqual(t, len([]rune(e)), maxDetailLen+1)
	}
}

// A caller-supplied reason obeys the same bound as a derived one.
func TestScenarioFailureBoundsReason(t *testing.T) {
	s := ScenarioFailure("t.md", "x", "failed to start UAC: bind\n"+strings.Repeat("y", 500))
	assert.NotContains(t, s.Reason, "\n")
	assert.LessOrEqual(t, len([]rune(s.Reason)), maxDetailLen+1)
}

// TestSummarizeFunctionalCallIDs: the Call-IDs go into the report whether
// the scenario passed or failed.
func TestSummarizeFunctionalCallIDs(t *testing.T) {
	ids := []CallID{{Participant: "UAC", Dialog: "default", CallID: "abc"}}
	for _, passed := range []bool{true, false} {
		s := SummarizeFunctional("x.md", FunctionalResult{Name: "x", Passed: passed, CallIDs: ids})
		if !slices.Equal(s.Dialogs, ids) {
			t.Errorf("passed=%v: Dialogs = %+v, want %+v", passed, s.Dialogs, ids)
		}
	}
}
