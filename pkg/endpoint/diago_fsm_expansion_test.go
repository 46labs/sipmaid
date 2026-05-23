//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestDiagoUACRoleSetOnInviteSend confirms the new Role field gets
// stamped at first Transition out of Init (cluster 1 FSM expansion).
func TestDiagoUACRoleSetOnInviteSend(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uas := NewDiago("UAS-role")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-role" {
			return "127.0.0.1:15310"
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS-role", Bind: "127.0.0.1:15311", Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer uas.Stop()

	uac := NewDiago("UAC-role")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-role" {
			return "127.0.0.1:15311"
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC-role", Bind: "127.0.0.1:15310", Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uas := NewDiago("UAS-prov")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-prov" {
			return "127.0.0.1:15320"
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS-prov", Bind: "127.0.0.1:15321", Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer uas.Stop()

	uac := NewDiago("UAC-prov")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-prov" {
			return "127.0.0.1:15321"
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC-prov", Bind: "127.0.0.1:15320", Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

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
	time.Sleep(50 * time.Millisecond)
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
	time.Sleep(50 * time.Millisecond)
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
	time.Sleep(50 * time.Millisecond)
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
// receive path now correctly enters PhaseUpdating (was a Round 12
// known gap; closed in cluster 1).
//
// Race-safe: the FSM transition fires in the sipgo OnInvite handler
// inside `blockingHandler` — that is what we are testing here. The
// Expect path that triggers `matchMsg` and calls into
// `mediaSess.RemoteSDP` is intentionally NOT exercised on the
// re-INVITE leg, because upstream diago/media has a benign race
// between `MediaSession.SetRemoteAddr` and
// `RTPSession.MonitorBackground` (the monitor reads the remote-addr
// pointer for a log line while RemoteSDP rewrites it during
// renegotiation). That race is in the log path and does not affect
// FSM correctness, but the race detector still flags it.
//
// We verify the FSM transition by polling the dialog phase after
// sending the re-INVITE. blockingHandler observes the request,
// fires `EventReInviteReceived`, and that transition is what this
// test pins. We do NOT call uas.Expect on the re-INVITE so the
// SDP-renegotiation path is never reached.
//
// TODO: contribute a fix upstream so MonitorBackground takes a
// read lock (or atomically snapshots the addr) — then this test
// can switch back to uas.Expect for a more thorough check.
func TestDiagoUASReinviteReceived(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uas := NewDiago("UAS-reinv")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-reinv" {
			return "127.0.0.1:15330"
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS-reinv", Bind: "127.0.0.1:15331", Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer uas.Stop()

	uac := NewDiago("UAC-reinv")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-reinv" {
			return "127.0.0.1:15331"
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC-reinv", Bind: "127.0.0.1:15330", Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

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
	time.Sleep(100 * time.Millisecond)
	if got := uas.DialogManager().Active().CurrentPhase(); got != dialog.PhaseAnswered {
		t.Fatalf("UAS post-ACK phase: got %q, want %q", got, dialog.PhaseAnswered)
	}

	// UAC sends a re-INVITE — UAS must now enter PhaseUpdating.
	// We intentionally do NOT call uas.Expect on the re-INVITE; see
	// the doc comment above. The FSM event fires inside the sipgo
	// OnInvite handler when the request arrives at the UAS, before
	// matchMsg ever runs. Poll for the phase transition with a
	// bounded deadline so the test is deterministic in CI.
	if err := uac.Send(ctx, types.Step{From: "UAC-reinv", To: "UAS-reinv", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("re-INVITE: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		phase := uas.DialogManager().Active().CurrentPhase()
		if phase == dialog.PhaseUpdating {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("UAS post-re-INVITE phase: got %q, want %q (closes Round 12 known gap)", phase, dialog.PhaseUpdating)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := uas.DialogManager().Active().UpdatingDirection(); got != dialog.RoleUAS {
		t.Errorf("UpdatingDirection: got %q, want %q (UAS-received re-INVITE)", got, dialog.RoleUAS)
	}
}
