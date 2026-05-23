//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestDiagoUASAckRoutingRace pins the UAS ACK routing fix from
// cluster 1 FSM expansion (codex HIGH #2): when the runner switches
// the active dialog between 2xx send and ACK receipt, the
// EventAckReceived must still fire on the originating dialog (the
// one captured at 2xx send), NOT on `dialogs.Active()`.
//
// This is the receive-side counterpart of Round 8's CANCEL routing
// fix. It is race-safe — the test exercises initial INVITE flow only,
// not re-INVITE renegotiation that surfaces the upstream diago/media
// race (see diago_fsm_expansion_test.go).
func TestDiagoUASAckRoutingRace(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uas := NewDiago("UAS-ackroute")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-ackroute" {
			return "127.0.0.1:15340"
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS-ackroute", Bind: "127.0.0.1:15341", Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer uas.Stop()

	uac := NewDiago("UAC-ackroute")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-ackroute" {
			return "127.0.0.1:15341"
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC-ackroute", Bind: "127.0.0.1:15340", Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

	// UAC sends INVITE on its default dialog. UAS receives on default.
	if err := uac.Send(ctx, types.Step{
		From: "UAC-ackroute", To: "UAS-ackroute", Method: "INVITE", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	// UAS sends 200 OK — originDialog ("default") is captured into
	// inviteAckRouting BEFORE Respond() returns to avoid the
	// loopback ACK-before-map-insert race (codex HIGH #1 fix).
	if err := uas.Send(ctx, types.Step{
		From: "UAS-ackroute", To: "UAC-ackroute", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}); err != nil {
		t.Fatalf("UAS 200: %v", err)
	}

	// Switch UAS active dialog BEFORE the ACK arrives. If the ACK
	// handler reads dialogs.Active(), the EventAckReceived would
	// land on "transfer" and "default" would stick in Answering.
	uas.SetDialog("transfer")

	// UAC sees the 200 and sends ACK.
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 3*time.Second); err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}
	if err := uac.Send(ctx, types.Step{
		From: "UAC-ackroute", To: "UAS-ackroute", Method: "ACK", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("UAC ACK: %v", err)
	}

	// Settle for the ACK to land at UAS.
	time.Sleep(150 * time.Millisecond)

	// The originating "default" dialog must have advanced to Answered
	// (EventAckReceived routed correctly).
	if got := uas.DialogManager().Get("default").CurrentPhase(); got != dialog.PhaseAnswered {
		t.Errorf("default dialog post-ACK phase: got %q, want %q (ACK misrouted to active dialog?)",
			got, dialog.PhaseAnswered)
	}
	// "transfer" must remain pristine.
	if got := uas.DialogManager().Get("transfer").CurrentPhase(); got != dialog.PhaseInit {
		t.Errorf("transfer dialog post-ACK phase: got %q, want %q (EventAckReceived misrouted)",
			got, dialog.PhaseInit)
	}
}
