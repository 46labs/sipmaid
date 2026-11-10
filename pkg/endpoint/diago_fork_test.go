package endpoint

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/require"
)

// TestDiagoForkEmitTwoEarlyDialogsOneAnswers exercises the emit side:
// a UAS responds to one INVITE with two early dialogs (distinct To-tags
// via @branch A / @branch B), then branch B answers. The UAC ACKs the
// answered branch. Verifies: distinct per-branch To-tags were minted;
// the answered branch is promoted under the parent name and reaches
// Answered via an ACK routed by To-tag (B5 + B6).
func TestDiagoForkEmitTwoEarlyDialogsOneAnswers(t *testing.T) {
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

	// UAC → INVITE
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	// UAS → 180 on branch A
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse, Branch: "A"}); err != nil {
		t.Fatalf("UAS 180 A: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180 A: %v", err)
	}

	// UAS → 180 on branch B
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse, Branch: "B"}); err != nil {
		t.Fatalf("UAS 180 B: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180 B: %v", err)
	}

	// UAS → 200 on branch B (B answers)
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse, Branch: "B"}); err != nil {
		t.Fatalf("UAS 200 B: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200 B: %v", err)
	}

	// UAC → ACK (carries branch B's To-tag, captured from the 200)
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC ACK: %v", err)
	}

	// Wait for the ACK to land and route.
	waitCtx, cancelWait := context.WithTimeout(ctx, 2*time.Second)
	defer cancelWait()
	mgr := uas.DialogManager()
	if err := mgr.Get("default").WaitForPhase(waitCtx, dialog.PhaseAnswered); err != nil {
		t.Fatalf("answered branch did not reach Answered; phase=%s", mgr.Get("default").CurrentPhase())
	}

	// Distinct per-branch To-tags were minted.
	tagA, okA := mgr.BranchTagForLabel("default", "A")
	tagB, okB := mgr.BranchTagForLabel("default", "B")
	if !okA || !okB {
		t.Fatalf("branch labels not bound: A=%v B=%v", okA, okB)
	}
	if tagA == tagB {
		t.Fatalf("branches A and B share a To-tag %q; must be distinct", tagA)
	}

	// The promoted parent IS the answered branch B (carries tagB).
	promoted := mgr.Get("default")
	if promoted.BranchTag != tagB {
		t.Fatalf("promoted dialog BranchTag=%q, want branch B tag %q", promoted.BranchTag, tagB)
	}
	t.Logf("fork emit OK: tagA=%s tagB=%s, branch B promoted and Answered", tagA, tagB)
}

// TestDiagoForkReceiveTracksBranchesByToTag exercises the receive side:
// the UAC issues one INVITE and receives two early dialogs (distinct
// To-tags via the UAS emitting @branch A / @branch B), then a 200 on
// branch B. The UAC's @branch-scoped Expects route by To-tag, the
// arrival goroutine ensures per-branch State objects, captureDialogState
// lands on the answered branch, and the promoted parent on the UAC side
// resolves to branch B with B's RemoteTag (B2, B4).
func TestDiagoForkReceiveTracksBranchesByToTag(t *testing.T) {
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

	// Burst-send: UAS emits 180-A, 180-B, 200-B back-to-back without
	// waiting for the UAC to consume each one. Before the observer-based
	// receive path (diago.go:observeMessage), this flaked ~9/10 because
	// sipgo's client TX FSM drops 1xx that arrive after the FSM has
	// transitioned to Accepted on the 200 (transaction_client_tx_fsm.go:84
	// default arm). The observer captures responses at the transport
	// layer in wire order regardless of FSM state.
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse, Branch: "A"}); err != nil {
		t.Fatalf("UAS 180 A: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse, Branch: "B"}); err != nil {
		t.Fatalf("UAS 180 B: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse, Branch: "B"}); err != nil {
		t.Fatalf("UAS 200 B: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse, Branch: "A"}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180 A: %v; UAC msglog=%+v", err, uac.MessageLog())
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse, Branch: "B"}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180 B: %v; UAC msglog=%+v", err, uac.MessageLog())
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse, Branch: "B"}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200 B: %v; UAC msglog=%+v", err, uac.MessageLog())
	}

	// UAC's promoted default now resolves to branch B with B's tag.
	uacMgr := uac.DialogManager()
	tagAOnUAC, okA := uacMgr.BranchTagForLabel("default", "A")
	tagBOnUAC, okB := uacMgr.BranchTagForLabel("default", "B")
	if !okA || !okB {
		t.Fatalf("UAC labels not bound: A=%v B=%v", okA, okB)
	}
	if tagAOnUAC == tagBOnUAC {
		t.Fatalf("UAC branches share a tag %q; must be distinct", tagAOnUAC)
	}
	uasMgr := uas.DialogManager()
	tagAOnUAS, _ := uasMgr.BranchTagForLabel("default", "A")
	tagBOnUAS, _ := uasMgr.BranchTagForLabel("default", "B")
	if tagAOnUAC != tagAOnUAS || tagBOnUAC != tagBOnUAS {
		t.Fatalf("UAC observed tags do not match UAS-minted tags: A %q vs %q, B %q vs %q",
			tagAOnUAC, tagAOnUAS, tagBOnUAC, tagBOnUAS)
	}

	// Direct branch-State lookup. The PRIMARY tag (A here, the first
	// observed/minted tag) adopts the parent State and is not keyed
	// separately; the second tag (B) creates a real sibling at
	// "<parent>#<tagB>". After Promote, "<parent>" is rebound to that
	// sibling, but the "<parent>#<tagB>" entry survives. Without
	// EnsureBranch creating the sibling, no such keyed entry exists at
	// all — that is the discriminator that proves forking happened.
	branchBUAS := uasMgr.Get("default#" + tagBOnUAS)
	if branchBUAS == nil {
		t.Fatalf("UAS missing branch-B State at key default#%s — EnsureBranch did not create a sibling", tagBOnUAS)
	}
	if branchBUAS.BranchTag != tagBOnUAS {
		t.Fatalf("UAS branch B State BranchTag=%q want %q", branchBUAS.BranchTag, tagBOnUAS)
	}
	if branchBUAS.ForkParent != "default" {
		t.Fatalf("UAS branch B State ForkParent=%q want %q", branchBUAS.ForkParent, "default")
	}
	if uacMgr.Get("default#"+tagBOnUAC) == nil {
		t.Fatalf("UAC missing branch-B State at key default#%s — UAC arrival goroutine did not fork", tagBOnUAC)
	}

	promoted := uacMgr.Get("default")
	if promoted.Identity().RemoteTag != tagBOnUAC {
		t.Fatalf("UAC promoted dialog RemoteTag=%q, want branch B tag %q", promoted.Identity().RemoteTag, tagBOnUAC)
	}
	if !promoted.Identity().Established {
		t.Fatalf("UAC promoted dialog not established")
	}

	// UAC sends ACK on the promoted branch; UAS should see ACK land on
	// its branch B and reach Answered.
	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("UAC ACK: %v", err)
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, 2*time.Second)
	defer cancelWait()
	if err := uasMgr.Get("default").WaitForPhase(waitCtx, dialog.PhaseAnswered); err != nil {
		t.Fatalf("UAS answered branch did not reach Answered; phase=%s", uasMgr.Get("default").CurrentPhase())
	}

	t.Logf("fork receive OK: A=%s B=%s, UAC promoted to branch B Established, UAS branch B Answered",
		tagAOnUAC, tagBOnUAC)
}

// TestDiagoUASStableToTagAcrossResponses verifies the latent RFC 3261
// §8.2.6.2 violation fix: a UAS sending multiple responses to one INVITE
// MUST use the same To-tag. sip.NewResponseFromRequest in sipgo v1.3.0
// adds a fresh uuid To-tag per call, so without the fix a UAS that
// sends 100 + 180 + 183 would emit three different To-tags. This test
// proves all tagged responses share one tag.
func TestDiagoUASStableToTagAcrossResponses(t *testing.T) {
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
		t.Fatalf("INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	// Three sequential UAS responses (NOT @branch — single-dialog path).
	// Capture the To-tag from each received response so we can prove all
	// non-empty tags are identical (not just compare the last one to the
	// current dialog state — which a per-call regeneration could satisfy
	// vacuously).
	scs := []int{100, 180, 183}
	seenTags := make([]string, 0, len(scs))
	for _, sc := range scs {
		if err := uas.Send(ctx, types.Step{
			From: "UAS", To: "UAC", StatusCode: sc, Method: "Provisional", Type: types.StepTypeResponse,
		}); err != nil {
			t.Fatalf("UAS send %d: %v", sc, err)
		}
		if _, err := uac.Expect(ctx, types.Step{StatusCode: sc, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
			t.Fatalf("UAC expect %d: %v", sc, err)
		}
		to := uac.LastReceivedHeaders()["To"]
		tag := ""
		if _, after, ok := strings.Cut(to, "tag="); ok {
			tag = after
			if j := strings.IndexAny(tag, ";>"); j >= 0 {
				tag = tag[:j]
			}
		}
		seenTags = append(seenTags, tag)
		t.Logf("response %d To-tag=%q", sc, tag)
	}

	// Reduce to the first non-empty tag and require all other non-empty
	// tags equal it. (A truly tagless provisional — 100 Trying — is
	// allowed by RFC §8.2.6.2; we just require *consistency* across
	// whatever tags are present.)
	var first string
	for i, tag := range seenTags {
		if tag == "" {
			continue
		}
		if first == "" {
			first = tag
			continue
		}
		if tag != first {
			t.Fatalf("response %d: To-tag=%q is not the stable tag %q (responses must share a To-tag)", scs[i], tag, first)
		}
	}
	if first == "" {
		t.Fatal("no tagged responses observed; cannot verify stability")
	}
	uasTag := uas.DialogManager().Get("default").Identity().LocalTag
	if uasTag != first {
		t.Fatalf("UAS dialog.LocalTag=%q does not match the tag sent on the wire %q", uasTag, first)
	}

	t.Logf("stable UAS To-tag OK: %s (across %d responses)", uasTag, len(scs))
}

// TestDiagoOutOfOrderStatusExpectsRetainsInsteadOfDropping verifies the
// retention path for the wrong-status-mismatch case. The UAS sends
// 180 then 200 on the wire; the UAC's script expects 200 FIRST, then
// 180 (reverse of wire order). Without retention the 180 arrives,
// fails the 200 status match, and is dropped — the later 180 Expect
// then times out. With retention, the 180 sits in the pendingMsgs
// buffer until the 180 Expect claims it.
func TestDiagoOutOfOrderStatusExpectsRetainsInsteadOfDropping(t *testing.T) {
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

	// UAS sends 180 first, then 200 — wire order.
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 180: %v", err)
	}
	if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
		t.Fatalf("UAS 200: %v", err)
	}

	// UAC script expects 200 FIRST (reversed). The 180 must be retained
	// while matchMsg searches for 200, so the subsequent 180 Expect can
	// claim it from the pendingMsgs buffer.
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 200 (out-of-order): %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
		t.Fatalf("UAC expect 180 (retained from earlier wire delivery): %v", err)
	}
}

// TestForkedCallReInvite: the call's INVITE forks (a 180 on branch A, the
// 200 on branch B), then either side re-INVITEs narrowing to PCMA. The
// response to a re-INVITE carries the peer's tag, not a fork branch's, so
// it settles the answered dialog: both sides commit PCMA, no exchange stays
// open, and each side's dialog stays on branch B.
func TestForkedCallReInvite(t *testing.T) {
	t.Parallel()

	for _, sender := range []string{"UAC", "UAS"} {
		t.Run(sender, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p := newPair(t, ctx)
			uac, uas := p.UAC, p.UAS
			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
			_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Type: types.StepTypeResponse, Branch: "A"}))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, Branch: "B"}))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
			_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.Eventually(t, func() bool { return uac.RTPReady() && uas.RTPReady() }, 5*time.Second, 5*time.Millisecond)
			tagB, ok := uas.DialogManager().BranchTagForLabel("default", "B")
			require.True(t, ok)

			from, to := uac, uas
			if sender == "UAS" {
				from, to = uas, uac
			}
			p.reInviteFrom(from, to, onlyPCMA)
			require.Equal(t, "PCMA", uac.NegotiatedCodec())
			require.Equal(t, "PCMA", uas.NegotiatedCodec())
			require.Nil(t, pending(uac.currentCall))
			require.Nil(t, pending(uas.currentCall))
			require.Equal(t, tagB, uac.DialogManager().Get("default").BranchTag)
			require.Equal(t, tagB, uas.DialogManager().Get("default").BranchTag)
		})
	}
}
