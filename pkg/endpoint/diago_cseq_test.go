//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// newResponseWithCSeq builds a bare *sip.Response with the supplied
// status code and CSeq method (e.g. "INVITE", "BYE"). Used to inject
// synthetic responses into Diago.incoming for CSeq-validation tests.
// The body and other headers are intentionally minimal — the tests
// here only care about status code and CSeq.
func newResponseWithCSeq(t *testing.T, statusCode int, cseqMethod string) *sip.Response {
	t.Helper()
	return newResponseWithHeaders(t, statusCode, cseqMethod, "")
}

// newResponseWithHeaders is the fuller builder used by parallel-
// dialog tests that need Call-ID matching too. callID == "" means
// no Call-ID header is attached.
func newResponseWithHeaders(t *testing.T, statusCode int, cseqMethod, callID string) *sip.Response {
	t.Helper()
	resp := sip.NewResponse(statusCode, "Test")
	cseq := sip.CSeqHeader{
		SeqNo:      1,
		MethodName: sip.RequestMethod(cseqMethod),
	}
	resp.AppendHeader(&cseq)
	if callID != "" {
		cid := sip.CallIDHeader(callID)
		resp.AppendHeader(&cid)
	}
	return resp
}

// pushResponse injects a synthetic response into the Diago endpoint's
// incoming channel, the same way the sipgo transport layer does
// during normal operation.
func pushResponse(t *testing.T, d *Diago, resp *sip.Response) {
	t.Helper()
	select {
	case d.currentCall.incoming <- incomingMsg{response: resp}:
	case <-time.After(time.Second):
		t.Fatalf("timed out pushing response into %q's incoming channel", d.name)
	}
}

// TestDiagoCSeqValidation drives the canonical bad-then-good
// sequence: a 200 OK with the wrong CSeq method arrives first, then
// the correct one. Expect must reject the first (stash it), accept
// the second.
func TestDiagoCSeqValidation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	d := NewDiago("UAC")
	// Bypass the full Start() path — these tests exercise matchMsg
	// + stash logic directly, no real socket needed.
	d.currentCall.incoming = make(chan incomingMsg, 16)

	step := types.Step{
		StatusCode:         200,
		Type:               types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE",
	}

	wrong := newResponseWithCSeq(t, 200, "BYE")
	right := newResponseWithCSeq(t, 200, "INVITE")
	pushResponse(t, d, wrong)
	pushResponse(t, d, right)

	got, err := d.Expect(ctx, step, 2*time.Second)
	if err != nil {
		t.Fatalf("Expect returned error: %v", err)
	}
	if got.StatusCode != 200 {
		t.Errorf("matched StatusCode=%d, want 200", got.StatusCode)
	}

	// Stash should now contain the wrong-CSeq response.
	d.mu.Lock()
	stashLen := len(d.currentCall.pendingMsgs)
	d.mu.Unlock()
	if stashLen != 1 {
		t.Errorf("after match, stash has %d entries, want 1 (the wrong-CSeq message)", stashLen)
	}
}

// TestDiagoCSeqStash exercises the stash-and-claim path explicitly:
// a 200/BYE arrives before its expectation; the INVITE expectation
// rejects+stashes it; the next BYE-expectation claims it from the
// stash without waiting on incoming.
func TestDiagoCSeqStash(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	d := NewDiago("UAC")
	d.currentCall.incoming = make(chan incomingMsg, 16)

	// Deliver in the WRONG order: 200/BYE first, then 200/INVITE.
	pushResponse(t, d, newResponseWithCSeq(t, 200, "BYE"))
	pushResponse(t, d, newResponseWithCSeq(t, 200, "INVITE"))

	// First expectation: 200 to INVITE. Should claim the second
	// message from the channel; the first lands in the stash.
	got, err := d.Expect(ctx, types.Step{
		StatusCode:         200,
		Type:               types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE",
	}, 2*time.Second)
	if err != nil {
		t.Fatalf("INVITE expect: %v", err)
	}
	if got.StatusCode != 200 {
		t.Fatalf("INVITE got StatusCode=%d, want 200", got.StatusCode)
	}

	// Second expectation: 200 to BYE. The earlier-stashed message
	// must now be claimed from the stash (no new wire activity).
	got, err = d.Expect(ctx, types.Step{
		StatusCode:         200,
		Type:               types.StepTypeResponse,
		ExpectedCSeqMethod: "BYE",
	}, 2*time.Second)
	if err != nil {
		t.Fatalf("BYE expect (from stash): %v", err)
	}
	if got.StatusCode != 200 {
		t.Errorf("BYE got StatusCode=%d, want 200", got.StatusCode)
	}

	d.mu.Lock()
	stashLen := len(d.currentCall.pendingMsgs)
	d.mu.Unlock()
	if stashLen != 0 {
		t.Errorf("stash not drained: %d entries remain", stashLen)
	}
}

// TestDiagoCSeqOverridePrecedence pins the resolution order:
// CSeqOverride=="skip" → no validation;
// CSeqOverride!="" → override beats inference;
// CSeqOverride=="" + ExpectedCSeqMethod!="" → inference;
// CSeqOverride=="" + ExpectedCSeqMethod=="" → no validation.
func TestDiagoCSeqOverridePrecedence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cases := []struct {
		name      string
		step      types.Step
		wireCSeq  string
		wantMatch bool
	}{
		{
			name:      "override skip accepts any CSeq",
			step:      types.Step{StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE", CSeqOverride: "skip"},
			wireCSeq:  "MESSAGE",
			wantMatch: true,
		},
		{
			name:      "override wins over inference",
			step:      types.Step{StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE", CSeqOverride: "BYE"},
			wireCSeq:  "BYE",
			wantMatch: true,
		},
		{
			name:      "override wins: wire matches inferred but not override -> reject",
			step:      types.Step{StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE", CSeqOverride: "BYE"},
			wireCSeq:  "INVITE",
			wantMatch: false,
		},
		{
			name:      "no override, inference accepts matching CSeq",
			step:      types.Step{StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"},
			wireCSeq:  "INVITE",
			wantMatch: true,
		},
		{
			name:      "no override, inference rejects mismatched CSeq",
			step:      types.Step{StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"},
			wireCSeq:  "BYE",
			wantMatch: false,
		},
		{
			name:      "no override, no inference, any CSeq accepted (orphan-response path)",
			step:      types.Step{StatusCode: 200, Type: types.StepTypeResponse},
			wireCSeq:  "BYE",
			wantMatch: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDiago("UAC")
			d.currentCall.incoming = make(chan incomingMsg, 4)
			pushResponse(t, d, newResponseWithCSeq(t, 200, tc.wireCSeq))

			got, err := d.Expect(ctx, tc.step, 500*time.Millisecond)
			if tc.wantMatch {
				if err != nil {
					t.Errorf("expected match, got error: %v", err)
				}
				if got.StatusCode != 200 {
					t.Errorf("matched but StatusCode=%d, want 200", got.StatusCode)
				}
			} else {
				if err == nil {
					t.Errorf("expected timeout (no match), got: %+v", got)
				}
			}
		})
	}
}

// TestDiagoCSeqParallelDialogsByCallID pins the wire-level dialog
// scoping: when two named dialogs on the same endpoint both have a
// "200 OK to INVITE" outstanding, matchMsg must use Call-ID to
// distinguish which expectation each wire response belongs to.
// Without this check, dialog A's response could satisfy dialog B's
// expectation (or vice versa) because StatusCode+CSeq are identical.
func TestDiagoCSeqParallelDialogsByCallID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	d := NewDiago("UAC")
	d.currentCall.incoming = make(chan incomingMsg, 8)
	d.currentCall.dialogs = dialog.NewManager()

	// Two named dialogs with distinct Call-IDs.
	d.currentCall.dialogs.Set("callA")
	dialogA := d.currentCall.dialogs.Active()
	d.currentCall.dialogs.Set("callB")
	dialogB := d.currentCall.dialogs.Active()

	// Inject responses into the channel in REVERSE order: B first,
	// then A. Without Call-ID scoping, a "first-fit" matcher would
	// claim B for the first expectation. With Call-ID scoping on a
	// step.Dialog="callA" expectation, B is stashed and A is
	// claimed.
	pushResponse(t, d, newResponseWithHeaders(t, 200, "INVITE", dialogB.CallID))
	pushResponse(t, d, newResponseWithHeaders(t, 200, "INVITE", dialogA.CallID))

	// Expect callA's response. step.Dialog="callA" enforces Call-ID
	// match — Diago must walk past B (stash it) and accept A.
	gotA, err := d.Expect(ctx, types.Step{
		StatusCode:         200,
		Type:               types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE",
		Dialog:             "callA",
	}, 2*time.Second)
	if err != nil {
		t.Fatalf("expect on callA: %v", err)
	}
	if gotA.StatusCode != 200 {
		t.Fatalf("callA got StatusCode=%d, want 200", gotA.StatusCode)
	}

	// The B response should now be in the stash. Expect on callB
	// must claim it — exercising the stash claim path with Call-ID
	// matching.
	d.mu.Lock()
	stashLen := len(d.currentCall.pendingMsgs)
	d.mu.Unlock()
	if stashLen != 1 {
		t.Fatalf("after callA match, stash has %d entries, want 1 (callB's response)", stashLen)
	}

	gotB, err := d.Expect(ctx, types.Step{
		StatusCode:         200,
		Type:               types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE",
		Dialog:             "callB",
	}, 2*time.Second)
	if err != nil {
		t.Fatalf("expect on callB: %v", err)
	}
	if gotB.StatusCode != 200 {
		t.Errorf("callB got StatusCode=%d, want 200", gotB.StatusCode)
	}
}

// TestDiagoCSeqRejectIsSideEffectFree pins the matchMsg ordering
// requirement: a wrong-CSeq response that is otherwise valid (status
// code matches) must not mutate LastReceivedHeaders or
// NegotiatedSDP. This is the "no state mutation has occurred on
// reject" property called out in the plan.
func TestDiagoCSeqRejectIsSideEffectFree(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	d := NewDiago("UAC")
	d.currentCall.incoming = make(chan incomingMsg, 4)

	// Inject a 200 with the wrong CSeq.
	pushResponse(t, d, newResponseWithCSeq(t, 200, "BYE"))

	step := types.Step{
		StatusCode:         200,
		Type:               types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE",
	}
	_, err := d.Expect(ctx, step, 300*time.Millisecond)
	if err == nil {
		t.Fatalf("expected timeout (wrong CSeq should not match)")
	}

	// Verify no side effects mutated.
	if hdrs := d.LastReceivedHeaders(); len(hdrs) != 0 {
		t.Errorf("LastReceivedHeaders mutated after reject: %v", hdrs)
	}
	if body := d.NegotiatedSDP(); len(body) != 0 {
		t.Errorf("NegotiatedSDP mutated after reject: %d bytes", len(body))
	}

	// The rejected message should be in the stash though.
	d.mu.Lock()
	stashLen := len(d.currentCall.pendingMsgs)
	d.mu.Unlock()
	if stashLen != 1 {
		t.Errorf("stash length = %d, want 1 (rejected message preserved)", stashLen)
	}
}
