//go:build integration

package endpoint

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
)

// TestPrack100relReliableHandshake exercises the canonical RFC 3262
// flow: UAC INVITE (Supported: 100rel) → UAS reliable 180 (RSeq +
// Require: 100rel) → UAC PRACK (RAck) → UAS 200 OK to PRACK →
// UAS 200 OK to INVITE → UAC ACK → cleanup.
//
// Asserts: RSeq + Require:100rel on the reliable 180 wire, RAck on
// the PRACK wire, EventReliableProvisional + EventPrackSent +
// EventPrackReceived + EventPrackAcked logged.
func TestPrack100relReliableHandshake(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
	if err := uas.Start(ctx, types.Participant{
		Name:           "UAS",
		Bind:           uasAddr,
		Transport:      "udp",
		Reliable100rel: true, // advertise + accept rel1xx
	}); err != nil {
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
	if err := uac.Start(ctx, types.Participant{
		Name:           "UAC",
		Bind:           uacAddr,
		Transport:      "udp",
		Reliable100rel: true,
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	// Confirm UAS observed Supported: 100rel on the INVITE.
	uasInviteHeaders := uas.LastReceivedHeaders()
	if got := uasInviteHeaders["Supported"]; !strings.Contains(strings.ToLower(got), "100rel") {
		t.Errorf("INVITE Supported header missing 100rel; got %q", got)
	}

	// UAS sends reliable 180 Ringing.
	if err := uas.Send(ctx, types.Step{
		From:       "UAS",
		To:         "UAC",
		StatusCode: 180,
		Method:     "Ringing",
		Type:       types.StepTypeResponse,
		Reliable:   true,
	}); err != nil {
		t.Fatalf("UAS reliable 180: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180: %v", err)
	}
	// UAC observed the 180 with RSeq + Require:100rel.
	uac180Headers := uac.LastReceivedHeaders()
	if got := uac180Headers["Require"]; !strings.Contains(strings.ToLower(got), "100rel") {
		t.Errorf("reliable 180 missing Require:100rel; got %q", got)
	}
	if got := uac180Headers["RSeq"]; got == "" {
		t.Errorf("reliable 180 missing RSeq header")
	} else {
		t.Logf("UAC received reliable 180 with RSeq=%s", got)
	}
	// UAS dialog tracks the RSeq it sent.
	if uas.DialogManager().Active().LastSentRSeq() == 0 {
		t.Error("UAS LastSentRSeq is 0 after reliable 180")
	}
	// UAC dialog captured rseq + cseq + method for the PRACK builder.
	uacRseq, uacCseq, uacMethod := uac.DialogManager().Active().LastReceivedRSeq()
	if uacRseq == 0 || uacCseq == 0 || uacMethod == "" {
		t.Errorf("UAC did not capture reliable 180 fields: rseq=%d cseq=%d method=%q", uacRseq, uacCseq, uacMethod)
	}
	if !eventHistoryContains(uac.DialogManager().Active(), dialog.EventReliableProvisional) {
		t.Error("UAC event log missing EventReliableProvisional")
	}

	// UAC sends PRACK.
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "PRACK", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC PRACK: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "PRACK", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect PRACK: %v", err)
	}
	// UAS observes RAck on the inbound PRACK.
	uasPrackHeaders := uas.LastReceivedHeaders()
	if got := uasPrackHeaders["RAck"]; got == "" {
		t.Error("PRACK missing RAck header")
	} else {
		t.Logf("UAS received PRACK with RAck=%s", got)
	}
	if !eventHistoryContains(uac.DialogManager().Active(), dialog.EventPrackSent) {
		t.Error("UAC event log missing EventPrackSent")
	}
	if !eventHistoryContains(uas.DialogManager().Active(), dialog.EventPrackReceived) {
		t.Error("UAS event log missing EventPrackReceived")
	}

	// UAS 200 OK to PRACK. step.Method set to "PRACK" so
	// waitForPendingTx routes the response to the PRACK pending tx
	// (otherwise the candidates list prefers the still-open INVITE
	// pending tx and mis-routes the 200 OK to INVITE).
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "PRACK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 200 to PRACK: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200 to PRACK: %v", err)
	}
	if !eventHistoryContains(uac.DialogManager().Active(), dialog.EventPrackAcked) {
		t.Error("UAC event log missing EventPrackAcked")
	}

	// UAS final 200 OK to INVITE.
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 200 to INVITE: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200 to INVITE: %v", err)
	}
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC ACK: %v", err)
	}
	t.Log("100rel/PRACK handshake completed end-to-end")
}

// TestPrackFirstProvisionalGatesUpdate exercises RFC 3311 §5.1 — the
// firstProvisional marker is set on first 1xx send/receive, which is
// what gates UPDATE legality in early-dialog. Asserts the marker flips
// at the right wire moment on BOTH sides.
func TestPrackFirstProvisionalGatesUpdate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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

	// Pre-INVITE: neither side has seen a 1xx.
	if uac.DialogManager().Active().HasFirstProvisional() {
		t.Fatal("UAC firstProvisional should be false pre-INVITE")
	}

	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	// UAS sends 180 — its firstProvisional should flip.
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 180: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180: %v", err)
	}
	// Poll for the receive-side Transition to fire — no time.Sleep
	// (project rule). UAC's firstProvisional flips inside Transition
	// which runs from the response goroutine after Expect returns.
	assert.Eventually(t, func() bool {
		return uas.DialogManager().Active().HasFirstProvisional()
	}, 2*time.Second, 5*time.Millisecond, "UAS firstProvisional should flip on first 1xx send")
	assert.Eventually(t, func() bool {
		return uac.DialogManager().Active().HasFirstProvisional()
	}, 2*time.Second, 5*time.Millisecond, "UAC firstProvisional should flip on first 1xx receive")

	// Cleanup: UAS sends 200, UAC ACKs, then UAC BYE.
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 200: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC ACK: %v", err)
	}
}

// TestUpdateRequestEvents covers M3 receive/send observability —
// UPDATE in established dialog. RFC 3311 §5.2.
func TestUpdateRequestEvents(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uac, uas := setupUACUASPair(t, ctx)

	// UAC sends UPDATE.
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "UPDATE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC UPDATE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "UPDATE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect UPDATE: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 200 to UPDATE: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200 to UPDATE: %v", err)
	}

	if !eventHistoryContains(uac.DialogManager().Active(), dialog.EventUpdateSent) {
		t.Error("UAC event log missing EventUpdateSent")
	}
	if !eventHistoryContains(uas.DialogManager().Active(), dialog.EventUpdateReceived) {
		t.Error("UAS event log missing EventUpdateReceived")
	}
	if !eventHistoryContains(uac.DialogManager().Active(), dialog.EventUpdateAccepted) {
		t.Error("UAC event log missing EventUpdateAccepted (2xx to UPDATE)")
	}
}

// TestWebexProfileSuppresses100rel asserts the codex-noted Cisco Local
// Gateway "rel1xx disable" semantic: webex profile forces
// Reliable100rel=false even if the user set it true, AND the rendered
// Supported header omits 100rel.
func TestWebexProfileSuppresses100rel(t *testing.T) {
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
	// User attempts to enable Reliable100rel; webex profile MUST
	// suppress it (matches Cisco Local Gateway trunk policy).
	if err := uac.Start(ctx, types.Participant{
		Name:           "UAC",
		Bind:           uacAddr,
		Transport:      "udp",
		Reliable100rel: true,
		CarrierProfile: "webex",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	uasHeaders := uas.LastReceivedHeaders()
	got := strings.ToLower(uasHeaders["Supported"])
	if strings.Contains(got, "100rel") {
		t.Errorf("webex profile must suppress Supported:100rel; got %q", got)
	}
	t.Logf("Webex-profile UAC sent Supported=%q (correctly omitted 100rel)", uasHeaders["Supported"])
}
