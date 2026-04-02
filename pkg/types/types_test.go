package types

import (
	"testing"
	"time"
)

func TestNewTestDefinition(t *testing.T) {
	td := &TestDefinition{
		Name:        "basic-call",
		Description: "A basic SIP call test",
		Tags:        []string{"smoke", "media"},
		Timeout:     30 * time.Second,
		Participants: []Participant{
			{Name: "UAC", Bind: "0.0.0.0:5060", Transport: "udp"},
			{Name: "UAS", Bind: "0.0.0.0:5062", Transport: "udp"},
		},
		Steps: []Step{
			{
				From:    "UAC",
				To:      "UAS",
				Method:  "INVITE",
				Type:    StepTypeSend,
				Timeout: 5 * time.Second,
				Headers: map[string]string{
					"From": "<sip:alice@example.com>",
				},
			},
			{
				From:       "UAS",
				To:         "UAC",
				Method:     "200 OK",
				Type:       StepTypeResponse,
				StatusCode: 200,
			},
		},
	}

	if td.Name != "basic-call" {
		t.Errorf("expected name 'basic-call', got %q", td.Name)
	}
	if len(td.Participants) != 2 {
		t.Errorf("expected 2 participants, got %d", len(td.Participants))
	}
	if len(td.Steps) != 2 {
		t.Errorf("expected 2 steps, got %d", len(td.Steps))
	}
	if td.Steps[0].Type != StepTypeSend {
		t.Errorf("expected step type Send, got %v", td.Steps[0].Type)
	}
	if td.Steps[1].StatusCode != 200 {
		t.Errorf("expected status code 200, got %d", td.Steps[1].StatusCode)
	}
}

func TestStepIsProvisional(t *testing.T) {
	step := Step{StatusCode: 100, Type: StepTypeResponse}
	if !step.IsProvisional() {
		t.Error("expected 100 to be provisional")
	}

	step2 := Step{StatusCode: 200, Type: StepTypeResponse}
	if step2.IsProvisional() {
		t.Error("expected 200 to not be provisional")
	}
}

func TestParticipantIsControlled(t *testing.T) {
	uac := Participant{Name: "UAC", Type: ParticipantTypeSIP}
	if !uac.IsControlled() {
		t.Error("expected UAC to be controlled")
	}

	dut := Participant{Name: "DUT", Type: ParticipantTypeDUT}
	if dut.IsControlled() {
		t.Error("expected DUT to not be controlled")
	}
}

func TestMediaConfig(t *testing.T) {
	mc := MediaConfig{
		Direction: MediaDirectionSendRecv,
		Duration:  5 * time.Second,
		PlayFile:  "audio/reference.wav",
		Verify:    MediaVerifyBoth,
	}

	if mc.Direction != MediaDirectionSendRecv {
		t.Errorf("expected sendrecv, got %v", mc.Direction)
	}
	if mc.Duration != 5*time.Second {
		t.Errorf("expected 5s, got %v", mc.Duration)
	}
}
