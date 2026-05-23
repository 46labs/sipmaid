package runner

import (
	"testing"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// stampCSeq drives the runner's pairing pass over a slice of steps
// without executing them. Mirrors the in-loop call in Run() — the
// dialog manager is updated when step.Dialog is set, then
// applyCSeqPairing stamps ExpectedCSeqMethod. Returns the
// post-pairing step copies.
func stampCSeq(t *testing.T, r *Runner, steps []types.Step) []types.Step {
	t.Helper()
	out := make([]types.Step, len(steps))
	for i, step := range steps {
		if step.Dialog != "" {
			r.dm.Set(step.Dialog)
		}
		resolved := step // shallow copy is fine — pairing only writes ExpectedCSeqMethod
		r.applyCSeqPairing(&resolved)
		out[i] = resolved
	}
	return out
}

func newRunnerForCSeqTest() *Runner {
	return New(&types.TestDefinition{},
		map[string]endpoint.Endpoint{
			"UAC": endpoint.NewMock("UAC"),
			"UAS": endpoint.NewMock("UAS"),
		},
		variables.New())
}

// TestRunnerPairsCSeqByDialog covers the inference algorithm across
// the canonical call flows. Each sub-test asserts the stamped
// ExpectedCSeqMethod after the pairing pass.
func TestRunnerPairsCSeqByDialog(t *testing.T) {
	t.Run("INVITE -> 100 -> 180 -> 200: all three responses stamp INVITE", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 100, Type: types.StepTypeResponse},
			{From: "UAS", To: "UAC", StatusCode: 180, Type: types.StepTypeResponse},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse},
		})
		for i := 1; i < 4; i++ {
			if out[i].ExpectedCSeqMethod != "INVITE" {
				t.Errorf("step %d: ExpectedCSeqMethod=%q, want INVITE", i, out[i].ExpectedCSeqMethod)
			}
		}
	})

	t.Run("INVITE -> 200 -> ACK -> BYE -> 200: first 200 INVITE, second 200 BYE", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse},
			{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend},
			{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse},
		})
		if out[1].ExpectedCSeqMethod != "INVITE" {
			t.Errorf("first 200: ExpectedCSeqMethod=%q, want INVITE", out[1].ExpectedCSeqMethod)
		}
		if out[4].ExpectedCSeqMethod != "BYE" {
			t.Errorf("second 200: ExpectedCSeqMethod=%q, want BYE", out[4].ExpectedCSeqMethod)
		}
	})

	t.Run("INVITE -> 100 -> CANCEL -> 200/CANCEL -> 487/INVITE -> ACK", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 100, Type: types.StepTypeResponse},
			{From: "UAC", To: "UAS", Method: "CANCEL", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}, // to CANCEL
			{From: "UAS", To: "UAC", StatusCode: 487, Type: types.StepTypeResponse}, // to INVITE
			{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend},
		})
		// 100 is provisional to INVITE
		if out[1].ExpectedCSeqMethod != "INVITE" {
			t.Errorf("100: ExpectedCSeqMethod=%q, want INVITE", out[1].ExpectedCSeqMethod)
		}
		// 200 should pair with CANCEL (most-recent reverse-direction request)
		if out[3].ExpectedCSeqMethod != "CANCEL" {
			t.Errorf("200/CANCEL: ExpectedCSeqMethod=%q, want CANCEL", out[3].ExpectedCSeqMethod)
		}
		// 487 should pair with INVITE (CANCEL popped on its 200; INVITE is what's left)
		if out[4].ExpectedCSeqMethod != "INVITE" {
			t.Errorf("487/INVITE: ExpectedCSeqMethod=%q, want INVITE", out[4].ExpectedCSeqMethod)
		}
	})

	t.Run("parallel @dialog flows pair independently", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		// Two named dialogs between the SAME parties — without per-
		// dialog scoping these would collide on a (From, To) stack.
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Dialog: "callA"},
			{From: "UAC", To: "UAS", Method: "REGISTER", Type: types.StepTypeSend, Dialog: "callB"},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, Dialog: "callB"},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, Dialog: "callA"},
		})
		if out[2].ExpectedCSeqMethod != "REGISTER" {
			t.Errorf("callB 200: ExpectedCSeqMethod=%q, want REGISTER", out[2].ExpectedCSeqMethod)
		}
		if out[3].ExpectedCSeqMethod != "INVITE" {
			t.Errorf("callA 200: ExpectedCSeqMethod=%q, want INVITE", out[3].ExpectedCSeqMethod)
		}
	})

	t.Run("inherited dialog: 200 OK after named INVITE pairs under that dialog", func(t *testing.T) {
		// The @dialog annotation sets the active dialog on the
		// INVITE; the subsequent 200 OK has no annotation but
		// inherits via r.dm. Pairing key must use the runtime
		// active dialog (r.dm.ActiveName()), not step.Dialog.
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Dialog: "original"},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}, // inherits "original"
		})
		if out[1].ExpectedCSeqMethod != "INVITE" {
			t.Errorf("inherited dialog 200: ExpectedCSeqMethod=%q, want INVITE (inheritance broken?)", out[1].ExpectedCSeqMethod)
		}
	})

	t.Run("orphan response (no prior request) leaves ExpectedCSeqMethod empty", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse},
		})
		if out[0].ExpectedCSeqMethod != "" {
			t.Errorf("orphan: ExpectedCSeqMethod=%q, want empty (no validation)", out[0].ExpectedCSeqMethod)
		}
	})
}

// TestRunnerCSeqOverrideStamping confirms the runner's pairing pass
// preserves the CSeqOverride field provided by the parser. Validation
// behavior itself is exercised in the Diago integration tests (Mock
// ignores CSeq).
func TestRunnerCSeqOverrideStamping(t *testing.T) {
	r := newRunnerForCSeqTest()
	in := []types.Step{
		{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
		{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, CSeqOverride: "BYE"},
	}
	out := stampCSeq(t, r, in)
	if out[1].CSeqOverride != "BYE" {
		t.Errorf("CSeqOverride dropped during stamping: got %q, want BYE", out[1].CSeqOverride)
	}
	// Inference still runs and stamps ExpectedCSeqMethod=INVITE; the
	// override would win at validate time per the documented
	// precedence in Diago.matchMsg.
	if out[1].ExpectedCSeqMethod != "INVITE" {
		t.Errorf("inferred ExpectedCSeqMethod should still stamp alongside override: got %q", out[1].ExpectedCSeqMethod)
	}
}
