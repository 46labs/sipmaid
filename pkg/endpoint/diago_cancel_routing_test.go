//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestDiagoCancelRoutingAcrossCurrentCall pins the shared-endpoint CANCEL
// attribution fix. Endpoints are reused across scenarios, so d.currentCall
// advances to a new call while an earlier INVITE's server transaction — and its
// OnCancel hook — is still live. A CANCEL for that earlier INVITE must be logged
// against the call that owns the INVITE (captured at receipt), NOT through
// resolveInboundCall's currentCall fallback. Otherwise it lands in the message
// audit of whatever scenario is now current — the cross-scenario false positive
// that showed up as "unexpected inbound CANCEL" on the stage cert suite.
func TestDiagoCancelRoutingAcrossCurrentCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS-cancelroute")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-cancelroute" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{Name: "UAS-cancelroute", Bind: uasAddr, Transport: "udp"}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC-cancelroute")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-cancelroute" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{Name: "UAC-cancelroute", Bind: uacAddr, Transport: "udp"}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// c1 receives the INVITE. In the 1:1 functional path a UAS inbound INVITE is
	// not registered by Call-ID, so a later CANCEL misses callByID and takes the
	// currentCall fallback — the path this guards.
	c1 := uas.currentCall

	// UAC sends INVITE and leaves it outstanding (UAS does not answer). UAS
	// routes it to c1 and registers the OnCancel hook capturing c1.
	if err := uac.Send(ctx, types.Step{From: "UAC-cancelroute", To: "UAS-cancelroute", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	originDialog := c1.dialogs.Active()

	// Simulate prior-scenario cleanup: the INVITE registered c1 in the call
	// registry (capture path), and Session.Stop removes it (removeCall) while
	// sipgo's INVITE server transaction — and its OnCancel hook — is still live.
	// Dropping c1's registry key is what makes a later CANCEL miss callByID and
	// fall through to currentCall; without it the bug cannot surface.
	var wireCallID string
	uas.callsMu.Lock()
	for k, v := range uas.calls {
		if v == c1 {
			wireCallID = k
		}
	}
	uas.callsMu.Unlock()
	if wireCallID == "" {
		t.Fatal("c1 was not registered by Call-ID; the capture/registration path changed — update this test")
	}
	uas.removeCall(wireCallID)

	// The endpoint is reused by a new scenario: currentCall advances to c2.
	c2 := uas.initCall("scenario2", false)
	uas.callsMu.Lock()
	uas.currentCall = c2
	uas.callsMu.Unlock()

	// UAC cancels the outstanding INVITE. sipgo matches it to c1's INVITE server
	// transaction and fires c1's OnCancel hook.
	if err := uac.Send(ctx, types.Step{From: "UAC-cancelroute", To: "UAS-cancelroute", Method: "CANCEL", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC CANCEL: %v", err)
	}

	// EventCancelReceived drives the INVITE's originating dialog to
	// PhaseCancelling using the dialog captured at INVITE receipt — so this
	// fires in both the fixed and the buggy code and is a fix-independent sync
	// point for the CANCEL having been observed.
	waitCtx, waitCancel := context.WithTimeout(ctx, 3*time.Second)
	defer waitCancel()
	if err := originDialog.WaitForPhase(waitCtx, dialog.PhaseCancelling); err != nil {
		t.Fatalf("c1 dialog WaitForPhase(Cancelling): %v", err)
	}

	if !callLoggedMethod(c1, "CANCEL") {
		t.Errorf("CANCEL not logged to the INVITE's owning call c1: log=%v", callMethods(c1))
	}
	if callLoggedMethod(c2, "CANCEL") {
		t.Errorf("CANCEL misrouted to current call c2 (shared-endpoint bug): log=%v", callMethods(c2))
	}

	// The capture path must stay with c1 too: the CANCEL's captureLastReceived
	// must not re-bind the stale Call-ID onto c2, or a following non-2xx ACK for
	// that Call-ID would leak into the current scenario as well.
	if got, ok := uas.callByID(wireCallID); ok && got == c2 {
		t.Errorf("stale Call-ID re-registered onto current call c2 by the CANCEL capture path")
	}
}

func callLoggedMethod(c *call, method string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, m := range c.msgLog {
		if m.Method == method {
			return true
		}
	}
	return false
}

func callMethods(c *call) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.msgLog))
	for _, m := range c.msgLog {
		out = append(out, m.Direction+":"+m.Method)
	}
	return out
}
