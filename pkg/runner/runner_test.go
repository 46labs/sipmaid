package runner

import (
	"context"
	"testing"
	"time"

	"github.com/sipmaid/sipmaid/pkg/endpoint"
	"github.com/sipmaid/sipmaid/pkg/types"
)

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
	})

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
	})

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

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas})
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

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas})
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
	})

	result := r.Run(context.Background())

	if result.Passed {
		t.Error("expected test to fail on wrong status code")
	}
	if result.Steps[1].Error == nil {
		t.Error("expected step 1 to have error")
	}
}
