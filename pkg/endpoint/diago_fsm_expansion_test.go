package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// awaitPhase waits up to two seconds for ds to reach want. The caller checks
// the phase it got, so a timeout is reported there with the actual phase.
func awaitPhase(ctx context.Context, ds *dialog.State, want dialog.Phase) {
	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = ds.WaitForPhase(waitCtx, want)
}

// TestDiagoUACRoleSetOnInviteSend confirms the new Role field gets
// stamped at first Transition out of Init (cluster 1 FSM expansion).
func TestDiagoUACRoleSetOnInviteSend(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS-role")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-role" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS-role", Bind: uasAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC-role")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-role" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC-role", Bind: uacAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	if err := uac.Send(ctx, types.Step{
		From: "UAC-role", To: "UAS-role", Method: "INVITE", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("send INVITE: %v", err)
	}
	if got := uac.DialogManager().Active().CurrentRole(); got != dialog.RoleUAC {
		t.Errorf("UAC Role after INVITE send: got %q, want %q", got, dialog.RoleUAC)
	}

	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	if got := uas.DialogManager().Active().CurrentRole(); got != dialog.RoleUAS {
		t.Errorf("UAS Role after INVITE receive: got %q, want %q", got, dialog.RoleUAS)
	}
}

// TestDiagoTryingRingingEarly drives explicit 100/180/183 responses
// and confirms the dialog hits PhaseTrying, PhaseRinging, PhaseEarly
// in that order (cluster 1 FSM expansion).
func TestDiagoTryingRingingEarly(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS-prov")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-prov" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS-prov", Bind: uasAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC-prov")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-prov" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC-prov", Bind: uacAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	if err := uac.Send(ctx, types.Step{
		From: "UAC-prov", To: "UAS-prov", Method: "INVITE", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("UAC INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	// UAS sends 100 Trying.
	if err := uas.Send(ctx, types.Step{
		From: "UAS-prov", To: "UAC-prov", StatusCode: 100, Method: "Trying", Type: types.StepTypeResponse,
	}); err != nil {
		t.Fatalf("UAS send 100: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 100, Type: types.StepTypeResponse}, 2*time.Second); err != nil {
		t.Fatalf("UAC expect 100: %v", err)
	}
	awaitPhase(ctx, uac.DialogManager().Active(), dialog.PhaseTrying)
	if got := uac.DialogManager().Active().CurrentPhase(); got != dialog.PhaseTrying {
		t.Errorf("UAC post-100 phase: got %q, want %q", got, dialog.PhaseTrying)
	}

	// UAS sends 180 Ringing.
	if err := uas.Send(ctx, types.Step{
		From: "UAS-prov", To: "UAC-prov", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse,
	}); err != nil {
		t.Fatalf("UAS send 180: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 2*time.Second); err != nil {
		t.Fatalf("UAC expect 180: %v", err)
	}
	awaitPhase(ctx, uac.DialogManager().Active(), dialog.PhaseRinging)
	if got := uac.DialogManager().Active().CurrentPhase(); got != dialog.PhaseRinging {
		t.Errorf("UAC post-180 phase: got %q, want %q", got, dialog.PhaseRinging)
	}
	if got := uac.DialogManager().Active().CurrentRole(); got != dialog.RoleUAC {
		t.Errorf("UAC Role: got %q, want %q (UAC-side Ringing must keep Role=UAC)", got, dialog.RoleUAC)
	}

	// UAS sends 183 Session Progress.
	if err := uas.Send(ctx, types.Step{
		From: "UAS-prov", To: "UAC-prov", StatusCode: 183, Method: "Session Progress", Type: types.StepTypeResponse,
	}); err != nil {
		t.Fatalf("UAS send 183: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 183, Type: types.StepTypeResponse}, 2*time.Second); err != nil {
		t.Fatalf("UAC expect 183: %v", err)
	}
	awaitPhase(ctx, uac.DialogManager().Active(), dialog.PhaseEarly)
	if got := uac.DialogManager().Active().CurrentPhase(); got != dialog.PhaseEarly {
		t.Errorf("UAC post-183 phase: got %q, want %q", got, dialog.PhaseEarly)
	}

	// History should reflect the full progression.
	hist := uac.DialogManager().Active().History()
	want := []dialog.Phase{
		dialog.PhaseInit, dialog.PhaseDialing,
		dialog.PhaseTrying, dialog.PhaseRinging, dialog.PhaseEarly,
	}
	if len(hist) != len(want) {
		t.Fatalf("UAC PhaseHistory: got %v, want %v", hist, want)
	}
	for i := range want {
		if hist[i] != want[i] {
			t.Errorf("History[%d]: got %q, want %q", i, hist[i], want[i])
		}
	}
}

// TestDiagoUASReinviteReceived confirms the UAS-side re-INVITE
// receive path enters PhaseUpdating (closes Round 12 known gap).
//
// Coverage scope: we exercise the FSM transition that fires in the
// sipgo OnInvite handler (blockingHandler), which is the cluster-1
// surface this test is here to pin. We deliberately DO NOT call
// uas.Expect on the re-INVITE — that path would route through
// matchMsg → mediaSess.RemoteSDP, which has a known upstream data
// race in github.com/emiago/diago/media on the runtime
// MediaSession fields (Raddr/rtcpRaddr/mode/SRTP contexts) when the
// background RTCP monitor is running on the initial-INVITE's
// RTPSession. The fix is a sync.RWMutex on those fields; it lives
// on a local fork and is the basis for an upstream PR. Once
// upstream merges and releases, restore uas.Expect here for full
// wire-receive coverage of the re-INVITE leg.
//
// Synchronization: State.WaitForPhase (channel-based, no polling)
// observes the transition deterministically.
func TestDiagoUASReinviteReceived(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS-reinv")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-reinv" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS-reinv", Bind: uasAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC-reinv")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-reinv" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC-reinv", Bind: uacAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// Establish the call: INVITE → 200 → ACK.
	if err := uac.Send(ctx, types.Step{From: "UAC-reinv", To: "UAS-reinv", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS-reinv", To: "UAC-reinv", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 200: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 3*time.Second); err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}
	if err := uac.Send(ctx, types.Step{From: "UAC-reinv", To: "UAS-reinv", Method: "ACK", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("ACK: %v", err)
	}
	awaitPhase(ctx, uas.DialogManager().Active(), dialog.PhaseAnswered)
	if got := uas.DialogManager().Active().CurrentPhase(); got != dialog.PhaseAnswered {
		t.Fatalf("UAS post-ACK phase: got %q, want %q", got, dialog.PhaseAnswered)
	}

	// UAC sends re-INVITE; OnInvite fires EventReInviteReceived on
	// the UAS originDialog. WaitForPhase observes the FSM transition
	// deterministically (no sleeps). uas.Expect on the re-INVITE is
	// intentionally skipped — see the doc comment above for the
	// upstream race scope.
	if err := uac.Send(ctx, types.Step{From: "UAC-reinv", To: "UAS-reinv", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("re-INVITE: %v", err)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 3*time.Second)
	defer waitCancel()
	if err := uas.DialogManager().Active().WaitForPhase(waitCtx, dialog.PhaseUpdating); err != nil {
		t.Fatalf("WaitForPhase Updating: %v (closes Round 12 known gap)", err)
	}
	if got := uas.DialogManager().Active().UpdatingDirection(); got != dialog.RoleUAS {
		t.Errorf("UpdatingDirection: got %q, want %q (UAS-received re-INVITE)", got, dialog.RoleUAS)
	}
}
