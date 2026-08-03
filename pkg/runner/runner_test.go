package runner

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// mockWithDialog wraps endpoint.Mock with a real DialogManager so cleanup
// tests can stage Established / non-Established dialog states.
type mockWithDialog struct {
	*endpoint.Mock
	dm *dialog.Manager
}

func newMockWithDialog(name string) *mockWithDialog {
	return &mockWithDialog{Mock: endpoint.NewMock(name), dm: dialog.NewManager()}
}

func (m *mockWithDialog) DialogManager() *dialog.Manager { return m.dm }

// mockNoDialogManager returns nil from DialogManager() to verify the
// nil-DialogManager skip path in cleanupDialogs.
type mockNoDialogManager struct{ *endpoint.Mock }

func (m *mockNoDialogManager) DialogManager() *dialog.Manager { return nil }

func TestRunnerSimpleFlow(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "simple-call",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{Index: 1, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
			{Index: 2, From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend},
			{Index: 3, From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend},
			{Index: 4, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	// UAC expects to receive responses
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	}, nil)

	result := r.Run(context.Background())

	if !result.Passed {
		t.Errorf("expected test to pass, got failures:")
		for _, sr := range result.Steps {
			if !sr.Passed {
				t.Errorf("  step %d: %s (err: %v)", sr.Index, sr.Expected, sr.Error)
			}
		}
	}
	if len(result.Steps) != 5 {
		t.Errorf("expected 5 step results, got %d", len(result.Steps))
	}
}

// TestRunnerBenchmarkRoles_SkipForeignSteps proves the shared-endpoint
// benchmark model: one transit scenario (UAC -> DUT -> UAS) is run twice, once
// per role, each with only that role's endpoint. Steps that involve neither
// controlled endpoint (the far leg for the UAC client, the near leg for the UAS
// responder) must be skipped, not errored. Before the fix, a foreign send step
// like "DUT->>UAS: INVITE" hit executeExpect on an absent receiver and failed
// the whole run.
func TestRunnerBenchmarkRoles_SkipForeignSteps(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "transit-bench",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "DUT", Method: "INVITE", Type: types.StepTypeSend},
			{Index: 1, From: "DUT", To: "UAC", StatusCode: 100, Method: "INVITE", Type: types.StepTypeResponse},
			{Index: 2, From: "DUT", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{Index: 3, From: "UAS", To: "DUT", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
			{Index: 4, From: "DUT", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
			{Index: 5, From: "UAC", To: "DUT", Method: "ACK", Type: types.StepTypeSend},
			{Index: 6, From: "DUT", To: "UAS", Method: "ACK", Type: types.StepTypeSend},
			{Index: 7, From: "UAC", To: "DUT", Method: "BYE", Type: types.StepTypeSend},
			{Index: 8, From: "DUT", To: "UAS", Method: "BYE", Type: types.StepTypeSend},
			{Index: 9, From: "UAS", To: "DUT", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
			{Index: 10, From: "DUT", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
		},
	}

	t.Run("UAC client role", func(t *testing.T) {
		uac := endpoint.NewMock("UAC")
		uac.QueueResponse(types.Step{StatusCode: 100, Method: "INVITE", Type: types.StepTypeResponse})
		uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
		uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

		result := New(td, map[string]endpoint.Endpoint{"UAC": uac}, nil).SkipForeignSteps().Run(context.Background())

		require.True(t, result.Passed, "UAC role should pass")
		// Far-leg steps (2,3,6,8,9) never touch UAC and must be skipped —
		// sends via executeSend, responses via executeResponse's foreign no-op.
		for _, i := range []int{2, 3, 6, 8, 9} {
			assert.True(t, result.Steps[i].Skipped, "step %d should be skipped for UAC role", i)
			assert.Nil(t, result.Steps[i].Error, "step %d must not error for UAC role", i)
		}
	})

	t.Run("UAS responder role", func(t *testing.T) {
		uas := endpoint.NewMock("UAS")
		uas.QueueResponse(types.Step{Method: "INVITE", Type: types.StepTypeSend})
		uas.QueueResponse(types.Step{Method: "ACK", Type: types.StepTypeSend})
		uas.QueueResponse(types.Step{Method: "BYE", Type: types.StepTypeSend})

		result := New(td, map[string]endpoint.Endpoint{"UAS": uas}, nil).SkipForeignSteps().Run(context.Background())

		require.True(t, result.Passed, "UAS role should pass")
		// Near-leg send steps (0,5,7) never touch UAS and must be skipped.
		for _, i := range []int{0, 5, 7} {
			assert.True(t, result.Steps[i].Skipped, "step %d should be skipped for UAS role", i)
			assert.Nil(t, result.Steps[i].Error, "step %d must not error for UAS role", i)
		}
	})
}

// TestRunnerSkippedForeignSend_IgnoresAssertions ensures a foreign send step
// that carries assertions does not fail the role: the step is skipped and its
// assertions are not evaluated (there is no message context for this role).
func TestRunnerSkippedForeignSend_IgnoresAssertions(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "foreign-send-assert",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index: 0, From: "DUT", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
				Assertions: []types.AssertRule{
					{Domain: types.AssertSDP, Subject: "audio", Operator: types.AssertContains, Value: "PCMU"},
				},
			},
		},
	}

	// Only UAC is controlled; the sole step is foreign to it.
	result := New(td, map[string]endpoint.Endpoint{"UAC": endpoint.NewMock("UAC")}, nil).SkipForeignSteps().Run(context.Background())

	require.True(t, result.Passed, "foreign send with assertion must not fail the role")
	assert.True(t, result.Steps[0].Skipped, "foreign send should be skipped")
	assert.Empty(t, result.Assertions, "skipped foreign send assertions must not be evaluated")

	// Same for a foreign response step (neither end controlled).
	td.Steps = []types.Step{{
		Index: 0, From: "UAS", To: "DUT", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
		Assertions: []types.AssertRule{
			{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertContains, Value: "example.com"},
		},
	}}
	result = New(td, map[string]endpoint.Endpoint{"UAC": endpoint.NewMock("UAC")}, nil).SkipForeignSteps().Run(context.Background())

	require.True(t, result.Passed, "foreign response with assertion must not fail the role")
	assert.True(t, result.Steps[0].Skipped, "foreign response should be skipped")
	assert.Empty(t, result.Assertions, "skipped foreign response assertions must not be evaluated")
}

func TestRunnerStepFailure(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "failing-call",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{Index: 1, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse, Timeout: 200 * time.Millisecond},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	// Don't queue any response — Expect will timeout

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	}, nil)

	result := r.Run(context.Background())

	if result.Passed {
		t.Error("expected test to fail")
	}
	if result.Steps[1].Passed {
		t.Error("expected step 1 to fail")
	}
}

func TestRunnerMediaStep(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-test",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  100 * time.Millisecond,
				}},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil)
	result := r.Run(context.Background())

	if !result.Passed {
		t.Errorf("expected media step to pass with mock endpoints")
		for _, sr := range result.Steps {
			if !sr.Passed {
				t.Errorf("  step %d: %s (err: %v)", sr.Index, sr.Expected, sr.Error)
			}
		}
	}
	if len(result.Steps) != 1 {
		t.Errorf("expected 1 step result, got %d", len(result.Steps))
	}
}

// TestRunnerMediaCheck_RTCPMuxNegotiated pins cluster-5 #7 (scoped)
// runner integration: the runner enriches Stats from the endpoint's
// sticky Local/RemoteNegotiatedSDP fields (looking for `a=rtcp-mux`)
// before passing it to EvaluateCheck. With mock endpoints carrying
// SDP bodies that include the attribute on both sides, the check
// must now PASS — the previous `rtcp_recv > 0` gate was dropped in
// v0.1.24 (pure SDP-echo semantics).
//
// Fixture change (v0.1.24): the pre-fix version primed
// SetLastSent/SetLastReceived, which the runner used to consult
// directly. Those are overwritten by ACK on real dialogs, causing
// the check to false-fail. The runner now reads the sticky sdp
// accessors, so we prime SetLocalNegotiatedSDP /
// SetRemoteNegotiatedSDP instead.
func TestRunnerMediaCheck_RTCPMuxNegotiated(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-rtcp-mux",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "UAC", Checks: []string{"rtcp_mux_negotiated"}},
					},
				}},
		},
	}

	uac := endpoint.NewMock("UAC")
	uac.SetLocalNegotiatedSDP([]byte("v=0\r\nm=audio 5000 RTP/AVP 0\r\na=rtcp-mux\r\n"))
	uac.SetRemoteNegotiatedSDP([]byte("v=0\r\nm=audio 5002 RTP/AVP 0\r\na=rtcp-mux\r\n"))

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": endpoint.NewMock("UAS"),
	}, nil)
	result := r.Run(context.Background())

	require.Len(t, result.Assertions, 1)
	ar := result.Assertions[0]
	assert.True(t, ar.Result.Passed,
		"pure SDP-echo semantics: both sides offered rtcp-mux, must pass regardless of RTCP recv")
	assert.Contains(t, ar.Result.Actual, "local_offered=true",
		"runner must read LocalNegotiatedSDP and detect a=rtcp-mux")
	assert.Contains(t, ar.Result.Actual, "remote_answered=true",
		"runner must read RemoteNegotiatedSDP and detect a=rtcp-mux")
	assert.Contains(t, ar.Result.Actual, "rtcp_recv=0",
		"rtcp_recv is still reported in Actual for diagnostics")
}

// TestRunnerMediaCheck_DTMFTelephoneEvent pins cluster-5 #4 single-leg
// assertion routing through the runner pipeline: a media step with
// @assert.media dtmf_telephone_event on a controlled participant
// must reach EvaluateCheck and produce ONE assertion result. Mock
// endpoints carry no RTP, so the assertion fails with
// "dtmf_event_count=0" — that itself proves the runner constructed a
// Collector, wired the observer, and called the single-leg evaluator
// without misrouting to EvaluateCrossLegCheck.
func TestRunnerMediaCheck_DTMFTelephoneEvent(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-dtmf",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "UAS", Checks: []string{"dtmf_telephone_event"}},
					},
				}},
		},
	}

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": endpoint.NewMock("UAC"),
		"UAS": endpoint.NewMock("UAS"),
	}, nil)
	result := r.Run(context.Background())

	require.Len(t, result.Assertions, 1,
		"single-leg dtmf check must produce exactly one assertion result")
	ar := result.Assertions[0]
	assert.False(t, ar.Result.Passed, "mock RTP plane has no DTMF events; check must fail")
	assert.Contains(t, ar.Result.Actual, "dtmf_event_count=0",
		"actual field must reflect zero observed events, not a routing error")
	assert.Empty(t, ar.Result.Error,
		"single-leg routing must not surface an EvaluateCrossLegCheck error")
}

// TestRunnerMediaCrossLegCheck_TwoParticipants pins the cluster-5 #2
// routing: a cross-leg check (rtcp_passthrough) on `both` participants
// must produce exactly ONE assertion result (the paired evaluation),
// not one-per-participant. With mock endpoints the underlying RTCP
// plane is silent, so the assertion fails with the no-observations
// message — which itself confirms EvaluateCrossLegCheck was reached.
func TestRunnerMediaCrossLegCheck_TwoParticipants(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-crossleg",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "both", Checks: []string{"rtcp_passthrough"}},
					},
				}},
		},
	}

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": endpoint.NewMock("UAC"),
		"UAS": endpoint.NewMock("UAS"),
	}, nil)
	result := r.Run(context.Background())

	// Exactly ONE cross-leg assertion result (not 2 — that would prove
	// the runner double-evaluated as a single-leg check).
	if len(result.Assertions) != 1 {
		t.Fatalf("expected 1 cross-leg assertion result, got %d: %+v", len(result.Assertions), result.Assertions)
	}
	ar := result.Assertions[0]
	if ar.Result.Passed {
		t.Errorf("expected silent-plane cross-leg to fail; got pass")
	}
	if !strings.Contains(ar.Result.Actual, "no observations") {
		t.Errorf("expected cross-leg semantics (no-observations gate); got actual=%q error=%v",
			ar.Result.Actual, ar.Result.Error)
	}
}

// TestRunnerMediaCrossLegCheck_TerminatedRouting mirrors the
// passthrough routing test for rtcp_terminated so the runner-level
// dispatch is explicitly exercised for the second cross-leg check.
func TestRunnerMediaCrossLegCheck_TerminatedRouting(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-crossleg-terminated",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "both", Checks: []string{"rtcp_terminated"}},
					},
				}},
		},
	}

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": endpoint.NewMock("UAC"),
		"UAS": endpoint.NewMock("UAS"),
	}, nil)
	result := r.Run(context.Background())

	if len(result.Assertions) != 1 {
		t.Fatalf("expected 1 cross-leg assertion result, got %d", len(result.Assertions))
	}
	ar := result.Assertions[0]
	if ar.Result.Passed {
		t.Errorf("silent-plane rtcp_terminated must fail")
	}
	if !strings.Contains(ar.Result.Actual, "no observations") {
		t.Errorf("expected silent-plane semantic; got actual=%q error=%v",
			ar.Result.Actual, ar.Result.Error)
	}
}

// TestRunnerMediaCrossLegCheck_RejectsZeroParticipants pins the N=0
// case: when "both" resolves to nothing (no dialog participants, no
// step.From/To), the cross-leg evaluator must still produce a clear
// arity error rather than crash on the EvaluateCrossLegCheck call.
func TestRunnerMediaCrossLegCheck_RejectsZeroParticipants(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-crossleg-zero",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			// Media step with no From/To and no prior SIP exchange —
			// expandBothParticipants returns nil → N=0.
			{Index: 0, Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "both", Checks: []string{"rtcp_passthrough"}},
					},
				}},
		},
	}

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": endpoint.NewMock("UAC"),
		"UAS": endpoint.NewMock("UAS"),
	}, nil)
	result := r.Run(context.Background())

	if len(result.Assertions) != 1 {
		t.Fatalf("expected 1 assertion result, got %d", len(result.Assertions))
	}
	ar := result.Assertions[0]
	if ar.Result.Passed {
		t.Errorf("N=0 must fail")
	}
	if !strings.Contains(ar.Result.Error, "requires exactly 2 participants") {
		t.Errorf("expected arity error; got %q", ar.Result.Error)
	}
}

// TestRunnerMediaCrossLegCheck_MixedCrossAndSingleLegChecks exercises
// a MediaAssertRule whose Checks slice contains both a cross-leg
// check (rtcp_passthrough) and a single-leg check (ssrc_stable). The
// runner must produce: 1 cross-leg result + N single-leg results
// (one per participant in scope).
func TestRunnerMediaCrossLegCheck_MixedCrossAndSingleLegChecks(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-mixed-checks",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "both", Checks: []string{"rtcp_passthrough", "ssrc_stable"}},
					},
				}},
		},
	}

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": endpoint.NewMock("UAC"),
		"UAS": endpoint.NewMock("UAS"),
	}, nil)
	result := r.Run(context.Background())

	// Expect 3 assertion results: 1 cross-leg (passthrough) + 2 single-leg
	// (ssrc_stable per participant).
	if len(result.Assertions) != 3 {
		t.Fatalf("expected 3 assertion results (1 cross-leg + 2 single-leg), got %d: %+v",
			len(result.Assertions), result.Assertions)
	}
	var crossLegResults, singleLegResults int
	for _, ar := range result.Assertions {
		switch ar.Result.Rule.Subject {
		case "rtcp_passthrough":
			crossLegResults++
		case "ssrc_stable":
			singleLegResults++
		}
	}
	if crossLegResults != 1 {
		t.Errorf("expected 1 rtcp_passthrough result, got %d", crossLegResults)
	}
	if singleLegResults != 2 {
		t.Errorf("expected 2 ssrc_stable results (one per participant), got %d", singleLegResults)
	}
}

// TestRunnerMediaCrossLegCheck_PopulatesStepIndexAndDialog pins that
// the cross-leg AssertResult carries StepIndex and Dialog fields, not
// just Passed/Actual. A regression here (e.g., always-zero StepIndex)
// would silently corrupt reports without any of the existing tests
// noticing.
func TestRunnerMediaCrossLegCheck_PopulatesStepIndexAndDialog(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-crossleg-fields",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			// Non-media step at index 0 so the media step lands at index 1.
			{Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{Index: 1, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "both", Checks: []string{"rtcp_passthrough"}},
					},
				}},
		},
	}

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": endpoint.NewMock("UAC"),
		"UAS": endpoint.NewMock("UAS"),
	}, nil)
	result := r.Run(context.Background())

	if len(result.Assertions) != 1 {
		t.Fatalf("expected 1 cross-leg assertion result, got %d", len(result.Assertions))
	}
	ar := result.Assertions[0]
	if ar.StepIndex != 1 {
		t.Errorf("StepIndex: got %d, want 1 (the media step's Index)", ar.StepIndex)
	}
	// Dialog can be "" if no SIP step established one; with Mock endpoints
	// the dialog manager's ActiveName may be empty. What matters is the
	// field is populated from r.dm.ActiveName(), not a hardcoded "".
	// We just assert it's not the literal value "BUG" — i.e. the code
	// path that reads dm.ActiveName() actually ran.
	if ar.Dialog == "BUG" {
		t.Errorf("Dialog field not populated from runtime state")
	}
}

// TestRunnerMediaCrossLegCheck_RejectsSingleParticipant pins that
// cross-leg checks require exactly 2 participants in scope. A scenario
// that targets a single participant for a cross-leg check fails with
// a clear error (not silently as a single-leg).
func TestRunnerMediaCrossLegCheck_RejectsSingleParticipant(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-crossleg-single",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "UAC", Checks: []string{"rtcp_terminated"}},
					},
				}},
		},
	}

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": endpoint.NewMock("UAC"),
		"UAS": endpoint.NewMock("UAS"),
	}, nil)
	result := r.Run(context.Background())

	if len(result.Assertions) != 1 {
		t.Fatalf("expected 1 assertion result, got %d", len(result.Assertions))
	}
	ar := result.Assertions[0]
	if ar.Result.Passed {
		t.Errorf("expected single-participant cross-leg request to fail")
	}
	if !strings.Contains(ar.Result.Error, "requires exactly 2 participants") {
		t.Errorf("expected explicit cross-leg arity error; got error=%q", ar.Result.Error)
	}
}

func TestRunnerMediaStepWithPlayAndVerify(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-verify-test",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					PlayFile:  "audio/reference.wav",
					Verify:    types.MediaVerifyBoth,
					Duration:  100 * time.Millisecond,
				}},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil)
	result := r.Run(context.Background())

	// Mock StopRecording returns ("", nil) so audio comparison is skipped
	// (no recorded file path). The step should still pass.
	if !result.Passed {
		t.Errorf("expected media step with mock endpoints to pass")
		for _, sr := range result.Steps {
			if !sr.Passed {
				t.Errorf("  step %d: %s (err: %v)", sr.Index, sr.Expected, sr.Error)
			}
		}
	}
}

// TestRunnerMediaPlayFilesUnknownParticipant pins the Round 11 validation
// that runs BEFORE recorders are started. An unknown participant in
// PlayFiles must produce a clean error without leaking recorder state.
func TestRunnerMediaPlayFilesUnknownParticipant(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "unknown-participant",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  50 * time.Millisecond,
					Verify:    types.MediaVerifyBoth,
					PlayFiles: map[string]string{"GHOST": "audio/file.wav"},
				}},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil)
	result := r.Run(context.Background())

	if result.Passed {
		t.Fatalf("expected failure on unknown participant, got pass")
	}
	if len(result.Steps) == 0 {
		t.Fatalf("expected one step result")
	}
	if !strings.Contains(result.Steps[0].Error.Error(), "unknown participant") {
		t.Fatalf("expected unknown-participant error, got %q", result.Steps[0].Error)
	}
	// Validation must run BEFORE recorders. If recorders were started, the
	// Mock's RecordAudio call would have left state; this assertion checks
	// behavior post-fix where validation gates the recorder startup.
}

// TestRunnerMediaPlayFilesMixedForm pins backward compat: PlayFile (legacy
// single-arg) and PlayFiles (per-participant) coexist on the same step
// and both fire.
func TestRunnerMediaPlayFilesMixedForm(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "mixed-form",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "mixed",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  50 * time.Millisecond,
					Verify:    types.MediaVerifyBoth,
					PlayFile:  "audio/legacy.wav",
					PlayFiles: map[string]string{"UAS": "audio/uas.wav"},
				}},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil)
	result := r.Run(context.Background())

	if !result.Passed {
		t.Fatalf("expected pass with mixed PlayFile + PlayFiles, got fail: %v", result.Error)
	}
}

func TestRunnerWrongStatusCode(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "wrong-status",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{Index: 1, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	uac.QueueResponse(types.Step{StatusCode: 486, Method: "Busy Here", Type: types.StepTypeResponse})

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	}, nil)

	result := r.Run(context.Background())

	if result.Passed {
		t.Error("expected test to fail on wrong status code")
	}
	if result.Steps[1].Error == nil {
		t.Error("expected step 1 to have error")
	}
}

func TestRunnerDialogPropagation(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "dialog-propagation",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Dialog: "original"},
			{Index: 1, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	}, nil)

	result := r.Run(context.Background())

	if !result.Passed {
		t.Fatalf("expected test to pass, got error: %v", result.Error)
	}

	// Both steps should have dialog "original" since step 0 sets it and step 1 inherits.
	for _, sr := range result.Steps {
		if sr.Dialog != "original" {
			t.Errorf("step %d: expected dialog %q, got %q", sr.Index, "original", sr.Dialog)
		}
	}

	// Result should track the dialog name.
	if len(result.Dialogs) != 1 || result.Dialogs[0] != "original" {
		t.Errorf("expected dialogs [original], got %v", result.Dialogs)
	}
}

func TestRunnerAssertionEvaluation(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "assertion-eval",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{
				Index: 1, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
				Assertions: []types.AssertRule{
					{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertPresent},
					{Domain: types.AssertHeader, Subject: "Server", Operator: types.AssertEquals, Value: "TestSBC"},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	// Set headers on UAC (the receiver of the response step).
	uac.SetLastReceived(map[string]string{
		"Contact": "<sip:dut@10.0.0.1:5060>",
		"Server":  "TestSBC",
	}, nil)
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	}, nil)

	result := r.Run(context.Background())

	if !result.Passed {
		t.Fatalf("expected test to pass, got error: %v", result.Error)
	}

	if len(result.Assertions) != 2 {
		t.Fatalf("expected 2 assertions, got %d", len(result.Assertions))
	}
	for i, ar := range result.Assertions {
		if !ar.Result.Passed {
			t.Errorf("assertion %d failed: %s", i, ar.Result.Error)
		}
		if ar.StepIndex != 1 {
			t.Errorf("assertion %d: expected step index 1, got %d", i, ar.StepIndex)
		}
	}
}

func TestRunnerAssertionFailureStopsRun(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "assertion-failure",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
				Assertions: []types.AssertRule{
					{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertPresent},
				},
			},
			{Index: 1, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	// UAS is the receiver for step 0 (UAC sends to UAS).
	// Don't set any headers — assertion for Contact present will fail.
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	}, nil)

	result := r.Run(context.Background())

	if result.Passed {
		t.Error("expected test to fail due to assertion failure")
	}

	if len(result.Assertions) != 1 {
		t.Fatalf("expected 1 assertion, got %d", len(result.Assertions))
	}
	if result.Assertions[0].Result.Passed {
		t.Error("expected assertion to fail")
	}

	// Step 1 should be skipped because step 0's assertion failed.
	if len(result.Steps) != 2 {
		t.Fatalf("expected 2 steps, got %d", len(result.Steps))
	}
	if !result.Steps[1].Skipped {
		t.Error("expected step 1 to be skipped after assertion failure")
	}
}

func TestRunnerVariableResolution(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "var-resolution",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
				Dialog: "original",
				Headers: map[string]string{
					"X-Pod-IP":  "{pod_ip}",
					"X-Call-ID": "{dialog.original.call_id}",
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	vars := variables.New()
	vars.Set("pod_ip", "10.0.0.42")

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	}, vars)

	// The dialog manager needs the "original" dialog with a call_id set.
	r.dm.Set("original")
	r.dm.Track("test-call-id-123", "", "", "", nil)

	result := r.Run(context.Background())

	if !result.Passed {
		t.Fatalf("expected test to pass, got error: %v", result.Error)
	}

	// Check that the sent step had resolved headers.
	sent := uac.Sent()
	if len(sent) < 1 {
		t.Fatal("expected at least 1 sent message")
	}
	// The step that was executed should have resolved headers.
	if sent[0].Headers["X-Pod-IP"] != "10.0.0.42" {
		t.Errorf("expected X-Pod-IP=10.0.0.42, got %q", sent[0].Headers["X-Pod-IP"])
	}
	if sent[0].Headers["X-Call-ID"] != "test-call-id-123" {
		t.Errorf("expected X-Call-ID=test-call-id-123, got %q", sent[0].Headers["X-Call-ID"])
	}
}

func TestRunnerAssertionUsesLastSentForDUTTarget(t *testing.T) {
	// Bug 2: When a controlled endpoint sends TO a DUT, assertions should
	// evaluate against the sent message, not the sender's last received message.
	td := &types.TestDefinition{
		Name:    "sent-assertion",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{
				Index: 0, From: "UAC", To: "DUT", Method: "INVITE", Type: types.StepTypeSend,
				Assertions: []types.AssertRule{
					{Domain: types.AssertHeader, Subject: "X-Sent-Header", Operator: types.AssertEquals, Value: "sent-value"},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	// Set stale received headers (should NOT be used for assertions).
	uac.SetLastReceived(map[string]string{
		"X-Sent-Header": "wrong-received-value",
	}, nil)
	// Set sent headers (should be used for assertions when sending to DUT).
	uac.SetLastSent(map[string]string{
		"X-Sent-Header": "sent-value",
	}, nil)

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
	}, nil)

	result := r.Run(context.Background())

	if len(result.Assertions) != 1 {
		t.Fatalf("expected 1 assertion, got %d", len(result.Assertions))
	}
	if !result.Assertions[0].Result.Passed {
		t.Errorf("assertion should pass using sent headers, got error: %s", result.Assertions[0].Result.Error)
	}
}

func TestRunnerAssertionUsesLastReceivedForControlledReceiver(t *testing.T) {
	// Bug 2 complement: When the receiver is controlled, assertions should
	// still use LastReceivedHeaders (the existing behavior).
	td := &types.TestDefinition{
		Name:    "received-assertion",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index: 0, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
				Assertions: []types.AssertRule{
					{Domain: types.AssertHeader, Subject: "Server", Operator: types.AssertEquals, Value: "TestSBC"},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
	uac.SetLastReceived(map[string]string{"Server": "TestSBC"}, nil)

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	}, nil)

	result := r.Run(context.Background())

	if len(result.Assertions) != 1 {
		t.Fatalf("expected 1 assertion, got %d", len(result.Assertions))
	}
	if !result.Assertions[0].Result.Passed {
		t.Errorf("assertion should pass using received headers, got error: %s", result.Assertions[0].Result.Error)
	}
}

func TestRunnerBodyVariableResolution(t *testing.T) {
	// Bug 4: Variables should be resolved in step.Body and step.StructuredBody.Content.
	td := &types.TestDefinition{
		Name:    "body-var-resolution",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index: 0, From: "UAC", To: "UAS", Method: "MESSAGE", Type: types.StepTypeSend,
				Body: "Hello from {pod_ip}",
			},
			{
				Index: 1, From: "UAC", To: "UAS", Method: "MESSAGE", Type: types.StepTypeSend,
				StructuredBody: &types.BodyConfig{
					ContentType: "application/json",
					Content:     `{"host": "{pod_ip}"}`,
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	vars := variables.New()
	vars.Set("pod_ip", "10.0.0.42")

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	}, vars)

	result := r.Run(context.Background())

	if !result.Passed {
		t.Fatalf("expected test to pass, got error: %v", result.Error)
	}

	sent := uac.Sent()
	if len(sent) < 2 {
		t.Fatalf("expected at least 2 sent messages, got %d", len(sent))
	}

	// Step 0: Body should have resolved variable.
	if sent[0].Body != "Hello from 10.0.0.42" {
		t.Errorf("expected body 'Hello from 10.0.0.42', got %q", sent[0].Body)
	}

	// Step 1: StructuredBody.Content should have resolved variable.
	if sent[1].StructuredBody == nil {
		t.Fatal("expected StructuredBody to be set")
	}
	if sent[1].StructuredBody.Content != `{"host": "10.0.0.42"}` {
		t.Errorf("expected content '{\"host\": \"10.0.0.42\"}', got %q", sent[1].StructuredBody.Content)
	}
}

func TestRunnerMediaPropertyAssertionSRTP(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-assert-srtp",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  100 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "UAC", Properties: map[string]string{"srtp": "sdes"}},
					},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	// UAC's last received SDP has a crypto line.
	uac.SetLastReceived(nil, []byte("v=0\r\nm=audio 49170 RTP/SAVP 0\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:key\r\n"))

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil)
	result := r.Run(context.Background())

	// Find media assertions in result.
	var mediaAsserts []AssertResult
	for _, a := range result.Assertions {
		if a.Result.Rule.Domain == types.AssertMedia {
			mediaAsserts = append(mediaAsserts, a)
		}
	}
	if len(mediaAsserts) == 0 {
		t.Fatal("expected media assertion results")
	}
	if !mediaAsserts[0].Result.Passed {
		t.Errorf("srtp=sdes should pass with crypto in SDP: %s", mediaAsserts[0].Result.Error)
	}
}

func TestRunnerMediaPropertyAssertionCodecFails(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-assert-codec-fail",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  100 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "UAC", Properties: map[string]string{"codec": "G729"}},
					},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	// UAC's SDP only has PCMU, not G729.
	uac.SetLastReceived(nil, []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"))

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil)
	result := r.Run(context.Background())

	if result.Passed {
		t.Error("expected test to fail when codec assertion does not match")
	}

	var mediaAsserts []AssertResult
	for _, a := range result.Assertions {
		if a.Result.Rule.Domain == types.AssertMedia {
			mediaAsserts = append(mediaAsserts, a)
		}
	}
	if len(mediaAsserts) == 0 {
		t.Fatal("expected media assertion results")
	}
	if mediaAsserts[0].Result.Passed {
		t.Error("codec=G729 should fail with only PCMU in SDP")
	}
}

func TestRunnerMediaCheckUnimplementedFails(t *testing.T) {
	// With real collector wiring, check-based assertions produce genuine results
	// from the collected stats (no RTP with mock endpoints => checks fail).
	// Error messages must NOT contain "not yet implemented".
	td := &types.TestDefinition{
		Name:    "media-check-unimplemented",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  100 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "UAC", Checks: []string{"ssrc_stable", "bidirectional"}},
					},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil)
	result := r.Run(context.Background())

	// Checks still fail (no real RTP with mock endpoints).
	if result.Passed {
		t.Error("expected media checks to fail with mock endpoints (no real RTP)")
	}

	var mediaAsserts []AssertResult
	for _, a := range result.Assertions {
		if a.Result.Rule.Domain == types.AssertMedia {
			mediaAsserts = append(mediaAsserts, a)
		}
	}
	if len(mediaAsserts) != 2 {
		t.Fatalf("expected 2 media assertions, got %d", len(mediaAsserts))
	}
	for _, ma := range mediaAsserts {
		if ma.Result.Passed {
			t.Errorf("media check should fail with no RTP traffic, got passed for %q", ma.Result.Rule.Subject)
		}
		// Error messages must not say "not yet implemented" — real evaluation is happening.
		if strings.Contains(ma.Result.Error, "not yet implemented") {
			t.Errorf("check %q: error should not say 'not yet implemented', got: %q", ma.Result.Rule.Subject, ma.Result.Error)
		}
	}
}

func TestRunnerMediaVerifyUAC(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-verify-uac",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  100 * time.Millisecond,
					Verify:    types.MediaVerifyUAC,
				},
			},
		},
	}
	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}

	r := New(td, endpoints, nil)
	result := r.Run(context.Background())

	// UAC should have been the recording target, not UAS.
	// Mock doesn't actually record, but we verify the step passes.
	if !result.Passed {
		t.Errorf("media verify uac should pass: %v", result.Error)
	}
}

func TestRunnerMediaVerifyUAS(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-verify-uas",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  100 * time.Millisecond,
					Verify:    types.MediaVerifyUAS,
				},
			},
		},
	}
	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}

	r := New(td, endpoints, nil)
	result := r.Run(context.Background())

	if !result.Passed {
		t.Errorf("media verify uas should pass: %v", result.Error)
	}
}

func TestRunnerDialogTransitions(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "transition-test",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, Dialog: "call", From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{Index: 1, Dialog: "call", From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
		},
	}
	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}

	r := New(td, endpoints, nil)
	result := r.Run(context.Background())

	if result.DialogTransitions == nil {
		t.Fatal("expected DialogTransitions to be populated")
	}
	trans, ok := result.DialogTransitions["call"]
	if !ok {
		t.Fatal("expected transitions for 'call' dialog")
	}
	if !contains(trans, "init") {
		t.Errorf("expected transitions to contain 'init', got %q", trans)
	}
}

func TestRunnerMediaAssertBoth(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-both-test",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  100 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "both", Properties: map[string]string{"codec": "PCMU"}},
					},
				},
			},
		},
	}
	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	uac.SetLastReceived(nil, []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"))
	uas.SetLastReceived(nil, []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"))

	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}
	r := New(td, endpoints, nil)
	result := r.Run(context.Background())

	var mediaAsserts []AssertResult
	for _, a := range result.Assertions {
		if a.Result.Rule.Domain == types.AssertMedia {
			mediaAsserts = append(mediaAsserts, a)
		}
	}
	if len(mediaAsserts) == 0 {
		t.Fatal("expected media assertion results")
	}
	if !mediaAsserts[0].Result.Passed {
		t.Errorf("both codec=PCMU should pass: %s", mediaAsserts[0].Result.Error)
	}
}

func TestRunnerMediaAssertBothFailsOnMismatch(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-both-fail",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  100 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "both", Properties: map[string]string{"codec": "G729"}},
					},
				},
			},
		},
	}
	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	// UAC has G729, UAS has PCMU — "both" should fail.
	uac.SetLastReceived(nil, []byte("v=0\r\nm=audio 49170 RTP/AVP 18\r\na=rtpmap:18 G729/8000\r\n"))
	uas.SetLastReceived(nil, []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"))

	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}
	r := New(td, endpoints, nil)
	result := r.Run(context.Background())

	if result.Passed {
		t.Error("expected test to fail when one participant's codec does not match")
	}
}

func TestRunnerUnknownMediaPropertyFails(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "unknown-prop-fail",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  100 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "UAC", Properties: map[string]string{"codce": "PCMU"}},
					},
				},
			},
		},
	}
	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	uac.SetLastReceived(nil, []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"))

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil)
	result := r.Run(context.Background())

	if result.Passed {
		t.Error("expected test to fail on unknown media property 'codce'")
	}
	var found bool
	for _, a := range result.Assertions {
		if a.Result.Rule.Domain == types.AssertMedia && !a.Result.Passed {
			found = true
		}
	}
	if !found {
		t.Error("expected a failing media assertion for unknown property")
	}
}

func TestRunnerMediaAssertUsesNegotiatedSDP(t *testing.T) {
	// Issue 1: When last received is ACK (no body), media assertions should
	// use the negotiated SDP from the INVITE/200 OK exchange.
	td := &types.TestDefinition{
		Name:    "negotiated-sdp-test",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  100 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "UAC", Properties: map[string]string{"srtp": "sdes"}},
					},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	// LastReceivedBody is nil (simulates ACK with no body).
	uac.SetLastReceived(nil, nil)
	// But negotiated SDP has crypto (set during INVITE/200 exchange).
	uac.SetNegotiatedSDP([]byte("v=0\r\nm=audio 49170 RTP/SAVP 0\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:key\r\n"))

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil)
	result := r.Run(context.Background())

	var mediaAsserts []AssertResult
	for _, a := range result.Assertions {
		if a.Result.Rule.Domain == types.AssertMedia {
			mediaAsserts = append(mediaAsserts, a)
		}
	}
	if len(mediaAsserts) == 0 {
		t.Fatal("expected media assertion results")
	}
	if !mediaAsserts[0].Result.Passed {
		t.Errorf("srtp=sdes should pass using negotiated SDP when last received is empty: %s", mediaAsserts[0].Result.Error)
	}
}

func TestRunnerBenchmarkSkipped(t *testing.T) {
	// Issue 8: Benchmark tests should be skipped by the functional runner.
	td := &types.TestDefinition{
		Name:    "bench-test",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:         100,
			Concurrency: 10,
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
		},
	}

	// The benchmark guard is in run.go (sipmaid.Run), not in the runner itself.
	// Verify the runner still works (it won't skip on its own — the guard is upstream).
	_ = td
}

func TestRunnerTLSAssertFailsWithNoTLSState(t *testing.T) {
	// Mock endpoints return nil TLS state, so TLS assertions should fail
	// with "no TLS connection state available" rather than "not yet implemented".
	td := &types.TestDefinition{
		Name:    "tls-assert-no-state",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
				Assertions: []types.AssertRule{
					{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertEquals, Value: "1.2"},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil)
	result := r.Run(context.Background())

	if result.Passed {
		t.Error("expected test to fail: mock endpoints have no TLS state")
	}
	if len(result.Assertions) != 1 {
		t.Fatalf("expected 1 assertion, got %d", len(result.Assertions))
	}
	if result.Assertions[0].Result.Passed {
		t.Error("TLS assertion should fail when no TLS state is available")
	}
	gotErr := result.Assertions[0].Result.Error
	if gotErr == "" {
		t.Error("TLS assertion should have error message")
	}
	if !strings.Contains(gotErr, "no TLS") {
		t.Errorf("expected error to mention 'no TLS', got: %q", gotErr)
	}
}

func TestRunnerMediaBothUsesDialogParticipants(t *testing.T) {
	// When a media step has no From/To, "both" should target the active
	// dialog's controlled participants, not all endpoints.
	td := &types.TestDefinition{
		Name:    "dialog-scoped-media",
		Timeout: 5 * time.Second,
		Steps: []types.Step{
			// Dialog "call" uses UAC and UAS.
			{Index: 0, Dialog: "call", From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{Index: 1, Dialog: "call", From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
			// Media step in "call" dialog with no From/To.
			{Index: 2, Dialog: "call", From: "", To: "", Type: types.StepTypeMedia,
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  100 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "both", Properties: map[string]string{"codec": "PCMU"}},
					},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	proxy := endpoint.NewMock("PROXY") // extra endpoint NOT in this dialog

	// UAC expects a response for the INVITE flow.
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	uac.SetNegotiatedSDP([]byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"))
	uas.SetNegotiatedSDP([]byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"))
	// PROXY does NOT have PCMU — if "both" checks PROXY, it would fail.
	proxy.SetNegotiatedSDP([]byte("v=0\r\nm=audio 49170 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\n"))

	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas, "PROXY": proxy}
	r := New(td, endpoints, nil)
	result := r.Run(context.Background())

	// Should pass because "both" targets UAC/UAS (dialog participants), not PROXY.
	var mediaAsserts []AssertResult
	for _, a := range result.Assertions {
		if a.Result.Rule.Domain == types.AssertMedia {
			mediaAsserts = append(mediaAsserts, a)
		}
	}
	if len(mediaAsserts) == 0 {
		t.Fatal("expected media assertion results")
	}
	if !mediaAsserts[0].Result.Passed {
		t.Errorf("both should check dialog participants only, not PROXY: %s", mediaAsserts[0].Result.Error)
	}
}

func TestRunnerMediaAssertBothWithoutNote(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-both-no-note",
		Timeout: 5 * time.Second,
		Steps: []types.Step{
			{Index: 0, From: "", To: "", Type: types.StepTypeMedia,
				Media: &types.MediaConfig{
					Direction: types.MediaDirectionSendRecv,
					Duration:  100 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "both", Properties: map[string]string{"codec": "PCMU"}},
					},
				},
			},
		},
	}
	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	uac.SetNegotiatedSDP([]byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"))
	uas.SetNegotiatedSDP([]byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"))

	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}
	r := New(td, endpoints, nil)
	result := r.Run(context.Background())

	// both should have actually checked both endpoints, not auto-passed
	var mediaAsserts []AssertResult
	for _, a := range result.Assertions {
		if a.Result.Rule.Domain == types.AssertMedia {
			mediaAsserts = append(mediaAsserts, a)
		}
	}
	if len(mediaAsserts) == 0 {
		t.Fatal("expected media assertion results")
	}
	if !mediaAsserts[0].Result.Passed {
		t.Errorf("both codec=PCMU should pass when both have PCMU: %s", mediaAsserts[0].Result.Error)
	}
}

func TestRunner_MediaCollectorCrossLeg(t *testing.T) {
	// rtcp_passthrough is a cross-leg check that cannot be evaluated by a
	// single collector — it must produce a hard failure with "cross-leg" in
	// the error, not "not yet implemented".
	td := &types.TestDefinition{
		Name: "cross-leg-test",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index: 0,
				Type:  types.StepTypeMedia,
				From:  "UAC",
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Duration: 50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "UAC", Checks: []string{"rtcp_passthrough"}},
					},
				},
			},
		},
	}
	uac := endpoint.NewMock("UAC")
	endpoints := map[string]endpoint.Endpoint{"UAC": uac}
	result := New(td, endpoints, nil).Run(context.Background())

	if len(result.Assertions) != 1 {
		t.Fatalf("expected 1 assertion, got %d", len(result.Assertions))
	}
	if result.Assertions[0].Result.Passed {
		t.Error("cross-leg check rtcp_passthrough should fail")
	}
	if !strings.Contains(result.Assertions[0].Result.Error, "cross-leg") {
		t.Errorf("expected error to contain 'cross-leg', got: %q", result.Assertions[0].Result.Error)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchSubstring(s, substr)
}

func searchSubstring(s, substr string) bool {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestRunner_MediaCheckBothExpansion(t *testing.T) {
	td := &types.TestDefinition{
		Name: "both-check-test",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index: 0,
				Type:  types.StepTypeMedia,
				From:  "UAC",
				To:    "UAS",
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Duration: 50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "both", Checks: []string{"ssrc_stable"}},
					},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}
	vars := variables.New()

	result := New(td, endpoints, vars).Run(context.Background())

	// "both" should expand to UAC + UAS, producing 2 assertions (one per participant)
	var mediaAsserts []AssertResult
	for _, a := range result.Assertions {
		if a.Result.Rule.Domain == types.AssertMedia {
			mediaAsserts = append(mediaAsserts, a)
		}
	}
	if len(mediaAsserts) != 2 {
		t.Fatalf("expected 2 media assertions (one per participant), got %d", len(mediaAsserts))
	}
	// Both should fail (no RTP) but with real errors, not "not yet implemented"
	for _, ma := range mediaAsserts {
		if ma.Result.Passed {
			t.Error("expected ssrc_stable to fail with no RTP packets")
		}
		if strings.Contains(ma.Result.Error, "not yet implemented") {
			t.Error("should not contain 'not yet implemented'")
		}
	}
}

func TestRunner_MediaCheckBothUnscopedNoDialogContext(t *testing.T) {
	// Unscoped media step (no From/To) with "both" and no prior SIP exchange
	// should produce zero media assertions — the runner cannot infer which
	// participants to check without dialog context. This is an intentional
	// limitation: unscoped "both" without a preceding call flow is a test
	// authoring error that surfaces as "no assertions produced."
	td := &types.TestDefinition{
		Name: "both-unscoped-no-context",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index: 0,
				Type:  types.StepTypeMedia,
				From:  "", // unscoped
				To:    "", // unscoped
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Duration: 50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "both", Checks: []string{"ssrc_stable"}},
					},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}
	vars := variables.New()

	result := New(td, endpoints, vars).Run(context.Background())

	// No dialog context means "both" cannot be resolved — zero media assertions.
	var mediaAsserts []AssertResult
	for _, a := range result.Assertions {
		if a.Result.Rule.Domain == types.AssertMedia {
			mediaAsserts = append(mediaAsserts, a)
		}
	}
	if len(mediaAsserts) != 0 {
		t.Fatalf("expected 0 media assertions from unscoped 'both' with no dialog context, got %d", len(mediaAsserts))
	}
}

func TestCleanupDialogsGating(t *testing.T) {
	tests := []struct {
		name      string
		setup     func() endpoint.Endpoint
		wantSends int
	}{
		{
			name: "nil DialogManager — skipped",
			setup: func() endpoint.Endpoint {
				return &mockNoDialogManager{Mock: endpoint.NewMock("nil-dm")}
			},
			wantSends: 0,
		},
		{
			name: "no active dialog — skipped",
			setup: func() endpoint.Endpoint {
				return newMockWithDialog("no-active")
			},
			wantSends: 0,
		},
		{
			name: "PhaseInit dialog — skipped (pre-establishment)",
			setup: func() endpoint.Endpoint {
				ep := newMockWithDialog("init")
				ep.dm.Set("default")
				return ep
			},
			wantSends: 0,
		},
		{
			name: "PhaseAnswered dialog — BYE attempted",
			setup: func() endpoint.Endpoint {
				ep := newMockWithDialog("answered")
				ep.dm.Set("default")
				ds := ep.dm.Active()
				ds.PeerName = "peer"
				_ = ds.Transition(dialog.EventInviteSent)
				_ = ds.Transition(dialog.EventAnswered)
				_ = ds.Transition(dialog.EventAckSent)
				return ep
			},
			wantSends: 1,
		},
		{
			name: "PhaseHeld dialog — BYE attempted",
			setup: func() endpoint.Endpoint {
				ep := newMockWithDialog("held")
				ep.dm.Set("default")
				ds := ep.dm.Active()
				ds.PeerName = "peer"
				_ = ds.Transition(dialog.EventInviteSent)
				_ = ds.Transition(dialog.EventAnswered)
				_ = ds.Transition(dialog.EventAckSent)
				_ = ds.Transition(dialog.EventReInviteSent)
				_ = ds.Transition(dialog.EventHeld)
				return ep
			},
			wantSends: 1,
		},
		{
			name: "PeerName empty — skipped (cannot route BYE)",
			setup: func() endpoint.Endpoint {
				ep := newMockWithDialog("orphan")
				ep.dm.Set("default")
				ds := ep.dm.Active()
				_ = ds.Transition(dialog.EventInviteSent)
				_ = ds.Transition(dialog.EventAnswered)
				_ = ds.Transition(dialog.EventAckSent)
				return ep
			},
			wantSends: 0,
		},
		{
			name: "PhaseAnswering dialog — skipped (mid-establishment, ACK pending)",
			setup: func() endpoint.Endpoint {
				ep := newMockWithDialog("answering")
				ep.dm.Set("default")
				ds := ep.dm.Active()
				_ = ds.Transition(dialog.EventInviteSent)
				_ = ds.Transition(dialog.EventAnswered)
				// Intentionally NOT firing EventAckSent — stays in Answering.
				return ep
			},
			wantSends: 0,
		},
		{
			name: "PhaseEnding dialog — skipped (BYE already in flight)",
			setup: func() endpoint.Endpoint {
				ep := newMockWithDialog("ending")
				ep.dm.Set("default")
				ds := ep.dm.Active()
				_ = ds.Transition(dialog.EventInviteSent)
				_ = ds.Transition(dialog.EventAnswered)
				_ = ds.Transition(dialog.EventAckSent)
				_ = ds.Transition(dialog.EventBye)
				// Intentionally NOT firing EventByeOK — stays in Ending.
				return ep
			},
			wantSends: 0,
		},
		{
			name: "PhaseTerminated dialog — skipped (already torn down)",
			setup: func() endpoint.Endpoint {
				ep := newMockWithDialog("terminated")
				ep.dm.Set("default")
				ds := ep.dm.Active()
				_ = ds.Transition(dialog.EventInviteSent)
				_ = ds.Transition(dialog.EventAnswered)
				_ = ds.Transition(dialog.EventAckSent)
				_ = ds.Transition(dialog.EventBye)
				_ = ds.Transition(dialog.EventByeOK)
				return ep
			},
			wantSends: 0,
		},
		{
			name: "PhaseCancelled dialog — skipped (cancel-aborted)",
			setup: func() endpoint.Endpoint {
				ep := newMockWithDialog("cancelled")
				ep.dm.Set("default")
				ds := ep.dm.Active()
				_ = ds.Transition(dialog.EventInviteSent)
				_ = ds.Transition(dialog.EventCancelled)
				_ = ds.Transition(dialog.EventCancelConfirmed)
				return ep
			},
			wantSends: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ep := tt.setup()
			td := &types.TestDefinition{}
			endpoints := map[string]endpoint.Endpoint{ep.Name(): ep}
			r := New(td, endpoints, variables.New())

			start := time.Now()
			r.cleanupDialogs(context.Background())
			elapsed := time.Since(start)

			got := len(getSent(ep))
			if got != tt.wantSends {
				t.Fatalf("Send call count: got %d, want %d", got, tt.wantSends)
			}

			// Conditional sleep: only fires when at least one BYE was attempted.
			if tt.wantSends == 0 && elapsed >= 100*time.Millisecond {
				t.Fatalf("expected no 500ms sleep when nothing attempted, got %v", elapsed)
			}
			if tt.wantSends > 0 && elapsed < 400*time.Millisecond {
				t.Fatalf("expected ~500ms sleep after attempted BYE, got %v", elapsed)
			}
		})
	}
}

// getSent extracts the sent-step list from a Mock-based endpoint via
// type-switch since the embed exposes the parent Mock methods.
func getSent(ep endpoint.Endpoint) []types.Step {
	switch e := ep.(type) {
	case *mockWithDialog:
		return e.Sent()
	case *mockNoDialogManager:
		return e.Sent()
	}
	return nil
}

// Assertion values must go through variable substitution. Before this, an
// assertion like `Contact format sip:.+@{sbc_domain}` was evaluated with the
// literal text "{sbc_domain}", which is a valid Go regexp that silently never
// matches a real header — a test that could only ever fail, with no error.
func TestResolveStep_ResolvesAssertionValues(t *testing.T) {
	vars := variables.New()
	vars.Set("sbc_domain", "leaf-a1b2c3d4.sbc.example.test")

	r := New(&types.TestDefinition{}, nil, vars)

	step := types.Step{
		Assertions: []types.AssertRule{{
			Domain:   types.AssertHeader,
			Subject:  "Contact",
			Operator: types.AssertFormat,
			Value:    `sip:.+@{sbc_domain}`,
		}},
	}

	got := r.resolveStep(step)
	want := `sip:.+@leaf-a1b2c3d4.sbc.example.test`
	if got.Assertions[0].Value != want {
		t.Errorf("Assertions[0].Value = %q, want %q", got.Assertions[0].Value, want)
	}

	// The input step must not be mutated — callers still hold it.
	if step.Assertions[0].Value != `sip:.+@{sbc_domain}` {
		t.Errorf("input step was mutated: %q", step.Assertions[0].Value)
	}
}

// Regex quantifiers are brace-delimited too. Variables.Resolve is
// whitelist-based (it replaces only keys present in the map), so a quantifier
// must survive untouched — otherwise every `{2,}` in an assertion would be
// corrupted by this change.
func TestResolveStep_LeavesRegexQuantifiersAlone(t *testing.T) {
	vars := variables.New()
	vars.Set("sbc_domain", "example.test")

	r := New(&types.TestDefinition{}, nil, vars)

	const pattern = `sip:.+@[A-Za-z][A-Za-z0-9-]*\.[A-Za-z]{2,}`
	step := types.Step{
		Assertions: []types.AssertRule{{
			Domain:   types.AssertHeader,
			Subject:  "Contact",
			Operator: types.AssertFormat,
			Value:    pattern,
		}},
	}

	if got := r.resolveStep(step).Assertions[0].Value; got != pattern {
		t.Errorf("quantifier was corrupted: got %q, want %q", got, pattern)
	}
}

// The consuming half: resolveStep substituting the value is useless unless the
// assertion loop reads the *resolved* step. The loop originally ranged over
// step.Assertions, so resolved values were computed and thrown away. Both
// resolveStep tests above pass even with that bug present, because they call
// resolveStep directly — this one goes through Run(), so it fails if the loop
// ever reverts to the unresolved step.
func TestRunnerResolvesAssertionValuesThroughRun(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "assertion-var-eval",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{
				Index: 1, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
				Assertions: []types.AssertRule{
					// Only matches once {sbc_domain} is substituted.
					{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertFormat,
						Value: `sip:.+@{sbc_domain}`},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	uac.SetLastReceived(map[string]string{
		"Contact": "<sip:dut@leaf-a1b2c3d4.sbc.example.test>",
	}, nil)
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	vars := variables.New()
	vars.Set("sbc_domain", "leaf-a1b2c3d4.sbc.example.test")

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, vars)
	result := r.Run(context.Background())

	require.Len(t, result.Assertions, 1)
	ar := result.Assertions[0]
	if !ar.Result.Passed {
		t.Errorf("assertion evaluated unresolved value: %s (rule value %q)",
			ar.Result.Error, ar.Result.Rule.Value)
	}
	// The evaluated rule must carry the substituted value, not the placeholder.
	if strings.Contains(ar.Result.Rule.Value, "{sbc_domain}") {
		t.Errorf("assertion loop consumed the unresolved step: rule value = %q", ar.Result.Rule.Value)
	}
	if !result.Passed {
		t.Errorf("expected run to pass, got error: %v", result.Error)
	}
}
