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

// TestRetransmitIsByteIdentical: @retransmit writes the request again byte
// for byte, outside the client transaction. A raw socket compares the
// datagrams as sent.
func TestRetransmitIsByteIdentical(t *testing.T) {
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

	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		Retransmit: 2, RetransmitDelay: time.Millisecond,
	}))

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

	// The copies go out in the background; the log entry follows each write.
	require.Eventually(t, func() bool {
		var outbound, copies int
		for _, m := range uac.MessageLog() {
			if m.Direction == "outbound" && m.Method == "INVITE" {
				outbound++
				if m.Retransmit {
					copies++
				}
			}
		}
		return outbound == 3 && copies == 2
	}, 5*time.Second, 5*time.Millisecond, "copies are logged, flagged so the audit skips them")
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

	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		Retransmit: 1, RetransmitDelay: time.Millisecond,
	}))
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
	send(100, "Trying", "") // the copy's answer: dropped
	send(183, "Session Progress", "1")
	send(183, "Session Progress", "2") // differs in RSeq: delivered
	send(486, "Busy Here", "")
	send(486, "Busy Here", "") // the copy's answer: dropped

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

// TestAwaitRetransmitsWaitsForCopies: AwaitRetransmits returns only once
// the background copy is written and logged. Hooks hold the writer and
// mark the wait, so nothing here depends on timing.
//
//nolint:paralleltest // sets retransmitHooks
func TestAwaitRetransmitsWaitsForCopies(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	peerAddr := freeUDPPort(t)
	peer, err := net.ListenPacket("udp", peerAddr)
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()

	writerReady, release, awaitEntered := make(chan struct{}), make(chan struct{}), make(chan struct{})
	retransmitHooks.beforeWrite = func() { close(writerReady); <-release }
	retransmitHooks.enterAwait = func() { close(awaitEntered) }
	t.Cleanup(func() { retransmitHooks.beforeWrite, retransmitHooks.enterAwait = nil, nil })

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return peerAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: freeUDPPort(t), Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "OPTIONS", Type: types.StepTypeSend,
		Retransmit: 1, RetransmitDelay: 0,
	}))
	<-writerReady

	done := make(chan error, 1)
	go func() { done <- uac.AwaitRetransmits() }()
	<-awaitEntered
	select {
	case <-done:
		t.Fatal("AwaitRetransmits returned while the copy was still pending")
	default:
	}
	close(release)
	require.NoError(t, <-done)

	var copies int
	for _, m := range uac.MessageLog() {
		if m.Retransmit {
			copies++
		}
	}
	require.Equal(t, 1, copies, "the copy is logged before AwaitRetransmits returns")
}

// TestStopEndsRetransmits: a copy writer still in its delay ends with the
// endpoint, and Stop returns only after it has, so no copy is written
// through the client Stop closes.
func TestStopEndsRetransmits(t *testing.T) {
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

	// The step's context outlives the endpoint; only Stop ends the copy.
	require.NoError(t, uac.Send(context.Background(), types.Step{
		From: "UAC", To: "UAS", Method: "OPTIONS", Type: types.StepTypeSend,
		Retransmit: 1, RetransmitDelay: time.Hour,
	}))
	require.NoError(t, uac.Stop())

	done := make(chan error, 1)
	go func() { done <- uac.AwaitRetransmits() }()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled, "the copy ended with the endpoint, unwritten")
	case <-ctx.Done():
		t.Fatal("the copy writer outlived Stop")
	}
}
