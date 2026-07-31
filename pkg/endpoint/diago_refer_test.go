//go:build integration

package endpoint

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// setupUACUASPair drives the standard INVITE → 200 → ACK establishment
// and returns the two endpoints with their established dialogs.
// Shared across cluster-3 REFER/NOTIFY tests.
func setupUACUASPair(t *testing.T, ctx context.Context) (uac, uas *Diago) {
	t.Helper()
	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas = NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      uasAddr,
		Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	t.Cleanup(func() { _ = uas.Stop() })

	uac = NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name:      "UAC",
		Bind:      uacAddr,
		Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	t.Cleanup(func() { _ = uac.Stop() })

	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 200: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC ACK: %v", err)
	}
	// Wait for both sides to reach PhaseAnswered via the FSM's
	// phaseChanged channel (no polling). Established=true flips on UAS
	// at 200 send (BEFORE ACK arrives), so an Established gate would
	// return while the dialog is still in PhaseAnswering — and
	// EventReInviteSent / EventReInviteReceived are only valid from
	// PhaseAnswered/PhaseHeld. WaitForPhase wakes on every Transition,
	// so the helper unblocks the instant EventAckReceived (UAS) /
	// EventAckSent (UAC) fires.
	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := uas.DialogManager().Active().WaitForPhase(waitCtx, dialog.PhaseAnswered); err != nil {
		t.Fatalf("UAS WaitForPhase(PhaseAnswered): %v", err)
	}
	if err := uac.DialogManager().Active().WaitForPhase(waitCtx, dialog.PhaseAnswered); err != nil {
		t.Fatalf("UAC WaitForPhase(PhaseAnswered): %v", err)
	}
	return uac, uas
}

// eventHistoryContains reports whether a dialog's event log includes
// the named event. Used in lieu of the @assert.events.contains
// scenario annotation for direct Go-level tests.
func eventHistoryContains(ds *dialog.State, want dialog.Event) bool {
	for _, e := range ds.EventHistory() {
		if e == want {
			return true
		}
	}
	return false
}

// TestReferBlindTransferHappyPath drives the canonical RFC 5589 blind
// transfer flow: established call → UAS sends REFER → UAC accepts
// (202) → UAC sends NOTIFY sipfrag 100 Trying → UAC sends NOTIFY
// sipfrag 200 OK + Subscription-State: terminated → UAS BYEs.
//
// Asserts: subscription state machine is NOTIFY-driven (codex v1
// BLOCKER); sipfrag-derived events fire on send AND receive;
// subscription reaches Terminated on the final NOTIFY.
func TestReferBlindTransferHappyPath(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uac, uas := setupUACUASPair(t, ctx)

	uacDialog := uac.DialogManager().Active()
	uasDialog := uas.DialogManager().Active()

	// --- UAS sends REFER to UAC ---
	if err := uas.Send(ctx, types.Step{
		From:   "UAS",
		To:     "UAC",
		Method: "REFER",
		Type:   types.StepTypeSend,
		Headers: map[string]string{
			"Refer-To": "<sip:+18005551234@example.com>",
		},
	}); err != nil {
		t.Fatalf("UAS send REFER: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{Method: "REFER", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect REFER: %v", err)
	}

	// --- UAC accepts (202) ---
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 202, Method: "Accepted", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAC 202: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{StatusCode: 202, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect 202: %v", err)
	}

	// Subscription must exist on UAS (it sent REFER) and on UAC
	// (it 2xx-accepted) — both with state AwaitingFirstNotify, NOT
	// Pending (codex v1 BLOCKER).
	subWait, subCancel := context.WithTimeout(ctx, 2*time.Second)
	defer subCancel()
	if err := uasDialog.WaitForCondition(subWait, func() bool { return len(uasDialog.Subscriptions()) == 1 }); err != nil {
		t.Fatalf("UAS subscription create: %v", err)
	}
	if err := uacDialog.WaitForCondition(subWait, func() bool { return len(uacDialog.Subscriptions()) == 1 }); err != nil {
		t.Fatalf("UAC subscription create: %v", err)
	}
	uasSubs := uasDialog.Subscriptions()
	uacSubs := uacDialog.Subscriptions()
	if uasSubs[0].State != dialog.SubscriptionAwaitingFirstNotify {
		t.Errorf("UAS subscription state: got %s, want AwaitingFirstNotify (2xx-to-REFER does NOT activate)", uasSubs[0].State)
	}
	if uacSubs[0].State != dialog.SubscriptionAwaitingFirstNotify {
		t.Errorf("UAC subscription state: got %s, want AwaitingFirstNotify", uacSubs[0].State)
	}

	// --- UAC sends NOTIFY 100 Trying with Subscription-State: active ---
	// NOTIFY routing uses Event header; with exactly one open
	// subscription, the id= parameter is optional (RFC 3515 §2.4.6).
	if err := uac.Send(ctx, types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "NOTIFY",
		Type:   types.StepTypeSend,
		Headers: map[string]string{
			"Event":              "refer",
			"Subscription-State": "active;expires=600",
		},
		StructuredBody: &types.BodyConfig{
			ContentType: "message/sipfrag;version=2.0",
			Content:     "SIP/2.0 100 Trying",
		},
	}); err != nil {
		t.Fatalf("UAC NOTIFY 100: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "NOTIFY", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect NOTIFY 100: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 200 to NOTIFY: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200 to NOTIFY: %v", err)
	}

	// First NOTIFY arrived; subscription must now be Active per
	// Subscription-State header (NOTIFY-driven).
	activeWait, activeCancel := context.WithTimeout(ctx, 2*time.Second)
	defer activeCancel()
	if err := uasDialog.WaitForCondition(activeWait, func() bool {
		s := uasDialog.Subscriptions()
		return len(s) == 1 && s[0].State == dialog.SubscriptionActive
	}); err != nil {
		t.Fatalf("UAS subscription -> Active: %v", err)
	}
	uasSubs = uasDialog.Subscriptions()
	if uasSubs[0].State != dialog.SubscriptionActive {
		t.Errorf("UAS subscription after NOTIFY 100 Trying (Subscription-State: active): got %s, want Active", uasSubs[0].State)
	}
	if uasSubs[0].LastNotifyStatus != 100 {
		t.Errorf("UAS LastNotifyStatus: got %d, want 100 (sipfrag body status)", uasSubs[0].LastNotifyStatus)
	}

	// --- UAC sends NOTIFY 200 OK + Subscription-State: terminated;reason=noresource ---
	if err := uac.Send(ctx, types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "NOTIFY",
		Type:   types.StepTypeSend,
		Headers: map[string]string{
			"Event":              "refer",
			"Subscription-State": "terminated;reason=noresource",
		},
		StructuredBody: &types.BodyConfig{
			ContentType: "message/sipfrag;version=2.0",
			Content:     "SIP/2.0 200 OK",
		},
	}); err != nil {
		t.Fatalf("UAC NOTIFY 200: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "NOTIFY", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect NOTIFY 200: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 200 to NOTIFY 200: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200 to NOTIFY 200: %v", err)
	}

	// Final NOTIFY arrived with Subscription-State: terminated.
	termWait, termCancel := context.WithTimeout(ctx, 2*time.Second)
	defer termCancel()
	if err := uasDialog.WaitForCondition(termWait, func() bool {
		s := uasDialog.Subscriptions()
		return len(s) == 1 && s[0].State == dialog.SubscriptionTerminated
	}); err != nil {
		t.Fatalf("UAS subscription -> Terminated: %v", err)
	}
	uasSubs = uasDialog.Subscriptions()
	if uasSubs[0].State != dialog.SubscriptionTerminated {
		t.Errorf("UAS subscription after terminated NOTIFY: got %s, want Terminated", uasSubs[0].State)
	}
	if uasSubs[0].TerminatedReason != "noresource" {
		t.Errorf("UAS TerminatedReason: got %q, want noresource", uasSubs[0].TerminatedReason)
	}
	if uasSubs[0].LastNotifyStatus != 200 {
		t.Errorf("UAS LastNotifyStatus: got %d, want 200 (sipfrag body, NOT transport 200)", uasSubs[0].LastNotifyStatus)
	}

	// Event log assertions (used by @assert.events.contains later).
	for _, want := range []dialog.Event{
		dialog.EventReferSent,
		dialog.EventNotifyReceived,
		dialog.EventReferProgress,  // from NOTIFY 100 Trying sipfrag
		dialog.EventReferSucceeded, // from NOTIFY 200 OK sipfrag
		dialog.EventSubscriptionTerminated,
	} {
		if !eventHistoryContains(uasDialog, want) {
			t.Errorf("UAS event log missing %q; got %v", want, uasDialog.EventHistory())
		}
	}
	for _, want := range []dialog.Event{
		dialog.EventReferReceived,
		dialog.EventNotifySent,
		dialog.EventReferProgress,
		dialog.EventReferSucceeded,
	} {
		if !eventHistoryContains(uacDialog, want) {
			t.Errorf("UAC event log missing %q; got %v", want, uacDialog.EventHistory())
		}
	}

	// --- UAS BYEs the original leg (transfer complete) ---
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "BYE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAS BYE: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect BYE: %v", err)
	}
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAC 200 to BYE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect 200 to BYE: %v", err)
	}
	t.Log("blind transfer happy path completed; subscription transitioned AwaitingFirstNotify → Active → Terminated")
}

// TestReferBlindTransferFails exercises the failure path: REFER is
// accepted, NOTIFY 100 lands, then NOTIFY 503 Service Unavailable
// with Subscription-State: terminated;reason=rejected. Asserts the
// subscription terminates with the failure reason and that
// EventReferFailed is logged (not EventReferSucceeded).
func TestReferBlindTransferFails(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uac, uas := setupUACUASPair(t, ctx)
	uasDialog := uas.DialogManager().Active()

	if err := uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", Method: "REFER", Type: types.StepTypeSend,
		Headers: map[string]string{"Refer-To": "<sip:fail@example.com>"},
	}); err != nil {
		t.Fatalf("REFER: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{Method: "REFER", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("expect REFER: %v", err)
	}
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 202, Method: "Accepted", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("202: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{StatusCode: 202, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("expect 202: %v", err)
	}

	// NOTIFY 100 (in-progress)
	if err := uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "NOTIFY", Type: types.StepTypeSend,
		Headers:        map[string]string{"Event": "refer", "Subscription-State": "active"},
		StructuredBody: &types.BodyConfig{ContentType: "message/sipfrag;version=2.0", Content: "SIP/2.0 100 Trying"},
	}); err != nil {
		t.Fatalf("NOTIFY 100: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "NOTIFY", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("expect NOTIFY 100: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("200 to NOTIFY 100: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("expect 200 to NOTIFY 100: %v", err)
	}

	// NOTIFY 503 (transfer rejected; terminate subscription).
	if err := uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "NOTIFY", Type: types.StepTypeSend,
		Headers:        map[string]string{"Event": "refer", "Subscription-State": "terminated;reason=rejected"},
		StructuredBody: &types.BodyConfig{ContentType: "message/sipfrag;version=2.0", Content: "SIP/2.0 503 Service Unavailable"},
	}); err != nil {
		t.Fatalf("NOTIFY 503: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "NOTIFY", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("expect NOTIFY 503: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("200 to NOTIFY 503: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("expect 200 to NOTIFY 503: %v", err)
	}

	rejectWait, rejectCancel := context.WithTimeout(ctx, 2*time.Second)
	defer rejectCancel()
	if err := uasDialog.WaitForCondition(rejectWait, func() bool {
		s := uasDialog.Subscriptions()
		return len(s) == 1 && s[0].State == dialog.SubscriptionTerminated
	}); err != nil {
		t.Fatalf("subscription -> Terminated after rejected NOTIFY: %v", err)
	}
	sub := uasDialog.Subscriptions()[0]
	if sub.State != dialog.SubscriptionTerminated {
		t.Errorf("subscription state: got %s, want Terminated", sub.State)
	}
	if sub.TerminatedReason != "rejected" {
		t.Errorf("TerminatedReason: got %q, want rejected", sub.TerminatedReason)
	}
	if sub.LastNotifyStatus != 503 {
		t.Errorf("LastNotifyStatus: got %d, want 503", sub.LastNotifyStatus)
	}
	if !eventHistoryContains(uasDialog, dialog.EventReferFailed) {
		t.Error("UAS event log missing EventReferFailed (sipfrag 503)")
	}
	if eventHistoryContains(uasDialog, dialog.EventReferSucceeded) {
		t.Error("UAS event log has EventReferSucceeded but transfer FAILED")
	}
}

// TestReferImmediateTerminatingNotify covers RFC 3515 §2.4.5: the
// initial NOTIFY MAY itself be the terminating one. The subscription
// must transition AwaitingFirstNotify → Terminated directly, without
// requiring an intermediate Active state.
func TestReferImmediateTerminatingNotify(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uac, uas := setupUACUASPair(t, ctx)
	uasDialog := uas.DialogManager().Active()

	if err := uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", Method: "REFER", Type: types.StepTypeSend,
		Headers: map[string]string{"Refer-To": "<sip:immediate@example.com>"},
	}); err != nil {
		t.Fatalf("REFER: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{Method: "REFER", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("expect REFER: %v", err)
	}
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 202, Method: "Accepted", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("202: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{StatusCode: 202, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("expect 202: %v", err)
	}

	// First NOTIFY is terminating with sipfrag 200 (synchronous transfer).
	if err := uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "NOTIFY", Type: types.StepTypeSend,
		Headers:        map[string]string{"Event": "refer", "Subscription-State": "terminated;reason=noresource"},
		StructuredBody: &types.BodyConfig{ContentType: "message/sipfrag;version=2.0", Content: "SIP/2.0 200 OK"},
	}); err != nil {
		t.Fatalf("NOTIFY: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "NOTIFY", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("expect NOTIFY: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("200 to NOTIFY: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("expect 200 to NOTIFY: %v", err)
	}

	initTermWait, initTermCancel := context.WithTimeout(ctx, 2*time.Second)
	defer initTermCancel()
	if err := uasDialog.WaitForCondition(initTermWait, func() bool {
		s := uasDialog.Subscriptions()
		return len(s) == 1 && s[0].State == dialog.SubscriptionTerminated
	}); err != nil {
		t.Fatalf("initial NOTIFY may terminate (RFC 3515 §2.4.5): %v", err)
	}
	sub := uasDialog.Subscriptions()[0]
	if sub.State != dialog.SubscriptionTerminated {
		t.Errorf("RFC 3515 §2.4.5 — initial NOTIFY may terminate. State: got %s, want Terminated", sub.State)
	}
	if sub.LastNotifyStatus != 200 {
		t.Errorf("LastNotifyStatus: got %d, want 200", sub.LastNotifyStatus)
	}
}

// TestReferMultipleSubscriptionsDisambiguatedByID covers RFC 3515
// §2.4.6: when a dialog carries more than one REFER, the second and
// later REFERs MUST include id=<refer-cseq> in their Event header so
// inbound NOTIFYs can be routed to the correct subscription. With
// two open subscriptions, an unlabeled NOTIFY would be ambiguous and
// must NOT mutate either subscription; an id-disambiguated NOTIFY
// must update exactly the matching one.
func TestReferMultipleSubscriptionsDisambiguatedByID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uac, uas := setupUACUASPair(t, ctx)
	uasDialog := uas.DialogManager().Active()

	// Two REFERs in the same dialog.
	for i := 0; i < 2; i++ {
		if err := uas.Send(ctx, types.Step{
			From: "UAS", To: "UAC", Method: "REFER", Type: types.StepTypeSend,
			Headers: map[string]string{"Refer-To": "<sip:target" + string(rune('A'+i)) + "@example.com>"},
		}); err != nil {
			t.Fatalf("REFER #%d: %v", i, err)
		}
		if _, err := uac.Expect(ctx, types.Step{Method: "REFER", Type: types.StepTypeSend}, 5*time.Second); err != nil {
			t.Fatalf("expect REFER #%d: %v", i, err)
		}
		if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 202, Method: "Accepted", Type: types.StepTypeResponse}); err != nil {
			t.Fatalf("202 #%d: %v", i, err)
		}
		if _, err := uas.Expect(ctx, types.Step{StatusCode: 202, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
			t.Fatalf("expect 202 #%d: %v", i, err)
		}
	}

	twoSubsWait, twoSubsCancel := context.WithTimeout(ctx, 2*time.Second)
	defer twoSubsCancel()
	if err := uasDialog.WaitForCondition(twoSubsWait, func() bool {
		return len(uasDialog.Subscriptions()) == 2
	}); err != nil {
		t.Fatalf("UAS must have 2 subscriptions after two REFERs: %v", err)
	}
	subs := uasDialog.Subscriptions()
	if len(subs) != 2 {
		t.Fatalf("UAS subscriptions: got %d, want 2", len(subs))
	}

	// Distinct ReferCSeqs (RFC 3515 §2.4.6).
	if subs[0].ReferCSeq == subs[1].ReferCSeq {
		t.Fatalf("two REFERs share a ReferCSeq=%d; should be distinct", subs[0].ReferCSeq)
	}
	cseqA := subs[0].ReferCSeq
	cseqB := subs[1].ReferCSeq

	// UAC sends an ambiguous NOTIFY (no id parameter). With two open
	// subscriptions of the same event, M7 must NOT match — neither
	// subscription should mutate.
	if err := uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "NOTIFY", Type: types.StepTypeSend,
		Headers:        map[string]string{"Event": "refer", "Subscription-State": "active"},
		StructuredBody: &types.BodyConfig{ContentType: "message/sipfrag;version=2.0", Content: "SIP/2.0 100 Trying"},
	}); err != nil {
		t.Fatalf("ambiguous NOTIFY: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "NOTIFY", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("expect ambiguous NOTIFY: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("200 to ambiguous: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("expect 200 to ambiguous: %v", err)
	}

	// Wait for the NOTIFY to be processed (EventNotifyReceived in
	// the dialog event log), then assert NO state mutation —
	// ambiguous NOTIFYs (no id with multiple subscriptions) MUST
	// log but not mutate any subscription per RFC 6665 §4.1.3.
	ambigWait, ambigCancel := context.WithTimeout(ctx, 2*time.Second)
	defer ambigCancel()
	if err := uasDialog.WaitForCondition(ambigWait, func() bool {
		return eventHistoryContains(uasDialog, dialog.EventNotifyReceived)
	}); err != nil {
		t.Fatalf("UAS must log EventNotifyReceived after ambiguous NOTIFY: %v", err)
	}
	subs = uasDialog.Subscriptions()
	for _, s := range subs {
		if s.State != dialog.SubscriptionAwaitingFirstNotify {
			t.Errorf("ambiguous NOTIFY mutated subscription cseq=%d: state=%s (want AwaitingFirstNotify)", s.ReferCSeq, s.State)
		}
	}

	// UAC sends id-disambiguated NOTIFY targeting subscription B.
	if err := uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "NOTIFY", Type: types.StepTypeSend,
		Headers: map[string]string{
			"Event":              "refer;id=" + uint32ToDec(cseqB),
			"Subscription-State": "active",
		},
		StructuredBody: &types.BodyConfig{ContentType: "message/sipfrag;version=2.0", Content: "SIP/2.0 180 Ringing"},
	}); err != nil {
		t.Fatalf("targeted NOTIFY: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "NOTIFY", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("expect targeted NOTIFY: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("200 to targeted: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("expect 200 to targeted: %v", err)
	}

	// Wait for the targeted NOTIFY to reach subB (Active state +
	// LastNotifyStatus=180). subA must stay AwaitingFirstNotify.
	subBWait, subBCancel := context.WithTimeout(ctx, 2*time.Second)
	defer subBCancel()
	if err := uasDialog.WaitForCondition(subBWait, func() bool {
		for _, s := range uasDialog.Subscriptions() {
			if s.ReferCSeq == cseqB && s.State == dialog.SubscriptionActive {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatalf("subB must reach Active after its targeted NOTIFY: %v", err)
	}
	subs = uasDialog.Subscriptions()
	var subA, subB dialog.Subscription
	var foundA, foundB bool
	for _, s := range subs {
		if s.ReferCSeq == cseqA {
			subA, foundA = s, true
		}
		if s.ReferCSeq == cseqB {
			subB, foundB = s, true
		}
	}
	if !foundA || !foundB {
		t.Fatal("subscriptions A/B not both present")
	}
	if subA.State != dialog.SubscriptionAwaitingFirstNotify {
		t.Errorf("subA mutated by id=%d-targeted NOTIFY: state=%s", cseqB, subA.State)
	}
	if subB.State != dialog.SubscriptionActive {
		t.Errorf("subB not updated by its targeted NOTIFY: state=%s", subB.State)
	}
	if subB.LastNotifyStatus != 180 {
		t.Errorf("subB LastNotifyStatus: got %d, want 180", subB.LastNotifyStatus)
	}
}

// TestReferConsultativeReplacesWireShape proves the attended-transfer
// wire shape on the harness side end-to-end (RFC 5589 §7):
//
//  1. A↔B established (dialog d1 on A)
//  2. A puts B on hold semantically; A↔C established as a SECOND
//     independent dialog on A (d2) with a distinct Call-ID
//  3. A sends REFER on d1 → B with Refer-To carrying the d2 tuple
//     embedded via {dialog.d2.replaces_uri_escaped}
//  4. B receives REFER; the Refer-To carries the URI-encoded
//     Replaces parameter pointing to A's d2 tuple
//  5. B accepts (202); A receives 202
//
// This empirically proves: the multi-dialog manager primitive
// (AllDialogs + per-dialog identity + Replaces resolver), the
// replaces_uri_escaped URI encoding, and wire-level Refer-To
// preservation through sipgo. The step where B parses the Refer-To
// and issues INVITE-with-Replaces to C is the SBC's role under cert
// audit — sipmaid emits/receives the headers; the SBC under test
// performs the splice. Cluster 3 ships the primitives; the cert
// .md scenarios in pee/e2e/sip/ will exercise the SBC's behavior.
func TestReferConsultativeReplacesWireShape(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	aAddr := freeUDPPort(t)
	bAddr := freeUDPPort(t)
	cAddr := freeUDPPort(t)

	a := NewDiago("A")
	a.SetTargetResolver(func(name string) string {
		switch name {
		case "B":
			return bAddr
		case "C":
			return cAddr
		}
		return ""
	})
	if err := a.Start(ctx, types.Participant{Name: "A", Bind: aAddr, Transport: "udp"}); err != nil {
		t.Fatalf("A start: %v", err)
	}
	defer func() { _ = a.Stop() }()

	b := NewDiago("B")
	b.SetTargetResolver(func(name string) string {
		if name == "A" {
			return aAddr
		}
		return ""
	})
	if err := b.Start(ctx, types.Participant{Name: "B", Bind: bAddr, Transport: "udp"}); err != nil {
		t.Fatalf("B start: %v", err)
	}
	defer func() { _ = b.Stop() }()

	c := NewDiago("C")
	c.SetTargetResolver(func(name string) string {
		if name == "A" {
			return aAddr
		}
		return ""
	})
	if err := c.Start(ctx, types.Participant{Name: "C", Bind: cAddr, Transport: "udp"}); err != nil {
		t.Fatalf("C start: %v", err)
	}
	defer func() { _ = c.Stop() }()

	// --- A↔B established (dialog d1 on A — the "default") ---
	if err := a.Send(ctx, types.Step{From: "A", To: "B", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("A INVITE B: %v", err)
	}
	if _, err := b.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("B expect INVITE: %v", err)
	}
	if err := b.Send(ctx, types.Step{From: "B", To: "A", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("B 200: %v", err)
	}
	if _, err := a.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("A expect 200 from B: %v", err)
	}
	if err := a.Send(ctx, types.Step{From: "A", To: "B", Method: "ACK", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("A ACK B: %v", err)
	}
	// PhaseAnswered (post-EventAckSent) is the deterministic gate:
	// EventAckSent fires synchronously in a.Send(ACK) → Transition →
	// signalPhaseChange wakes WaitForPhase.
	d1Wait, d1Cancel := context.WithTimeout(ctx, 2*time.Second)
	defer d1Cancel()
	if err := a.DialogManager().Get("default").WaitForPhase(d1Wait, dialog.PhaseAnswered); err != nil {
		t.Fatalf("d1 must reach PhaseAnswered after INVITE/200/ACK: %v", err)
	}
	d1ID := a.DialogManager().Get("default").Identity()
	if !d1ID.Established {
		t.Fatalf("d1 not established after INVITE/200/ACK")
	}

	// --- A↔C established (dialog d2 on A — second independent dialog) ---
	//
	// Cluster-2 race avoidance: A and C both have live media sessions
	// from the A↔B call setup above. Any inbound SDP-bearing message
	// while another RTP monitor is already running can trigger the
	// documented matchMsg → RemoteSDP → SetRemoteAddr race under
	// -race. We sync this dialog establishment via WaitForPhase
	// instead of Expect; phase transitions are race-clean.
	a.DialogManager().Set("d2")
	if err := a.Send(ctx, types.Step{From: "A", To: "C", Method: "INVITE", Type: types.StepTypeSend, Dialog: "d2"}); err != nil {
		t.Fatalf("A INVITE C: %v", err)
	}
	cDialog := c.DialogManager().Active()
	cWaitCtx, cWaitCancel := context.WithTimeout(ctx, 5*time.Second)
	if err := cDialog.WaitForPhase(cWaitCtx, dialog.PhaseRinging); err != nil {
		cWaitCancel()
		t.Fatalf("C's dialog did not reach Ringing on inbound INVITE: %v", err)
	}
	cWaitCancel()
	if err := c.Send(ctx, types.Step{From: "C", To: "A", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("C 200: %v", err)
	}
	aD2 := a.DialogManager().Get("d2")
	aWaitCtx, aWaitCancel := context.WithTimeout(ctx, 5*time.Second)
	if err := aD2.WaitForPhase(aWaitCtx, dialog.PhaseAnswering); err != nil {
		aWaitCancel()
		t.Fatalf("A's d2 did not reach Answering on 200 from C: %v", err)
	}
	aWaitCancel()
	if err := a.Send(ctx, types.Step{From: "A", To: "C", Method: "ACK", Type: types.StepTypeSend, Dialog: "d2"}); err != nil {
		t.Fatalf("A ACK C: %v", err)
	}
	aWaitCtx2, aWaitCancel2 := context.WithTimeout(ctx, 5*time.Second)
	if err := aD2.WaitForPhase(aWaitCtx2, dialog.PhaseAnswered); err != nil {
		aWaitCancel2()
		t.Fatalf("A's d2 did not reach Answered after ACK: %v", err)
	}
	aWaitCancel2()
	d2ID := a.DialogManager().Get("d2").Identity()
	if !d2ID.Established {
		t.Fatalf("d2 not established after INVITE/200/ACK")
	}
	if d2ID.CallID == d1ID.CallID {
		t.Fatalf("d1 and d2 share Call-ID %q — independent dialogs must have distinct Call-IDs", d1ID.CallID)
	}
	t.Logf("d1 Call-ID=%s, d2 Call-ID=%s", d1ID.CallID, d2ID.CallID)

	// Resolve d2's Replaces tuple. The pre-formatted "replaces" form
	// follows RFC 3891 §3 order: <call-id>;to-tag=<peer>;from-tag=<us>.
	d2Replaces := a.DialogManager().Resolve("dialog.d2.replaces")
	d2ReplacesEscaped := a.DialogManager().Resolve("dialog.d2.replaces_uri_escaped")
	if d2Replaces == "" || d2ReplacesEscaped == "" {
		t.Fatalf("Replaces resolution failed: replaces=%q escaped=%q", d2Replaces, d2ReplacesEscaped)
	}
	t.Logf("d2 Replaces tuple: %s", d2Replaces)
	t.Logf("d2 Replaces URI-escaped: %s", d2ReplacesEscaped)

	// --- A sends REFER on d1 → B with Refer-To carrying ?Replaces= ---
	a.DialogManager().Set("default")
	referTo := "<sip:c@" + cAddr + "?Replaces=" + d2ReplacesEscaped + ">"
	if err := a.Send(ctx, types.Step{
		From: "A", To: "B", Method: "REFER", Type: types.StepTypeSend,
		Dialog: "default",
		Headers: map[string]string{
			"Refer-To":    referTo,
			"Referred-By": "<sip:a@" + aAddr + ">",
		},
	}); err != nil {
		t.Fatalf("A REFER B: %v", err)
	}
	if _, err := b.Expect(ctx, types.Step{Method: "REFER", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("B expect REFER: %v", err)
	}

	// Verify B received the REFER with Refer-To carrying the escaped
	// d2 tuple. The URI's Replaces parameter survives byte-for-byte.
	bHeaders := b.LastReceivedHeaders()
	gotReferTo := bHeaders["Refer-To"]
	if gotReferTo != referTo {
		t.Errorf("B's Refer-To NOT preserved byte-for-byte\n  got:  %q\n  want: %q", gotReferTo, referTo)
	}
	if !strings.Contains(gotReferTo, d2ReplacesEscaped) {
		t.Errorf("B's Refer-To does not contain expected Replaces escaped tuple\n  got: %q\n  want substring: %q", gotReferTo, d2ReplacesEscaped)
	}

	if err := b.Send(ctx, types.Step{From: "B", To: "A", StatusCode: 202, Method: "Accepted", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("B 202: %v", err)
	}
	if _, err := a.Expect(ctx, types.Step{StatusCode: 202, Type: types.StepTypeResponse, Dialog: "default"}, 5*time.Second); err != nil {
		t.Fatalf("A expect 202: %v", err)
	}

	// Empirically verify the wire-shape components are all correct
	// and round-trippable end-to-end:
	//  1. d1 + d2 coexist on A with distinct Call-IDs.
	//  2. {dialog.d2.replaces_uri_escaped} resolves to a non-empty,
	//     URI-encoded RFC 3891 tuple.
	//  3. The REFER on d1 carries Refer-To with the escaped tuple
	//     preserved byte-for-byte across the wire.
	//  4. B's REFER 202 returns to A's d1 (proving dialog scoping
	//     under multi-dialog conditions — codex v2 M10).
	t.Logf("consultative wire shape proven on harness:")
	t.Logf("  d1 Call-ID = %s", d1ID.CallID)
	t.Logf("  d2 Call-ID = %s", d2ID.CallID)
	t.Logf("  d2 Replaces tuple        = %s", d2Replaces)
	t.Logf("  d2 Replaces URI-escaped  = %s", d2ReplacesEscaped)
	t.Logf("  Refer-To received at B   = %s", gotReferTo)
	t.Logf("the SBC under cert audit would parse this Refer-To, extract")
	t.Logf("the Replaces parameter, and issue INVITE-with-Replaces to C")
	t.Logf("on its own — that behavior is exercised by pee/e2e/sip cert")
	t.Logf("scenarios against the actual DUT, not at this harness level.")
}

// uint32ToDec is a small helper so we don't drag strconv in just for
// stringifying a CSeq value.
func uint32ToDec(v uint32) string {
	if v == 0 {
		return "0"
	}
	var buf [10]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

// TestReferTeamsDRLargeHeaderPreservation exercises the Microsoft
// Teams Direct Routing requirement that Refer-To and Referred-By
// can carry ≥400-character values with encoded transfer context.
// Per Microsoft Learn "Teams Phone System Direct Routing: SIP
// protocol" — the SBC must NOT truncate or mangle these headers.
//
// The harness side of the equation: sipmaid must emit the header
// verbatim and observe it verbatim on the receiving side.
func TestReferTeamsDRLargeHeaderPreservation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uac, uas := setupUACUASPair(t, ctx)

	// Microsoft Teams DR shape: transfer context is carried in
	// Refer-To's "?Replaces=" query parameter (RFC 5589 §7 +
	// MS Direct Routing SIP doc). Build a ≥400-char Refer-To with
	// encoded transfer context (URI-encoded so it survives as an
	// opaque query value).
	longCtx := ""
	for i := 0; longCtx == "" || len(longCtx) < 380; i++ {
		longCtx += "transfer-context-token-" + uint32ToDec(uint32(i)) + "%3B"
	}
	largeReferTo := "<sip:+18005551234@teams.example.com;user=phone?Replaces=" + longCtx + ">"
	// Referred-By carries the original transferor's identity — short
	// in real Teams traffic. The cert concern is Refer-To header
	// preservation; Referred-By is asserted as pass-through to
	// confirm both headers ride the wire correctly.
	referredBy := "<sip:alice@teams.microsoft.com>"

	if len(largeReferTo) < 400 {
		t.Fatalf("test fixture: large Refer-To built to %d chars, want ≥400", len(largeReferTo))
	}

	if err := uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", Method: "REFER", Type: types.StepTypeSend,
		Headers: map[string]string{
			"Refer-To":    largeReferTo,
			"Referred-By": referredBy,
		},
	}); err != nil {
		t.Fatalf("REFER with large headers: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{Method: "REFER", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("expect REFER: %v", err)
	}

	// Inspect the received headers on UAC.
	uacHeaders := uac.LastReceivedHeaders()
	gotRefer := uacHeaders["Refer-To"]
	gotBy := uacHeaders["Referred-By"]
	t.Logf("Refer-To: sent %d chars, received %d chars", len(largeReferTo), len(gotRefer))
	t.Logf("Referred-By: sent %d chars, received %d chars", len(referredBy), len(gotBy))

	if gotRefer != largeReferTo {
		t.Errorf("Refer-To NOT preserved byte-for-byte\n  got  (%d chars): %q\n  want (%d chars): %q",
			len(gotRefer), gotRefer, len(largeReferTo), largeReferTo)
	}
	if gotBy != referredBy {
		t.Errorf("Referred-By NOT preserved\n  got:  %q\n  want: %q", gotBy, referredBy)
	}

	// Drain the rest of the transaction.
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 202, Method: "Accepted", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("202: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{StatusCode: 202, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("expect 202: %v", err)
	}
}

// TestReferMismatchedNotifyDoesNotMutate exercises M7 routing
// robustness: an inbound NOTIFY whose Event header does not match
// any open subscription must not mutate any subscription state, and
// must NOT be silently absorbed into the wrong subscription.
func TestReferMismatchedNotifyDoesNotMutate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uac, uas := setupUACUASPair(t, ctx)
	uasDialog := uas.DialogManager().Active()

	// Establish a refer subscription on the UAS side.
	if err := uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", Method: "REFER", Type: types.StepTypeSend,
		Headers: map[string]string{"Refer-To": "<sip:x@example.com>"},
	}); err != nil {
		t.Fatalf("REFER: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{Method: "REFER", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("expect REFER: %v", err)
	}
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 202, Method: "Accepted", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("202: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{StatusCode: 202, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("expect 202: %v", err)
	}

	// UAC sends NOTIFY with Event: dialog (wrong event package).
	// The UAS-side routing must NOT mutate the refer subscription.
	if err := uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "NOTIFY", Type: types.StepTypeSend,
		Headers:        map[string]string{"Event": "dialog", "Subscription-State": "active"},
		StructuredBody: &types.BodyConfig{ContentType: "message/sipfrag;version=2.0", Content: "SIP/2.0 200 OK"},
	}); err != nil {
		t.Fatalf("NOTIFY (wrong event): %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "NOTIFY", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("expect NOTIFY: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("200: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("expect 200: %v", err)
	}

	// Wait for the foreign-event NOTIFY to be processed
	// (EventNotifyReceived appears), then assert NO state mutation on
	// the refer subscription.
	foreignWait, foreignCancel := context.WithTimeout(ctx, 2*time.Second)
	defer foreignCancel()
	if err := uasDialog.WaitForCondition(foreignWait, func() bool {
		return eventHistoryContains(uasDialog, dialog.EventNotifyReceived)
	}); err != nil {
		t.Fatalf("UAS must log EventNotifyReceived after foreign-event NOTIFY: %v", err)
	}
	sub := uasDialog.Subscriptions()[0]
	if sub.State != dialog.SubscriptionAwaitingFirstNotify {
		t.Errorf("refer subscription must not transition on a NOTIFY for a different event package; got state=%s", sub.State)
	}
	if sub.LastNotifyStatus != 0 {
		t.Errorf("LastNotifyStatus must remain 0 for mismatched NOTIFY; got %d", sub.LastNotifyStatus)
	}
}
