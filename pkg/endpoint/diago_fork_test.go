//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestDiagoForkEmitTwoEarlyDialogsOneAnswers exercises the emit side:
// a UAS responds to one INVITE with two early dialogs (distinct To-tags
// via @branch A / @branch B), then branch B answers. The UAC ACKs the
// answered branch. Verifies: distinct per-branch To-tags were minted;
// the answered branch is promoted under the parent name and reaches
// Answered via an ACK routed by To-tag (B5 + B6).
func TestDiagoForkEmitTwoEarlyDialogsOneAnswers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer uas.Stop()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

	// UAC → INVITE
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	// UAS → 180 on branch A
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse, Branch: "A"}); err != nil {
		t.Fatalf("UAS 180 A: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180 A: %v", err)
	}

	// UAS → 180 on branch B
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse, Branch: "B"}); err != nil {
		t.Fatalf("UAS 180 B: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180 B: %v", err)
	}

	// UAS → 200 on branch B (B answers)
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse, Branch: "B"}); err != nil {
		t.Fatalf("UAS 200 B: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200 B: %v", err)
	}

	// UAC → ACK (carries branch B's To-tag, captured from the 200)
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC ACK: %v", err)
	}

	// Allow the ACK to land and route.
	deadline := time.Now().Add(2 * time.Second)
	mgr := uas.DialogManager()
	for {
		if mgr.Get("default").CurrentPhase() == dialog.PhaseAnswered {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("answered branch did not reach Answered; phase=%s", mgr.Get("default").CurrentPhase())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Distinct per-branch To-tags were minted.
	tagA, okA := mgr.BranchTagForLabel("default", "A")
	tagB, okB := mgr.BranchTagForLabel("default", "B")
	if !okA || !okB {
		t.Fatalf("branch labels not bound: A=%v B=%v", okA, okB)
	}
	if tagA == tagB {
		t.Fatalf("branches A and B share a To-tag %q; must be distinct", tagA)
	}

	// The promoted parent IS the answered branch B (carries tagB).
	promoted := mgr.Get("default")
	if promoted.BranchTag != tagB {
		t.Fatalf("promoted dialog BranchTag=%q, want branch B tag %q", promoted.BranchTag, tagB)
	}
	t.Logf("fork emit OK: tagA=%s tagB=%s, branch B promoted and Answered", tagA, tagB)
}

// TestDiagoForkReceiveTracksBranchesByToTag exercises the receive side:
// the UAC issues one INVITE and receives two early dialogs (distinct
// To-tags via the UAS emitting @branch A / @branch B), then a 200 on
// branch B. The UAC's @branch-scoped Expects route by To-tag, the
// arrival goroutine ensures per-branch State objects, captureDialogState
// lands on the answered branch, and the promoted parent on the UAC side
// resolves to branch B with B's RemoteTag (B2, B4).
func TestDiagoForkReceiveTracksBranchesByToTag(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer uas.Stop()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	// UAS emits two forks with distinct To-tags; B answers.
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse, Branch: "A"}); err != nil {
		t.Fatalf("UAS 180 A: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse, Branch: "B"}); err != nil {
		t.Fatalf("UAS 180 B: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse, Branch: "B"}); err != nil {
		t.Fatalf("UAS 200 B: %v", err)
	}

	// UAC tracks branches: per-branch Expects matched by To-tag (B2).
	// Order intentionally NOT the wire-arrival order to exercise the
	// retention path — the 200-B arrives near-immediately so it can land
	// in pendingMsgs before the matching 180-B step claims its own.
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse, Branch: "A"}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180 A: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse, Branch: "B"}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180 B: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse, Branch: "B"}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200 B: %v", err)
	}

	// UAC's promoted default now resolves to branch B with B's tag.
	uacMgr := uac.DialogManager()
	tagAOnUAC, okA := uacMgr.BranchTagForLabel("default", "A")
	tagBOnUAC, okB := uacMgr.BranchTagForLabel("default", "B")
	if !okA || !okB {
		t.Fatalf("UAC labels not bound: A=%v B=%v", okA, okB)
	}
	if tagAOnUAC == tagBOnUAC {
		t.Fatalf("UAC branches share a tag %q; must be distinct", tagAOnUAC)
	}
	uasMgr := uas.DialogManager()
	tagAOnUAS, _ := uasMgr.BranchTagForLabel("default", "A")
	tagBOnUAS, _ := uasMgr.BranchTagForLabel("default", "B")
	if tagAOnUAC != tagAOnUAS || tagBOnUAC != tagBOnUAS {
		t.Fatalf("UAC observed tags do not match UAS-minted tags: A %q vs %q, B %q vs %q",
			tagAOnUAC, tagAOnUAS, tagBOnUAC, tagBOnUAS)
	}

	promoted := uacMgr.Get("default")
	if promoted.RemoteTag != tagBOnUAC {
		t.Fatalf("UAC promoted dialog RemoteTag=%q, want branch B tag %q", promoted.RemoteTag, tagBOnUAC)
	}
	if !promoted.Established {
		t.Fatalf("UAC promoted dialog not established")
	}

	// UAC sends ACK on the promoted branch; UAS should see ACK land on
	// its branch B and reach Answered.
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC ACK: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if uasMgr.Get("default").CurrentPhase() == dialog.PhaseAnswered {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("UAS answered branch did not reach Answered; phase=%s", uasMgr.Get("default").CurrentPhase())
		}
		time.Sleep(10 * time.Millisecond)
	}

	t.Logf("fork receive OK: A=%s B=%s, UAC promoted to branch B Established, UAS branch B Answered",
		tagAOnUAC, tagBOnUAC)
}
