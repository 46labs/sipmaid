package endpoint

import (
	"bytes"
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestRetransmitIsByteIdentical: a @retransmit step writes its original
// again byte for byte, outside the client transaction. A raw socket compares
// the datagrams as sent.
func TestRetransmitIsByteIdentical(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	peerAddr := freeUDPPort(t)
	peer, err := net.ListenPacket("udp", peerAddr)
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()

	uac := NewDiago("UAC")
	uac.CountCopies()
	uac.SetTargetResolver(func(string) string { return peerAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: freeUDPPort(t), Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	invite := types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}
	require.NoError(t, uac.Send(ctx, invite))
	invite.Retransmit = true
	for range 2 {
		require.NoError(t, uac.Send(ctx, invite))
	}

	read := func() []byte {
		t.Helper()
		buf := make([]byte, 65535)
		require.NoError(t, peer.SetReadDeadline(time.Now().Add(5*time.Second)))
		n, _, err := peer.ReadFrom(buf)
		require.NoError(t, err)
		return buf[:n]
	}
	first := read()
	for i := range 2 {
		require.True(t, bytes.Equal(first, read()), "copy %d differs from the original", i+1)
	}

	var outbound, copies int
	for _, m := range uac.MessageLog() {
		if m.Direction == "outbound" && m.Method == "INVITE" {
			outbound++
			if m.Retransmit {
				copies++
			}
		}
	}
	require.Equal(t, 3, outbound)
	require.Equal(t, 2, copies, "copies are logged, flagged so the audit skips them")
}

// TestRetransmitDropsRepeatedResponse: a byte-identical repeat of a
// delivered response is logged as a retransmission and dropped; two
// reliable 183s differing in RSeq both reach the steps.
func TestRetransmitDropsRepeatedResponse(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	peerAddr := freeUDPPort(t)
	peer, err := net.ListenPacket("udp", peerAddr)
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return peerAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: freeUDPPort(t), Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	buf := make([]byte, 65535)
	require.NoError(t, peer.SetReadDeadline(time.Now().Add(5*time.Second)))
	n, from, err := peer.ReadFrom(buf)
	require.NoError(t, err)
	msg, err := sip.ParseMessage(buf[:n])
	require.NoError(t, err)
	invite := msg.(*sip.Request)

	send := func(status int, reason string, rseq string) {
		t.Helper()
		res := sip.NewResponseFromRequest(invite, status, reason, nil)
		if to := res.To(); to != nil {
			to.Params.Remove("tag")
			to.Params.Add("tag", "fixed")
		}
		if rseq != "" {
			res.AppendHeader(sip.NewHeader("Require", "100rel"))
			res.AppendHeader(sip.NewHeader("RSeq", rseq))
		}
		_, err := peer.WriteTo([]byte(res.String()), from)
		require.NoError(t, err)
	}
	send(100, "Trying", "")
	send(100, "Trying", "") // a repeat: dropped
	send(183, "Session Progress", "1")
	send(183, "Session Progress", "2") // differs in RSeq: delivered
	send(486, "Busy Here", "")
	send(486, "Busy Here", "") // a repeat: dropped

	for _, status := range []int{100, 183, 183, 486} {
		_, err = uac.Expect(ctx, types.Step{StatusCode: status, Type: types.StepTypeResponse}, 5*time.Second)
		require.NoError(t, err, "status %d", status)
	}
	require.Eventually(t, func() bool {
		var stepped, repeats int
		for _, m := range uac.MessageLog() {
			if m.Direction != "inbound" || m.Status == 0 {
				continue
			}
			if m.Retransmit {
				repeats++
			} else {
				stepped++
			}
		}
		return stepped == 4 && repeats == 2
	}, 5*time.Second, 5*time.Millisecond, "4 responses reach the steps, 2 repeats are logged as retransmissions")
}

// TestCopiesCountedAtReceiver: a request a raw socket writes twice reaches
// the UAS's server transaction once and its transport twice.
func TestCopiesCountedAtReceiver(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uasAddr := freeUDPPort(t)
	uas := NewDiago("UAS")
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()
	uas.CountCopies()

	peerAddr := freeUDPPort(t)
	peer, err := net.ListenPacket("udp", peerAddr)
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()

	req := sip.NewRequest(sip.OPTIONS, sip.Uri{Scheme: "sip", User: "uas", Host: "127.0.0.1"})
	host, port, _ := net.SplitHostPort(peerAddr)
	via := sip.ViaHeader{ProtocolName: "SIP", ProtocolVersion: "2.0", Transport: "UDP", Host: host, Params: sip.NewParams()}
	via.Port, _ = strconv.Atoi(port)
	via.Params.Add("branch", "z9hG4bK.copies-test")
	req.AppendHeader(&via)
	req.AppendHeader(&sip.FromHeader{Address: sip.Uri{Scheme: "sip", User: "peer", Host: host}, Params: sip.NewParams()})
	req.From().Params.Add("tag", "peertag")
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: "uas", Host: "127.0.0.1"}, Params: sip.NewParams()})
	callID := sip.CallIDHeader("copies-test")
	req.AppendHeader(&callID)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: 7, MethodName: sip.OPTIONS})
	maxFwd := sip.MaxForwardsHeader(70)
	req.AppendHeader(&maxFwd)
	req.SetBody(nil)
	wire := []byte(req.String())

	dst, err := net.ResolveUDPAddr("udp", uasAddr)
	require.NoError(t, err)
	for range 2 {
		_, err = peer.WriteTo(wire, dst)
		require.NoError(t, err)
	}

	_, err = uas.Expect(ctx, types.Step{Method: "OPTIONS", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	key := uas.LastRequestCopy(false)
	require.Equal(t, RequestCopy{Branch: "z9hG4bK.copies-test", CSeq: 7, Method: "OPTIONS"}, key)
	require.Eventually(t, func() bool { return uas.RequestCopies(key) == 2 }, 5*time.Second, 5*time.Millisecond,
		"both copies counted at the transport, got %d", uas.RequestCopies(key))
}

// TestResponseCopiesCountedAtReceiver: a 200 a raw peer writes three times
// reaches the UAC's step once and its transport three times, counted apart
// from the 100 on the same branch.
func TestResponseCopiesCountedAtReceiver(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	peerAddr := freeUDPPort(t)
	peer, err := net.ListenPacket("udp", peerAddr)
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return peerAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: freeUDPPort(t), Transport: "udp"}))
	defer func() { _ = uac.Stop() }()
	uac.CountCopies()

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	buf := make([]byte, 65535)
	require.NoError(t, peer.SetReadDeadline(time.Now().Add(5*time.Second)))
	n, from, err := peer.ReadFrom(buf)
	require.NoError(t, err)
	msg, err := sip.ParseMessage(buf[:n])
	require.NoError(t, err)
	invite := msg.(*sip.Request)

	trying := sip.NewResponseFromRequest(invite, 100, "Trying", nil)
	_, err = peer.WriteTo([]byte(trying.String()), from)
	require.NoError(t, err)
	ok := sip.NewResponseFromRequest(invite, 200, "OK", nil)
	if to := ok.To(); to != nil {
		to.Params.Add("tag", "fixed")
	}
	for range 3 {
		_, err = peer.WriteTo([]byte(ok.String()), from)
		require.NoError(t, err)
	}

	for _, status := range []int{100, 200} {
		_, err = uac.Expect(ctx, types.Step{StatusCode: status, Type: types.StepTypeResponse}, 5*time.Second)
		require.NoError(t, err, "status %d", status)
	}
	branch, _ := invite.Via().Params.Get("branch")
	key := uac.LastResponseCopy(false)
	require.Equal(t, ResponseCopy{RequestCopy: RequestCopy{Branch: branch, CSeq: invite.CSeq().SeqNo, Method: "INVITE"}, Status: 200, ToTag: "fixed"}, key)
	require.Eventually(t, func() bool { return uac.ResponseCopies(key) == 3 }, 5*time.Second, 5*time.Millisecond,
		"all three 200s counted at the transport, got %d", uac.ResponseCopies(key))
	trying100 := key
	trying100.Status, trying100.ToTag = 100, ""
	require.Equal(t, 1, uac.ResponseCopies(trying100), "the 100 is counted apart")
}

// TestRetransmitDelay: a copy goes out its delay after the original, and
// one still waiting ends with the step's context, unwritten.
func TestRetransmitDelay(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	peerAddr := freeUDPPort(t)
	peer, err := net.ListenPacket("udp", peerAddr)
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()

	uac := NewDiago("UAC")
	uac.CountCopies()
	uac.SetTargetResolver(func(string) string { return peerAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: freeUDPPort(t), Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	options := types.Step{From: "UAC", To: "UAS", Method: "OPTIONS", Type: types.StepTypeSend}
	copyStep := options
	copyStep.Retransmit = true
	require.Error(t, uac.Send(ctx, copyStep), "nothing sent to copy")

	require.NoError(t, uac.Send(ctx, options))
	sent := time.Now()
	copyStep.RetransmitArgs = "delay=200ms"
	require.NoError(t, uac.Send(ctx, copyStep))
	require.GreaterOrEqual(t, time.Since(sent), 200*time.Millisecond, "the copy waits out its delay from the original")

	// A copy after another message is the last sent: its assertions read it.
	require.NoError(t, uac.Send(ctx, types.Step{Index: 1, From: "UAC", To: "UAS", Method: "INFO", Type: types.StepTypeSend}))
	copyStep.RetransmitArgs = ""
	require.NoError(t, uac.Send(ctx, copyStep))
	require.Contains(t, uac.LastSentHeaders()["CSeq"], "OPTIONS")

	copyStep.RetransmitArgs = "delay=1h"
	stepCtx, stop := context.WithCancel(ctx)
	stop()
	require.ErrorIs(t, uac.Send(stepCtx, copyStep), context.Canceled)

	var copies int
	for _, m := range uac.MessageLog() {
		if m.Retransmit {
			copies++
		}
	}
	require.Equal(t, 2, copies, "the cancelled copy was never written")
}

// TestRetransmitResponse: a response copy is the response the UAS sent,
// byte for byte, written outside its server transaction.
func TestRetransmitResponse(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uasAddr := freeUDPPort(t)
	uas := NewDiago("UAS")
	uas.CountCopies()
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()

	peerAddr := freeUDPPort(t)
	peer, err := net.ListenPacket("udp", peerAddr)
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()
	dst, err := net.ResolveUDPAddr("udp", uasAddr)
	require.NoError(t, err)
	_, err = peer.WriteTo(rawOptions(t, peerAddr, "z9hG4bK.resend-test"), dst)
	require.NoError(t, err)

	_, err = uas.Expect(ctx, types.Step{Method: "OPTIONS", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	ok := types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "OPTIONS"}
	require.NoError(t, uas.Send(ctx, ok))
	ok.Retransmit = true
	require.NoError(t, uas.Send(ctx, ok))

	read := func() []byte {
		t.Helper()
		buf := make([]byte, 65535)
		require.NoError(t, peer.SetReadDeadline(time.Now().Add(5*time.Second)))
		n, _, err := peer.ReadFrom(buf)
		require.NoError(t, err)
		return buf[:n]
	}
	first := read()
	require.True(t, bytes.HasPrefix(first, []byte("SIP/2.0 200")), "%s", first)
	require.True(t, bytes.Equal(first, read()), "the copy differs from the original")
}

// TestExpectRepeat: a @retransmit step at a receiver takes a repeat the
// transport read, a request the server transaction absorbed or a response
// the send dropped, oldest first, whether it came before the step or after.
func TestExpectRepeat(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uasAddr := freeUDPPort(t)
	uas := NewDiago("UAS")
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()
	uas.CountCopies()

	peerAddr := freeUDPPort(t)
	peer, err := net.ListenPacket("udp", peerAddr)
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()
	dst, err := net.ResolveUDPAddr("udp", uasAddr)
	require.NoError(t, err)

	options := types.Step{Method: "OPTIONS", Type: types.StepTypeSend}
	repeat := options
	repeat.Retransmit = true
	_, err = uas.Expect(ctx, repeat, 100*time.Millisecond)
	require.Error(t, err, "no repeat yet")

	wire := rawOptions(t, peerAddr, "z9hG4bK.repeat-test")
	for range 2 {
		_, err = peer.WriteTo(wire, dst)
		require.NoError(t, err)
	}
	_, err = uas.Expect(ctx, options, 5*time.Second)
	require.NoError(t, err)
	_, err = uas.Expect(ctx, repeat, 5*time.Second)
	require.NoError(t, err, "the repeat read before the step")

	go func() { _, _ = peer.WriteTo(wire, dst) }()
	_, err = uas.Expect(ctx, repeat, 5*time.Second)
	require.NoError(t, err, "a repeat read after the step began")
	_, err = uas.Expect(ctx, repeat, 100*time.Millisecond)
	require.Error(t, err, "each repeat is taken once")

	var repeats int
	for _, m := range uas.MessageLog() {
		if m.Retransmit {
			repeats++
		}
	}
	require.Equal(t, 2, repeats, "each repeat is logged once, for the audit to skip")
}

// rawOptions is an OPTIONS a raw socket at from sends.
func rawOptions(t *testing.T, from, branch string) []byte {
	t.Helper()
	req := sip.NewRequest(sip.OPTIONS, sip.Uri{Scheme: "sip", User: "uas", Host: "127.0.0.1"})
	host, port, _ := net.SplitHostPort(from)
	via := sip.ViaHeader{ProtocolName: "SIP", ProtocolVersion: "2.0", Transport: "UDP", Host: host, Params: sip.NewParams()}
	via.Port, _ = strconv.Atoi(port)
	via.Params.Add("branch", branch)
	req.AppendHeader(&via)
	req.AppendHeader(&sip.FromHeader{Address: sip.Uri{Scheme: "sip", User: "peer", Host: host}, Params: sip.NewParams()})
	req.From().Params.Add("tag", "peertag")
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: "uas", Host: "127.0.0.1"}, Params: sip.NewParams()})
	callID := sip.CallIDHeader(branch)
	req.AppendHeader(&callID)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: 7, MethodName: sip.OPTIONS})
	maxFwd := sip.MaxForwardsHeader(70)
	req.AppendHeader(&maxFwd)
	req.SetBody(nil)
	return []byte(req.String())
}

// TestCopyBindsToOriginal: a copy repeats the message its original step
// sent, and takes the repeat of what its original step received, not the
// last message of its kind: here a 200 on another fork branch came between.
func TestCopyBindsToOriginal(t *testing.T) {
	t.Parallel()

	invite := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", Host: "127.0.0.1"})
	via := sip.ViaHeader{ProtocolName: "SIP", ProtocolVersion: "2.0", Transport: "UDP", Host: "127.0.0.1", Params: sip.NewParams()}
	via.Params.Add("branch", "z9hG4bK.bind")
	invite.AppendHeader(&via)
	invite.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", Host: "127.0.0.1"}, Params: sip.NewParams()})
	invite.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: sip.INVITE})
	branch := func(tag string) *sip.Response {
		res := sip.NewResponseFromRequest(invite, 200, "OK", nil)
		res.To().Params.Add("tag", tag)
		return res
	}
	a, b := branch("a"), branch("b")

	c := newCall()
	c.sent = append(c.sent, &sentMsg{msg: a, step: -1})
	c.sent = append(c.sent, &sentMsg{msg: b, step: -1})
	c.sent[0].step, c.sent[1].step = 1, 2
	copyA := types.Step{StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE", Retransmit: true, RetransmitOf: 1}
	require.Same(t, a, c.sentOriginal(copyA).msg, "branch a's 200, not the later branch b's")

	// Two 200s on one key, told apart only by their body.
	d := NewDiago("UAC")
	other := a.Clone()
	other.SetBody([]byte("v=0\r\n"))
	c.received = map[int]uint64{1: d.wireHash(a)}
	require.True(t, c.repeatOf(&repeatMsg{msg: a, hash: d.wireHash(a)}, copyA))
	require.False(t, c.repeatOf(&repeatMsg{msg: b, hash: d.wireHash(b)}, copyA), "branch b's repeat is not branch a's")
	require.False(t, c.repeatOf(&repeatMsg{msg: other, hash: d.wireHash(other)}, copyA), "nor another 200 with the same key")
}

// TestCopyKeepsLocalSDP: a copy of an INVITE with SDP is the last sent for
// its step's assertions, but re-latches no offer: rejecting the INVITE later
// restores the description from before the original.
func TestCopyKeepsLocalSDP(t *testing.T) {
	t.Parallel()

	d := NewDiago("UAC")
	c := newCall()
	invite := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", Host: "127.0.0.1"})
	invite.AppendHeader(&sip.CSeqHeader{SeqNo: 2, MethodName: sip.INVITE})
	invite.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	invite.SetBody([]byte("v=0\r\no=- 1 2 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 0\r\n"))

	c.localNegotiatedSDP = []byte("before")
	d.captureLastSent(c, invite, nil)
	offer := c.sentOffers[sentOfferKey(invite)]
	require.Equal(t, []byte("before"), offer.before)

	d.setLastSent(c, invite.Clone(), nil, false)
	require.Equal(t, offer, c.sentOffers[sentOfferKey(invite)], "the copy leaves the original's offer as it was")
	require.Equal(t, requestCopyOf(invite), c.lastSentReq, "and is the last sent")
}

// TestSentByKeepsEarlierWrite: an original sipgo wrote before its step, the
// ACK to a non-2xx, keeps that time for its copies' delay.
func TestSentByKeepsEarlierWrite(t *testing.T) {
	t.Parallel()

	d := &Diago{}
	d.CountCopies()
	c := newCall()
	acked := time.Now().Add(-time.Second)
	require.NoError(t, d.sentBy(c, types.Step{Index: 3}, func() error {
		d.captureLastSentAt(c, sip.NewRequest(sip.ACK, sip.Uri{Scheme: "sip", Host: "127.0.0.1"}), nil, acked)
		return nil
	}))
	require.Equal(t, 3, c.sent[0].step)
	require.Equal(t, acked, c.sent[0].at)
}

// TestNoCopiesKeepsNothing: without copy tracking a call keeps no sent
// message.
func TestNoCopiesKeepsNothing(t *testing.T) {
	t.Parallel()

	d := NewDiago("UAC")
	c := newCall()
	req := sip.NewRequest(sip.OPTIONS, sip.Uri{Scheme: "sip", Host: "127.0.0.1"})
	require.NoError(t, d.sentBy(c, types.Step{Index: 1}, func() error {
		d.captureLastSent(c, req, nil)
		return nil
	}))
	require.Empty(t, c.sent)
}
