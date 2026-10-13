//go:build integration

package endpoint

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestDiagoInDialogRequestRoutesByCallID pins in-dialog request routing to
// the dialog the request belongs to, not the scenario's active dialog. A
// transfer scenario moves to its second dialog while the peer can still send
// NOTIFYs on the first; the 200 must echo the first dialog's To-tag, or the
// peer never matches it to its NOTIFY and retransmits.
func TestDiagoInDialogRequestRoutesByCallID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS-indlg")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-indlg" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{Name: "UAS-indlg", Bind: uasAddr, Transport: "udp"}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC-indlg")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-indlg" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{Name: "UAC-indlg", Bind: uacAddr, Transport: "udp"}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	if err := uac.Send(ctx, types.Step{From: "UAC-indlg", To: "UAS-indlg", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS-indlg", To: "UAC-indlg", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 200: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 3*time.Second); err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}
	if err := uac.Send(ctx, types.Step{From: "UAC-indlg", To: "UAS-indlg", Method: "ACK", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("ACK: %v", err)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 3*time.Second)
	defer waitCancel()
	original := uas.DialogManager().Get("default")
	if err := original.WaitForPhase(waitCtx, dialog.PhaseAnswered); err != nil {
		t.Fatalf("default dialog WaitForPhase(Answered): %v", err)
	}
	originalTag := original.Identity().LocalTag

	// The scenario moves on to its next dialog; the peer then sends an
	// in-dialog request on the first.
	uas.SetDialog("transfer")
	if err := uac.Send(ctx, types.Step{From: "UAC-indlg", To: "UAS-indlg", Method: "NOTIFY", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("NOTIFY: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "NOTIFY", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect NOTIFY: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS-indlg", To: "UAC-indlg", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 200 to NOTIFY: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 3*time.Second); err != nil {
		t.Fatalf("UAC expect 200 to NOTIFY: %v", err)
	}

	to := uac.LastReceivedHeaders()["To"]
	if !strings.Contains(to, "tag="+originalTag) {
		t.Errorf("200 to NOTIFY To = %q, want the default dialog's tag %q", to, originalTag)
	}
	if !slices.Contains(original.EventHistory(), dialog.EventNotifyReceived) {
		t.Errorf("NOTIFY not recorded on the default dialog: %v", original.EventHistory())
	}
	if slices.Contains(uas.DialogManager().Get("transfer").EventHistory(), dialog.EventNotifyReceived) {
		t.Errorf("NOTIFY recorded on the active transfer dialog")
	}
}
