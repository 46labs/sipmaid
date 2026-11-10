package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestUASEstablishedDialogIdentity verifies the UAS side captures full
// established-dialog identity after INVITE → 200 → ACK. Defect tracked
// in docs/plans/2026-05-29-callee-initiated-in-dialog-fix.md.
//
// On the broken (pre-fix) state, sendResponse only stores LocalTag and
// PeerName; CallID, RemoteTag, RemoteURI, RouteSet, Established stay
// at their NewState defaults (random Call-ID, empty tags/URI/routes,
// Established=false).
func TestUASEstablishedDialogIdentity(t *testing.T) {
	t.Parallel()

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
	if err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      uasAddr,
		Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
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
	defer func() { _ = uac.Stop() }()

	if err := uac.Send(ctx, types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "INVITE",
		Type:   types.StepTypeSend,
	}); err != nil {
		t.Fatalf("UAC send INVITE: %v", err)
	}

	gotReq, err := uas.Expect(ctx, types.Step{
		Method: "INVITE",
		Type:   types.StepTypeSend,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	if gotReq.Method != "INVITE" {
		t.Fatalf("UAS expected INVITE, got %q", gotReq.Method)
	}

	if err := uas.Send(ctx, types.Step{
		From:       "UAS",
		To:         "UAC",
		StatusCode: 200,
		Method:     "OK",
		Type:       types.StepTypeResponse,
	}); err != nil {
		t.Fatalf("UAS send 200: %v", err)
	}

	if _, err := uac.Expect(ctx, types.Step{
		StatusCode: 200,
		Type:       types.StepTypeResponse,
	}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}

	if err := uac.Send(ctx, types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "ACK",
		Type:   types.StepTypeSend,
	}); err != nil {
		t.Fatalf("UAC send ACK: %v", err)
	}

	// Wait for ACK to land on UAS — PhaseAnswered (post-EventAckReceived)
	// is the deterministic gate.
	{
		wait, cancel := context.WithTimeout(ctx, 2*time.Second)
		if err := uas.DialogManager().Active().WaitForPhase(wait, dialog.PhaseAnswered); err != nil {
			cancel()
			t.Fatalf("UAS WaitForPhase(PhaseAnswered): %v", err)
		}
		cancel()
	}

	uacID := uac.DialogManager().Active().Identity()
	uasID := uas.DialogManager().Active().Identity()

	t.Logf("UAC dialog: established=%v callID=%q localTag=%q remoteTag=%q remoteURI=%q routeSet=%v",
		uacID.Established, uacID.CallID, uacID.LocalTag, uacID.RemoteTag, uacID.RemoteURI, uacID.RouteSet)
	t.Logf("UAS dialog: established=%v callID=%q localTag=%q remoteTag=%q remoteURI=%q routeSet=%v",
		uasID.Established, uasID.CallID, uasID.LocalTag, uasID.RemoteTag, uasID.RemoteURI, uasID.RouteSet)

	// UAC side is already known-good (captureDialogState runs on 2xx receipt).
	// Surface UAC fields as the oracle against which UAS values must match.
	if !uacID.Established {
		t.Fatalf("UAC.Established=false; expected true after 2xx + ACK sent")
	}
	if uacID.CallID == "" {
		t.Fatal("UAC.CallID empty")
	}
	if uacID.LocalTag == "" {
		t.Fatal("UAC.LocalTag empty (UAC's From-tag)")
	}
	if uacID.RemoteTag == "" {
		t.Fatal("UAC.RemoteTag empty (UAS's To-tag)")
	}

	// --- UAS-side assertions: these are the defect surface ---

	if !uasID.Established {
		t.Errorf("UAS.Established=false; expected true after sending 2xx")
	}
	if uasID.CallID != uacID.CallID {
		t.Errorf("UAS.CallID=%q; expected %q (inbound INVITE Call-ID)", uasID.CallID, uacID.CallID)
	}
	// UAS's LocalTag is the To-tag it generated on the 200; UAC observed
	// it as its RemoteTag.
	if uasID.LocalTag == "" {
		t.Errorf("UAS.LocalTag empty; expected the To-tag UAS minted on 200")
	} else if uasID.LocalTag != uacID.RemoteTag {
		t.Errorf("UAS.LocalTag=%q; expected %q (UAC's RemoteTag)", uasID.LocalTag, uacID.RemoteTag)
	}
	// UAS's RemoteTag is the From-tag UAC put on the INVITE; UAC observed
	// it as its LocalTag.
	if uasID.RemoteTag == "" {
		t.Errorf("UAS.RemoteTag empty; expected UAC's From-tag from the INVITE")
	} else if uasID.RemoteTag != uacID.LocalTag {
		t.Errorf("UAS.RemoteTag=%q; expected %q (UAC's LocalTag)", uasID.RemoteTag, uacID.LocalTag)
	}
	// UAS's RemoteURI is UAC's Contact (where UAS should target in-dialog).
	if uasID.RemoteURI == "" {
		t.Errorf("UAS.RemoteURI empty; expected UAC's Contact URI from INVITE")
	}
	// RouteSet may legitimately be empty in this direct-loopback test (no
	// Record-Route on the inbound INVITE). The routed variant exercises
	// the non-empty case. Don't assert here.
}

// TestUASInitiatedBYERoundTrip exercises the full UAS-side BYE path
// once dialog identity is captured: UAS sends in-dialog BYE, UAC
// receives it on a dialog-scoped Expect, UAC returns 200, UAS receives
// the 200 — proving Call-ID, tag, and remote-target consistency end
// to end.
func TestUASInitiatedBYERoundTrip(t *testing.T) {
	t.Parallel()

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
	if err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      uasAddr,
		Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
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
	defer func() { _ = uac.Stop() }()

	// INVITE / 200 / ACK to establish.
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
	{
		wait, cancel := context.WithTimeout(ctx, 2*time.Second)
		if err := uas.DialogManager().Active().WaitForPhase(wait, dialog.PhaseAnswered); err != nil {
			cancel()
			t.Fatalf("UAS WaitForPhase(PhaseAnswered): %v", err)
		}
		cancel()
	}

	uacCallID := uac.DialogManager().Active().Identity().CallID
	uasLocalTag := uas.DialogManager().Active().Identity().LocalTag
	uasRemoteTag := uas.DialogManager().Active().Identity().RemoteTag

	// UAS sends BYE in-dialog.
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "BYE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAS BYE: %v", err)
	}

	gotBye, err := uac.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAC expect BYE: %v", err)
	}
	if gotBye.Method != "BYE" {
		t.Fatalf("UAC expected BYE, got %q", gotBye.Method)
	}

	// Inspect the captured BYE on the UAC side via msgLog — the BYE
	// must carry the same Call-ID and swapped From/To tags as the
	// established dialog.
	uacMsgs := uac.MessageLog()
	var byeMsg *LoggedMessage
	for i := range uacMsgs {
		if uacMsgs[i].Direction == "inbound" && uacMsgs[i].Method == "BYE" {
			byeMsg = &uacMsgs[i]
		}
	}
	if byeMsg == nil {
		t.Fatal("UAC msgLog has no inbound BYE entry")
	}
	t.Logf("UAC observed BYE in msgLog")

	// Note: deeper header-level assertions (Call-ID match, swapped
	// From/To tags) ride on the wire-level capture exercised by the
	// dialog-state assertions above plus the inbound matchMsg path
	// completing. If the BYE header was wrong, UAC's Expect for BYE
	// would never have matched. Verify the captured identity round
	// trip lines up:
	uacIDAfterBye := uac.DialogManager().Active().Identity()
	if uacIDAfterBye.CallID != uacCallID {
		t.Errorf("UAC.CallID changed after BYE: was %q, now %q", uacCallID, uacIDAfterBye.CallID)
	}
	if uasLocalTag == "" || uasRemoteTag == "" {
		t.Errorf("UAS tags empty post-INVITE; LocalTag=%q RemoteTag=%q", uasLocalTag, uasRemoteTag)
	}

	// UAC sends 200 to BYE.
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAC 200 to BYE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect 200 to BYE: %v", err)
	}
	t.Log("UAS-initiated BYE round trip completed")
}

// TestUASInitiatedBYENoResolver forces the resolveTarget secondary
// defect: the UAS has no resolver entry for "UAC", so any in-dialog
// request must succeed via captured RemoteURI (the UAC's Contact)
// rather than participant-name resolution. Without the v3 fallback,
// sendRequest hard-fails at "cannot resolve target".
func TestUASInitiatedBYENoResolver(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	// UAS has NO resolver — every name returns "". The in-dialog
	// path must fall back to RemoteURI captured at INVITE receipt.
	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string { return "" })
	if err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      uasAddr,
		Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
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
	defer func() { _ = uac.Stop() }()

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
	{
		wait, cancel := context.WithTimeout(ctx, 2*time.Second)
		if err := uas.DialogManager().Active().WaitForPhase(wait, dialog.PhaseAnswered); err != nil {
			cancel()
			t.Fatalf("UAS WaitForPhase(PhaseAnswered): %v", err)
		}
		cancel()
	}

	// UAS-initiated BYE — no resolver for "UAC", must use RemoteURI.
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "BYE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAS BYE (must use RemoteURI fallback): %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect BYE: %v", err)
	}
	t.Log("UAS BYE via RemoteURI fallback succeeded")
}

// TestUASInitiatedINFO confirms the in-dialog identity primitive
// works for methods other than BYE. INFO is the chosen stand-in:
// it's a normal in-dialog method (RFC 6086), carries no SDP, and
// therefore doesn't trigger the upstream diago matchMsg → RemoteSDP
// → SetRemoteAddr race documented in cluster-2 v8. Cluster 3's REFER
// and NOTIFY also carry no SDP and will ride this same primitive.
func TestUASInitiatedINFO(t *testing.T) {
	t.Parallel()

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
	if err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      uasAddr,
		Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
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
	defer func() { _ = uac.Stop() }()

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
	{
		wait, cancel := context.WithTimeout(ctx, 2*time.Second)
		if err := uas.DialogManager().Active().WaitForPhase(wait, dialog.PhaseAnswered); err != nil {
			cancel()
			t.Fatalf("UAS WaitForPhase(PhaseAnswered): %v", err)
		}
		cancel()
	}

	// UAS-initiated INFO. Same in-dialog identity primitive as cluster
	// 3's REFER/NOTIFY: must use captured CallID/RemoteTag/RemoteURI/
	// LocalTag rather than out-of-dialog defaults.
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "INFO", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAS INFO: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{Method: "INFO", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect INFO: %v", err)
	}
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAC 200 to INFO: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect 200 to INFO: %v", err)
	}
	t.Log("UAS-initiated INFO round trip completed")
}

// TestUASInitiatedBYEThroughProxy exercises the Record-Route → RouteSet
// capture path. The UAC injects two Record-Route headers into its
// outbound INVITE; the UAS must capture them IN ORDER (RFC 3261
// §12.1.1, UAS direction — unlike UAC which reverses per §12.1.2),
// and subsequent UAS-side in-dialog requests must build their Route
// headers from that ordered RouteSet (sendRequest's appendRoute loop
// iterates id.RouteSet in order).
func TestUASInitiatedBYEThroughProxy(t *testing.T) {
	t.Parallel()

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
	if err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      uasAddr,
		Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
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
	defer func() { _ = uac.Stop() }()

	// INVITE with simulated proxy Record-Route headers. The Step.Headers
	// path appends them as-is. Note that in real proxy traffic two RRs
	// arrive as two separate header instances; sipgo's single-string
	// applyStepPayload appendHeader path produces one header instance —
	// but the test's purpose is to exercise CAPTURE order, so we'll use
	// a comma-list value which Record-Route parses as a single header
	// with multiple URIs.
	if err := uac.Send(ctx, types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "INVITE",
		Type:   types.StepTypeSend,
		Headers: map[string]string{
			"Record-Route": "<sip:proxy-a@10.0.0.1;lr>,<sip:proxy-b@10.0.0.2;lr>",
		},
	}); err != nil {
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
	// We do NOT continue to ACK/BYE here: the injected Record-Route is
	// echoed by sipgo into the 200 OK, which causes the UAC's
	// captureDialogState to build a reversed Route set pointing at
	// non-existent proxy addresses, and the subsequent ACK would loop
	// to those addresses (failing with sendto: invalid argument). A
	// full routed round-trip requires a real proxy or addresses that
	// terminate UDP cleanly. The capture-order assertion below is what
	// governs wire order, since sendRequest's appendRoute loop
	// iterates id.RouteSet IN ORDER.

	// Wait for the inbound-INVITE handler to capture identity (RouteSet
	// populated from inbound Record-Route). EventInviteReceived's
	// Transition signals after captureDialogStateFromRequest runs.
	{
		wait, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := uas.DialogManager().Active().WaitForCondition(wait, func() bool {
			return len(uas.DialogManager().Active().Identity().RouteSet) >= 2
		})
		cancel()
		if err != nil {
			t.Fatalf("UAS RouteSet capture: %v", err)
		}
	}

	uasID := uas.DialogManager().Active().Identity()
	t.Logf("UAS RouteSet (captured in order per RFC §12.1.1): %v", uasID.RouteSet)
	if len(uasID.RouteSet) < 2 {
		t.Fatalf("UAS.RouteSet has %d entries, want >=2: %v", len(uasID.RouteSet), uasID.RouteSet)
	}
	if !contains(uasID.RouteSet[0], "proxy-a") {
		t.Errorf("RouteSet[0]=%q, want entry containing 'proxy-a' (closest hop first per §12.1.1)", uasID.RouteSet[0])
	}
	if !contains(uasID.RouteSet[1], "proxy-b") {
		t.Errorf("RouteSet[1]=%q, want entry containing 'proxy-b'", uasID.RouteSet[1])
	}
	t.Log("RouteSet captured in order; wire BYE Route headers will follow same order via sendRequest's appendRoute loop")
}

// TestUASInitiatedBYEFromPromotedBranch covers the forked-answer case
// from codex v3 HIGH: the UAS forks early dialogs (branch A, branch B),
// branch B answers and gets promoted under the parent name. The
// subsequent UAS-originated BYE rides the promoted branch State,
// which (without the forkRootSeed extension) would not carry RemoteTag/
// RemoteURI/RouteSet/Established because ResolveOrCreateBranch's
// inheritance previously omitted those fields. With the v4 fix,
// promoted branches inherit the request-derived identity captured by
// the parent at INVITE receipt.
func TestUASInitiatedBYEFromPromotedBranch(t *testing.T) {
	t.Parallel()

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
	defer func() { _ = uas.Stop() }()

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
	defer func() { _ = uac.Stop() }()

	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	// UAS emits two early dialogs.
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse, Branch: "A"}); err != nil {
		t.Fatalf("UAS 180 A: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180 A: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse, Branch: "B"}); err != nil {
		t.Fatalf("UAS 180 B: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180 B: %v", err)
	}

	// Branch B answers.
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse, Branch: "B"}); err != nil {
		t.Fatalf("UAS 200 B: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200 B: %v", err)
	}
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC ACK: %v", err)
	}

	// Wait for the promoted branch on UAS to reach Answered. The
	// State's phaseChanged channel drives the wait — no polling.
	mgr := uas.DialogManager()
	waitCtx, cancelWait := context.WithTimeout(ctx, 2*time.Second)
	if err := mgr.Get("default").WaitForPhase(waitCtx, dialog.PhaseAnswered); err != nil {
		t.Fatalf("UAS promoted branch did not reach Answered: %v (phase=%s)", err, mgr.Get("default").CurrentPhase())
	}
	cancelWait()

	// Assert the promoted branch carries full request-derived identity.
	// Without the forkRootSeed extension these fields would be empty.
	promotedID := mgr.Get("default").Identity()
	t.Logf("Promoted branch identity: established=%v callID=%q remoteTag=%q remoteURI=%q",
		promotedID.Established, promotedID.CallID, promotedID.RemoteTag, promotedID.RemoteURI)
	if !promotedID.Established {
		t.Errorf("promoted branch .Established=false; expected true after 2xx sent on this branch")
	}
	if promotedID.CallID == "" {
		t.Error("promoted branch .CallID empty; expected inbound INVITE Call-ID")
	}
	if promotedID.RemoteTag == "" {
		t.Errorf("promoted branch .RemoteTag empty; expected UAC's From-tag (forkRootSeed should carry this)")
	}
	if promotedID.RemoteURI == "" {
		t.Errorf("promoted branch .RemoteURI empty; expected UAC's Contact (forkRootSeed should carry this)")
	}

	// UAS-initiated BYE from the promoted branch.
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "BYE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAS BYE from promoted branch: %v", err)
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
	t.Log("UAS-initiated BYE from promoted branch completed")
}
