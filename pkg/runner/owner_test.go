package runner

import (
	"testing"

	"github.com/46labs/sipmaid/pkg/types"
)

func TestStepOwner(t *testing.T) {
	t.Parallel()

	td := &types.TestDefinition{Participants: []types.Participant{
		{Name: "DUT", Type: types.ParticipantTypeDUT}, {Name: "UAC"}, {Name: "UAS"},
	}}
	r := &Runner{td: td}
	for _, tc := range []struct {
		name string
		step types.Step
		want string
	}{
		{"controlled sender", types.Step{From: "UAC", To: "UAS"}, "UAC"},
		{"DUT sender: the receiver", types.Step{From: "DUT", To: "UAS"}, "UAS"},
		{"unscoped media: the first controlled participant", types.Step{Type: types.StepTypeMedia}, "UAC"},
		{"DUT to DUT: the first controlled participant", types.Step{From: "DUT", To: "DUT"}, "UAC"},
	} {
		if got := r.stepOwner(tc.step); got != tc.want {
			t.Errorf("%s: owner = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestAssertJudge(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		step types.Step
		rule types.AssertRule
		want string
	}{
		{"request header: the receiver", types.Step{Type: types.StepTypeSend, From: "UAC", To: "UAS"}, types.AssertRule{Domain: types.AssertHeader}, "UAS"},
		{"request identity: the receiver", types.Step{Type: types.StepTypeSend, From: "UAC", To: "UAS"}, types.AssertRule{Domain: types.AssertIdentity}, "UAS"},
		{"response identity: the verifier", types.Step{Type: types.StepTypeResponse, From: "UAS", To: "UAC"}, types.AssertRule{Domain: types.AssertIdentity}, "UAS"},
	} {
		if got := assertJudge(tc.step, tc.rule); got != tc.want {
			t.Errorf("%s: judge = %q, want %q", tc.name, got, tc.want)
		}
	}
}
