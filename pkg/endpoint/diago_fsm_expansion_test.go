//go:build integration && !race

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
// NOTE: this test is excluded under the race detector via the
// build tag below — exercising a re-INVITE while the initial-INVITE
// RTPSession is already running surfaces an upstream race in
// diago/media between MediaSession.RemoteSDP (write addr) and
// RTPSession.MonitorBackground (read addr.String() for logging).
// The FSM transition itself is unit-tested in
// pkg/dialog/dialog_test.go::TestReInviteReceivedAndAccepted under
// the race detector and passes; this integration test confirms the
// wire wiring without -race.
//
// TODO: upstream the diago/media race fix; once fixed, drop the
// !race build tag.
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
	if err := uac.Send(ctx, types.Step{From: "UAC-reinv", To: "UAS-reinv", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("re-INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect re-INVITE: %v", err)
	}
	if got := uas.DialogManager().Active().CurrentPhase(); got != dialog.PhaseUpdating {
		t.Errorf("UAS post-re-INVITE phase: got %q, want %q (closes Round 12 known gap)", got, dialog.PhaseUpdating)
	}
	if got := uas.DialogManager().Active().UpdatingDirection(); got != dialog.RoleUAS {
		t.Errorf("UpdatingDirection: got %q, want %q (UAS-received re-INVITE)", got, dialog.RoleUAS)
	}
}
