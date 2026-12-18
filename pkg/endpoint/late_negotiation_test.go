package endpoint

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/emiago/diago/media"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

func TestReliableProvisionalAllowed(t *testing.T) {
	t.Parallel()

	withHeader := func(name, value string) *sip.Request {
		req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", User: "uas", Host: "127.0.0.1"})
		if name != "" {
			req.AppendHeader(sip.NewHeader(name, value))
		}
		return req
	}
	tests := []struct {
		name         string
		local        bool
		req          *sip.Request
		allowIllegal bool
		want         bool
	}{
		{"peer Supported", true, withHeader("Supported", "timer, 100rel"), false, true},
		{"peer Require", true, withHeader("Require", "100rel"), false, true},
		{"peer silent", true, withHeader("", ""), false, false},
		{"peer silent, allow_illegal", true, withHeader("", ""), true, true},
		{"local off, allow_illegal", false, withHeader("", ""), true, false},
		{"no request, allow_illegal", true, nil, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := types.Participant{Reliable100rel: tt.local}
			if got := reliableProvisionalAllowed(cfg, tt.req, tt.allowIllegal); got != tt.want {
				t.Errorf("reliableProvisionalAllowed = %v, want %v", got, tt.want)
			}
		})
	}
}

// updatingDialog returns a UAC dialog with a re-INVITE in flight.
func updatingDialog(t *testing.T) *dialog.State {
	t.Helper()
	ds := dialog.NewState("d")
	for _, ev := range []dialog.Event{dialog.EventInviteSent, dialog.EventAnswered, dialog.EventAckSent, dialog.EventReInviteSent} {
		if err := ds.Transition(ev); err != nil {
			t.Fatalf("setup %s: %v", ev, err)
		}
	}
	return ds
}

// A failed re-INVITE leaves the dialog as it was (RFC 3261 §14.1),
// whatever the status; a CANCELed one answers 487.
func TestFireOnReceivedReInviteFinal(t *testing.T) {
	t.Parallel()

	for _, status := range []int{401, 487, 488, 491, 500, 503} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			ds := updatingDialog(t)
			req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", Host: "127.0.0.1"})
			res := sip.NewResponseFromRequest(req, status, "", nil)
			fireOnReceived(ds, sip.INVITE, res, true)
			if got := ds.CurrentPhase(); got != dialog.PhaseAnswered {
				t.Errorf("phase after %d = %s, want %s", status, got, dialog.PhaseAnswered)
			}
		})
	}
	t.Run("initial INVITE 487 confirms the CANCEL", func(t *testing.T) {
		ds := dialog.NewState("d")
		for _, ev := range []dialog.Event{dialog.EventInviteSent, dialog.EventCancelled} {
			if err := ds.Transition(ev); err != nil {
				t.Fatalf("setup %s: %v", ev, err)
			}
		}
		req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", Host: "127.0.0.1"})
		fireOnReceived(ds, sip.INVITE, sip.NewResponseFromRequest(req, 487, "", nil), false)
		if got := ds.CurrentPhase(); got != dialog.PhaseCancelled {
			t.Errorf("phase = %s, want %s", got, dialog.PhaseCancelled)
		}
	})
}

// A re-INVITE sent while another is open (RFC 3261 §14.2) does not resolve
// the open one's update: its 500 leaves PhaseUpdating, and the first
// re-INVITE's 200 still completes it.
func TestFireOnReceivedOverlappingReInvite(t *testing.T) {
	t.Parallel()

	ds := dialog.NewState("d")
	for _, ev := range []dialog.Event{dialog.EventInviteSent, dialog.EventAnswered, dialog.EventAckSent} {
		if err := ds.Transition(ev); err != nil {
			t.Fatalf("setup %s: %v", ev, err)
		}
	}
	fireOnSent(ds, sip.INVITE, true, 2)
	fireOnSent(ds, sip.INVITE, true, 3)

	final := func(cseq uint32, status int) *sip.Response {
		req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", Host: "127.0.0.1"})
		req.AppendHeader(&sip.CSeqHeader{SeqNo: cseq, MethodName: sip.INVITE})
		return sip.NewResponseFromRequest(req, status, "", nil)
	}
	fireOnReceived(ds, sip.INVITE, final(3, 500), true)
	if got := ds.CurrentPhase(); got != dialog.PhaseUpdating {
		t.Fatalf("after the overlapping 500: phase = %s, want %s", got, dialog.PhaseUpdating)
	}
	fireOnReceived(ds, sip.INVITE, final(2, 200), true)
	if got := ds.CurrentPhase(); got != dialog.PhaseAnswered {
		t.Fatalf("after the first re-INVITE's 200: phase = %s, want %s", got, dialog.PhaseAnswered)
	}
}

// TestClassifyReInviteHandlerOrder: overlapping re-INVITEs CSeq 2 (bodyless)
// and 3 (offer) handled in reverse order: CSeq 2 owns the update with its
// own O/A state, and a later CSeq 4 changes nothing.
func TestClassifyReInviteHandlerOrder(t *testing.T) {
	t.Parallel()

	d := NewDiago("UAS")
	c := newCall()
	ds := dialog.NewState("d")
	for _, ev := range []dialog.Event{dialog.EventInviteReceived, dialog.EventAnswerSent, dialog.EventAckReceived} {
		if err := ds.Transition(ev); err != nil {
			t.Fatalf("setup %s: %v", ev, err)
		}
	}
	initial := []byte("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\n")
	d.noteInboundSDP(c, ds, initial, false)

	// CSeq 3 first: it opens the update and applies its offer.
	if d.classifyReInvite(c, ds, 3) {
		t.Fatal("CSeq 3 handled first is not a later overlap")
	}
	offer3 := []byte("v=0\r\no=- 3 3 IN IP4 127.0.0.1\r\n")
	applyInboundSDPRole(ds, DirectionInbound, "INVITE", 0, offer3)
	d.noteInboundSDP(c, ds, offer3, false)
	require.NoError(t, ds.EnterUpdate(dialog.EventReInviteReceived, 3))
	require.Equal(t, dialog.OfferRemote, ds.OfferState())
	req3 := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", Host: "127.0.0.1"})
	req3.AppendHeader(&sip.CSeqHeader{SeqNo: 3, MethodName: sip.INVITE})
	c.pendingTx = map[string][]pendingTransaction{"INVITE": {{req: req3, dialog: ds}}}

	// CSeq 2 second: it undoes CSeq 3's changes and takes ownership.
	if d.classifyReInvite(c, ds, 2) {
		t.Fatal("CSeq 2 is the earlier request, not a later overlap")
	}
	require.NoError(t, ds.EnterUpdate(dialog.EventReInviteReceived, 2))
	require.Equal(t, dialog.OfferNone, ds.OfferState(), "bodyless CSeq 2 leaves no offer pending")
	require.Equal(t, initial, c.inboundSDPFor(ds), "CSeq 3's offer is not what CSeq 2's 200 answers")
	require.True(t, ds.OwnsUpdate(dialog.RoleUAS, 2))
	require.True(t, c.pendingTx["INVITE"][0].overlap, "the displaced CSeq 3 is now the overlap")

	if !d.classifyReInvite(c, ds, 4) {
		t.Fatal("CSeq 4 overlaps the open update")
	}
	require.True(t, ds.OwnsUpdate(dialog.RoleUAS, 2))
}

// A rejected inbound re-INVITE leaves the session as it was (RFC 3261
// §14.1): its offer is no longer pending, so the next bodyless re-INVITE
// gets a fresh delayed offer rather than an answer to the rejected one.
func TestEndReInviteRestoresOnReject(t *testing.T) {
	t.Parallel()

	d := NewDiago("UAS")
	c := newCall()
	ds := dialog.NewState("d")
	for _, ev := range []dialog.Event{dialog.EventInviteReceived, dialog.EventAnswerSent, dialog.EventAckReceived} {
		require.NoError(t, ds.Transition(ev))
	}
	initial := []byte("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\n")
	d.noteInboundSDP(c, ds, initial, false)
	c.negotiatedSDP = initial

	require.False(t, d.classifyReInvite(c, ds, 2))
	offer := []byte("v=0\r\no=- 2 2 IN IP4 127.0.0.1\r\n")
	applyInboundSDPRole(ds, DirectionInbound, "INVITE", 0, offer)
	d.noteInboundSDP(c, ds, offer, false)
	c.negotiatedSDP = offer
	require.Equal(t, dialog.OfferRemote, ds.OfferState())

	d.endReInvite(c, ds, true)
	require.Equal(t, dialog.OfferNone, ds.OfferState())
	require.Equal(t, initial, c.inboundSDPFor(ds))
	require.Equal(t, initial, c.negotiatedSDP)
	_, kept := c.reinviteSnaps[ds]
	require.False(t, kept, "the snapshot is spent")

	// Another dialog's newer SDP survives this dialog's rollback.
	other := dialog.NewState("other")
	require.False(t, d.classifyReInvite(c, ds, 3))
	d.noteInboundSDP(c, ds, offer, false)
	newer := []byte("v=0\r\no=- 9 9 IN IP4 127.0.0.1\r\n")
	d.noteInboundSDP(c, other, newer, false)
	c.negotiatedSDP = newer
	d.endReInvite(c, ds, true)
	require.Equal(t, initial, c.inboundSDPFor(ds))
	require.Equal(t, newer, c.inboundSDPFor(nil))
	require.Equal(t, newer, c.negotiatedSDP)

	// An accepted update keeps its state and drops the snapshot.
	require.False(t, d.classifyReInvite(c, ds, 4))
	applyInboundSDPRole(ds, DirectionInbound, "INVITE", 0, offer)
	d.endReInvite(c, ds, false)
	require.Equal(t, dialog.OfferRemote, ds.OfferState())
	_, kept = c.reinviteSnaps[ds]
	require.False(t, kept)
}

// fakeServerTx stands in for a sipgo server transaction; only its identity
// matters here. id keeps two instances at distinct addresses.
type fakeServerTx struct {
	sip.ServerTransaction
	id int
}

func TestPendingTxOrdinals(t *testing.T) {
	t.Parallel()

	invite := func(callID string, cseq uint32) *sip.Request {
		req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", User: "uas", Host: "127.0.0.1"})
		cid := sip.CallIDHeader(callID)
		req.AppendHeader(&cid)
		req.AppendHeader(&sip.CSeqHeader{SeqNo: cseq, MethodName: sip.INVITE})
		return req
	}
	c := newCall()
	c.pendingTx = make(map[string][]pendingTransaction)
	// Re-INVITEs CSeq 2 and 3 sent back to back, handled in swapped order.
	older, newer := &fakeServerTx{id: 2}, &fakeServerTx{id: 3}
	for _, p := range []struct {
		tx   *fakeServerTx
		cseq uint32
	}{{newer, 3}, {older, 2}} {
		c.pendingTx["INVITE"] = append(c.pendingTx["INVITE"], pendingTransaction{tx: p.tx, req: invite("a", p.cseq)})
		c.noteInbound("INVITE", inboundReq{callID: "a", cseq: p.cseq, dialog: "A"})
	}
	// Another dialog's INVITE, received in between, counts on its own.
	c.noteInbound("INVITE", inboundReq{callID: "b", cseq: 1, dialog: "B"})

	var pt pendingTransaction
	if !c.pendingByOrdinal("INVITE", "A", 1, &pt) || pt.tx != older {
		t.Fatalf("A ordinal 1 = %v, want CSeq 2", pt.tx)
	}
	if !c.pendingByOrdinal("INVITE", "A", 2, &pt) || pt.tx != newer {
		t.Fatalf("A ordinal 2 = %v, want CSeq 3", pt.tx)
	}
	if c.pendingByOrdinal("INVITE", "A", 3, &pt) {
		t.Fatal("A has two INVITEs; ordinal 3 matched")
	}
	if c.pendingByOrdinal("INVITE", "B", 1, &pt) {
		t.Fatal("B's INVITE has no pending transaction here; it matched")
	}
	if n := len(c.inboundIn("INVITE", "B")); n != 1 {
		t.Fatalf("B received %d INVITEs, want 1", n)
	}

	c.removePendingTx("INVITE", older)
	if top, _ := c.topPendingTx("INVITE"); top.tx != newer {
		t.Fatalf("after removing CSeq 2, top = %v, want CSeq 3", top.tx)
	}
	c.removePendingTx("INVITE", newer)
	if _, ok := c.pendingTx["INVITE"]; ok {
		t.Fatal("empty stack must leave no INVITE key: waitForPendingTx counts keys")
	}
}

func TestNoteInboundInterleaved(t *testing.T) {
	t.Parallel()

	c := newCall()
	c.noteInbound("INVITE", inboundReq{callID: "a", cseq: 3})
	c.noteInbound("INVITE", inboundReq{callID: "b", cseq: 1})
	c.noteInbound("INVITE", inboundReq{callID: "a", cseq: 2})
	want := []inboundReq{{callID: "a", cseq: 2}, {callID: "a", cseq: 3}, {callID: "b", cseq: 1}}
	if got := c.inboundOrder["INVITE"]; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("order = %+v, want %+v", got, want)
	}
}

// The ACK step acknowledges the INVITE whose final arrived last and is not
// yet ACKed; a retransmitted final does not re-list an ACKed one.
func TestTakeAckTarget(t *testing.T) {
	t.Parallel()

	c := newCall()
	if got := c.takeAckTarget("a", 7); got != 7 {
		t.Fatalf("no final listed: got %d, want the fallback 7", got)
	}
	c.noteInviteFinal("a", 3) // 500 to the overlapping re-INVITE
	if got := c.takeAckTarget("a", 3); got != 3 {
		t.Fatalf("got %d, want 3", got)
	}
	c.noteInviteFinal("a", 3) // retransmitted 500
	c.noteInviteFinal("a", 2) // 200 to the open re-INVITE
	c.noteInviteFinal("b", 1) // another dialog's final, after it
	if got := c.takeAckTarget("a", 3); got != 2 {
		t.Fatalf("got %d, want 2: b's final is not a's", got)
	}
	if got := c.takeAckTarget("a", 3); got != 3 {
		t.Fatalf("all of a ACKed: got %d, want the fallback 3", got)
	}
	if got := c.takeAckTarget("b", 9); got != 1 {
		t.Fatalf("b: got %d, want 1", got)
	}
}

// observeCancel records a CANCEL on dialog the way the OnCancel hook does.
func observeCancel(c *call, dlg string) {
	req := sip.NewRequest(sip.CANCEL, sip.Uri{Scheme: "sip", User: "uas", Host: "127.0.0.1"})
	req.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: sip.CANCEL})
	c.msgLog = append(c.msgLog, LoggedMessage{Direction: "inbound", Method: "CANCEL"})
	c.cancels = append(c.cancels, observedCancel{req: req, dialog: dlg})
}

// cancelCall returns a call whose active dialog is "default".
func cancelCall() *call {
	c := newCall()
	c.dialogs = dialog.NewManager()
	c.dialogs.Set("default")
	return c
}

func TestCancelAnsweredByTxLayer(t *testing.T) {
	t.Parallel()

	d := NewDiago("UAS")
	ok200 := types.Step{StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "CANCEL"}

	t.Run("not a 200 to CANCEL", func(t *testing.T) {
		c := cancelCall()
		for _, step := range []types.Step{
			{StatusCode: 200, ExpectedCSeqMethod: "INVITE"},
			{StatusCode: 487, ExpectedCSeqMethod: "CANCEL"},
		} {
			if done, _ := d.cancelAnsweredByTxLayer(context.Background(), c, step); done {
				t.Errorf("step %+v handled, want fall through", step)
			}
		}
	})

	t.Run("each CANCEL satisfies one step", func(t *testing.T) {
		c := cancelCall()
		c.lastSentHeaders = map[string]string{"CSeq": "1 INVITE"}
		observeCancel(c, "default")
		if done, err := d.cancelAnsweredByTxLayer(context.Background(), c, ok200); !done || err != nil {
			t.Fatalf("first = (%v, %v), want (true, nil)", done, err)
		}
		if last := c.msgLog[len(c.msgLog)-1]; last.Direction != "outbound" || last.Status != 200 {
			t.Errorf("logged %+v, want outbound 200 for the audit", last)
		}
		if len(c.lastSentHeaders) != 0 {
			t.Errorf("last sent = %v, want it cleared: sipgo's 200 is not observable here", c.lastSentHeaders)
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		done, err := d.cancelAnsweredByTxLayer(ctx, c, ok200)
		if !done || !errors.Is(err, context.Canceled) {
			t.Fatalf("second with no new CANCEL = (%v, %v), want it to wait", done, err)
		}
	})

	t.Run("another dialog's CANCEL does not count", func(t *testing.T) {
		c := cancelCall()
		observeCancel(c, "other")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if done, err := d.cancelAnsweredByTxLayer(ctx, c, ok200); !done || !errors.Is(err, context.Canceled) {
			t.Fatalf("got (%v, %v), want it to wait for this dialog's CANCEL", done, err)
		}
		other := ok200
		other.Dialog = "other"
		if done, err := d.cancelAnsweredByTxLayer(context.Background(), c, other); !done || err != nil {
			t.Fatalf("other dialog's step = (%v, %v), want (true, nil)", done, err)
		}
	})

	t.Run("another dialog's unmatched CANCEL does not divert it", func(t *testing.T) {
		c := cancelCall()
		c.pendingTx = map[string][]pendingTransaction{"CANCEL": {{dialog: dialog.NewState("other")}}}
		observeCancel(c, "default")
		if done, err := d.cancelAnsweredByTxLayer(context.Background(), c, ok200); !done || err != nil {
			t.Fatalf("got (%v, %v), want (true, nil)", done, err)
		}
		c.pendingTx["CANCEL"] = []pendingTransaction{{dialog: c.dialogs.Get("default")}}
		if done, _ := d.cancelAnsweredByTxLayer(context.Background(), c, ok200); done {
			t.Fatal("this dialog's unmatched CANCEL must be answered on its transaction")
		}
	})

	t.Run("waits for the CANCEL", func(t *testing.T) {
		c := cancelCall()
		res := make(chan error, 1)
		go func() {
			_, err := d.cancelAnsweredByTxLayer(context.Background(), c, ok200)
			res <- err
		}()
		c.mu.Lock()
		observeCancel(c, "default")
		c.mu.Unlock()
		c.pendingTxNotify <- struct{}{}
		if err := <-res; err != nil {
			t.Fatalf("err = %v", err)
		}
	})
}

// TestRetransmitRejectedOffUDP: a transport only known after setup cannot
// slip past validation; a copy of a message that went over a reliable
// transport, or one a participant on one waits for, is refused before any
// I/O.
func TestRetransmitRejectedOffUDP(t *testing.T) {
	t.Parallel()

	for _, transport := range []string{"TCP", "TLS", "WS", "WSS"} {
		d := NewDiago("UAC")
		c := newCall()
		req := sip.NewRequest(sip.OPTIONS, sip.Uri{Scheme: "sip", Host: "127.0.0.1"})
		req.SetTransport(transport)
		c.sent = append(c.sent, &sentMsg{msg: req, step: -1})
		c.sent[0].step = 0
		err := d.resendOn(context.Background(), c, types.Step{From: "UAC", To: "UAS", Method: "OPTIONS", Type: types.StepTypeSend, Retransmit: true})
		require.ErrorContains(t, err, "needs UDP", transport)

		d.cfg = types.Participant{Name: "UAS", Transport: transport}
		_, err = d.expectRepeatOn(context.Background(), c, types.Step{Method: "OPTIONS", Type: types.StepTypeSend, Retransmit: true}, time.Second)
		require.ErrorContains(t, err, "transport=udp", transport)
	}
}

// callWithMedia returns a call whose media owner holds sess, stopped (not
// closing sess) when the test ends.
func callWithMedia(t *testing.T, sess *media.MediaSession) *call {
	t.Helper()
	c := newCall()
	c.setMediaSession(sess)
	t.Cleanup(func() { c.media.stop(func() {}) })
	return c
}

func TestMediaOwner(t *testing.T) {
	t.Parallel()

	t.Run("runs requests in order on one goroutine", func(t *testing.T) {
		var o mediaOwner
		var got []int
		for i := range 3 {
			require.True(t, o.do(func() { got = append(got, i) }))
		}
		o.stop(func() { got = append(got, 99) })
		require.Equal(t, []int{0, 1, 2, 99}, got)
		require.False(t, o.do(func() { t.Fatal("ran after stop") }))
	})
	t.Run("an idle owner stops without running teardown", func(t *testing.T) {
		var o mediaOwner
		o.stop(func() { t.Fatal("teardown on an owner that never ran") })
		o.stop(func() {})
		require.False(t, o.do(func() { t.Fatal("ran after stop") }))
	})
	t.Run("a request queued behind teardown is refused", func(t *testing.T) {
		var o mediaOwner
		require.True(t, o.do(func() {}))
		inTeardown, release := make(chan struct{}), make(chan struct{})
		stopped := make(chan struct{})
		go func() {
			o.stop(func() { close(inTeardown); <-release })
			close(stopped)
		}()
		<-inTeardown
		late := make(chan bool, 1)
		go func() { late <- o.do(func() { t.Error("ran after teardown") }) }()
		close(release)
		<-stopped
		require.False(t, <-late)
	})
	t.Run("view is never nil", func(t *testing.T) {
		var o mediaOwner
		require.NotNil(t, o.load())
		require.Nil(t, o.load().sess)
	})
}

// TestReliableProvisional: a 1xx is reliable only with Require: 100rel (as
// a token, in any Require header) and an RSeq of 1 to 2^32-1; a malformed
// or zero RSeq cannot be PRACKed, so its SDP stays a preview.
func TestReliableProvisional(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		headers [][2]string
		want    bool
		rseq    uint32
	}{
		{"100rel and RSeq", [][2]string{{"Require", "100rel"}, {"RSeq", "7"}}, true, 7},
		{"100rel in a second Require", [][2]string{{"Require", "timer"}, {"Require", "precondition, 100rel"}, {"RSeq", "1"}}, true, 1},
		{"no Require", [][2]string{{"RSeq", "7"}}, false, 0},
		{"100rel as a substring only", [][2]string{{"Require", "x100rel"}, {"RSeq", "7"}}, false, 0},
		{"no RSeq", [][2]string{{"Require", "100rel"}}, false, 0},
		{"empty RSeq", [][2]string{{"Require", "100rel"}, {"RSeq", ""}}, false, 0},
		{"non-numeric RSeq", [][2]string{{"Require", "100rel"}, {"RSeq", "abc"}}, false, 0},
		{"RSeq past 32 bits", [][2]string{{"Require", "100rel"}, {"RSeq", "4294967296"}}, false, 0},
		{"zero RSeq", [][2]string{{"Require", "100rel"}, {"RSeq", "0"}}, false, 0},
		{"largest RSeq", [][2]string{{"Require", "100rel"}, {"RSeq", "4294967295"}}, true, 4294967295},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := sip.NewResponse(183, "Session Progress")
			for _, h := range tt.headers {
				res.AppendHeader(sip.NewHeader(h[0], h[1]))
			}
			rseq, ok := reliableProvisional(res)
			require.Equal(t, tt.want, ok)
			require.Equal(t, tt.rseq, rseq)
		})
	}
}

// inboundSDPFor is the description last received on ds, or on any dialog
// when ds has none.
func (c *call) inboundSDPFor(ds *dialog.State) []byte {
	var body []byte
	c.media.do(func() {
		var ok bool
		if body, ok = c.media.inbound[ds]; !ok {
			body = c.media.inbound[nil]
		}
	})
	return body
}

// TestSettleOfferSDPPerDialog: two dialogs (or fork branches: one Call-ID,
// different To-tags) with offers in flight under the same CSeq, with
// identical SDP. The first's rejection leaves the second's offer, which owns
// the local SDP; the second's rejection falls back past the first's
// rejected offer.
func TestSettleOfferSDPPerDialog(t *testing.T) {
	t.Parallel()

	invite := func(callID, tag string) *sip.Request {
		req := sip.NewRequest(sip.INVITE, sip.Uri{Host: "x"})
		req.AppendHeader(sip.NewHeader("Call-ID", callID))
		req.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: sip.INVITE})
		to := &sip.ToHeader{Address: sip.Uri{Host: "x"}, Params: sip.NewParams()}
		if tag != "" {
			to.Params.Add("tag", tag)
		}
		req.AppendHeader(to)
		return req
	}
	for _, tc := range []struct{ name, callA, tagA, callB, tagB string }{
		{"two dialogs", "a", "", "b", ""},
		{"two fork branches", "f", "t1", "f", "t2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ra, rb := invite(tc.callA, tc.tagA), invite(tc.callB, tc.tagB)
			a, b := sentOfferKey(ra), sentOfferKey(rb)
			require.NotEqual(t, a, b)
			c := newCall()
			c.sentOffers = map[inboundReq]sentOffer{
				a: {before: []byte("base")},
				b: {before: []byte("same"), beforeOwner: a},
			}
			c.localNegotiatedSDP, c.localOwner = []byte("same"), b
			c.settleOfferSDP(ra, 488, false)
			require.Equal(t, "same", string(c.localNegotiatedSDP), "a's rejection keeps b's offer")
			require.Equal(t, b, c.localOwner)
			c.settleOfferSDP(rb, 488, false)
			require.Equal(t, "base", string(c.localNegotiatedSDP), "a's rejected offer is not what b falls back to")
		})
	}
}

// TestSettleOfferSDPInitialFork: a fork branch's unanswered 2xx to an initial
// INVITE keeps the offer, so a later branch's answer settles it.
func TestSettleOfferSDPInitialFork(t *testing.T) {
	t.Parallel()

	req := sip.NewRequest(sip.INVITE, sip.Uri{Host: "x"})
	req.AppendHeader(sip.NewHeader("Call-ID", "f"))
	req.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: sip.INVITE})
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Host: "x"}, Params: sip.NewParams()})
	c := newCall()
	key := sentOfferKey(req)
	c.sentOffers = map[inboundReq]sentOffer{key: {}}
	c.localNegotiatedSDP, c.localOwner = []byte("offer"), key
	c.settleOfferSDP(req, 200, false)
	require.Equal(t, "offer", string(c.localNegotiatedSDP), "one branch's unanswered 2xx")
	require.Contains(t, c.sentOffers, key)
	c.settleOfferSDP(req, 200, true)
	require.Equal(t, "offer", string(c.localNegotiatedSDP))
	require.NotContains(t, c.sentOffers, key)
}

// TestPendingTxNamedDialog: a final response that names its dialog but no
// ordinal, as cleanup's reject of a ringing call, answers that dialog's
// INVITE, not another dialog's newer one.
func TestPendingTxNamedDialog(t *testing.T) {
	t.Parallel()

	c := newCall()
	c.pendingTx = map[string][]pendingTransaction{"INVITE": {
		{dialog: dialog.NewState("ringing")},
		{dialog: dialog.NewState("answered")},
	}}
	step := types.Step{Type: types.StepTypeResponse, StatusCode: 480, ExpectedCSeqMethod: "INVITE", Dialog: "ringing"}
	pt, method, err := (&Diago{}).waitForPendingTx(context.Background(), c, step)
	require.NoError(t, err)
	require.Equal(t, "INVITE", method)
	require.Equal(t, "ringing", pt.dialog.Name)
	require.Len(t, c.pendingTx["INVITE"], 1, "the final claimed its transaction")
	require.Equal(t, "answered", c.pendingTx["INVITE"][0].dialog.Name)
}
