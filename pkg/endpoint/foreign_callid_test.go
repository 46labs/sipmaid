package endpoint

import (
	"net"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestForeignCallIDGets481: an in-dialog request whose Call-ID none of the
// call's dialogs carries, such as a BYE from a call a previous scenario left
// on the port, is answered 481 (RFC 3261 §12.2.2), logged Auto so the audit
// skips it, and never reaches a step: the step's BYE is the call's own. Such
// an ACK is logged Auto and dropped.
func TestForeignCallIDGets481(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	uasAddr := freeUDPPort(t)
	uas := NewDiago("UAS")
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()

	peerAddr := freeUDPPort(t)
	peer, err := net.ListenPacket("udp", peerAddr)
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()
	dst, err := net.ResolveUDPAddr("udp", uasAddr)
	require.NoError(t, err)

	send := func(method sip.RequestMethod, callID, branch, toTag string, cseq uint32) {
		t.Helper()
		req := sip.NewRequest(method, sip.Uri{Scheme: "sip", User: "uas", Host: "127.0.0.1"})
		host, port, _ := net.SplitHostPort(peerAddr)
		via := sip.ViaHeader{ProtocolName: "SIP", ProtocolVersion: "2.0", Transport: "UDP", Host: host, Params: sip.NewParams()}
		via.Port, _ = strconv.Atoi(port)
		via.Params.Add("branch", branch)
		req.AppendHeader(&via)
		req.AppendHeader(&sip.FromHeader{Address: sip.Uri{Scheme: "sip", User: "peer", Host: host}, Params: sip.NewParams()})
		req.From().Params.Add("tag", "peertag")
		to := &sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: "uas", Host: "127.0.0.1"}, Params: sip.NewParams()}
		if toTag != "" {
			to.Params.Add("tag", toTag)
		}
		req.AppendHeader(to)
		id := sip.CallIDHeader(callID)
		req.AppendHeader(&id)
		req.AppendHeader(&sip.CSeqHeader{SeqNo: cseq, MethodName: method})
		maxFwd := sip.MaxForwardsHeader(70)
		req.AppendHeader(&maxFwd)
		req.AppendHeader(&sip.ContactHeader{Address: sip.Uri{Scheme: "sip", User: "peer", Host: host, Port: via.Port}})
		req.SetBody(nil)
		_, err := peer.WriteTo([]byte(req.String()), dst)
		require.NoError(t, err)
	}
	// readFor returns the next response to method, skipping the 100 Trying
	// sipgo sends for the INVITE.
	readFor := func(method sip.RequestMethod) *sip.Response {
		t.Helper()
		buf := make([]byte, 65535)
		for {
			require.NoError(t, peer.SetReadDeadline(time.Now().Add(5*time.Second)))
			n, _, err := peer.ReadFrom(buf)
			require.NoError(t, err)
			msg, err := sip.ParseMessage(buf[:n])
			require.NoError(t, err)
			if res, ok := msg.(*sip.Response); ok && res.CSeq().MethodName == method {
				return res
			}
		}
	}

	send(sip.INVITE, "own-call", "z9hG4bK.invite", "", 1)
	_, err = uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	send(sip.ACK, "stale-call", "z9hG4bK.stale-ack", "staletag", 1)
	send(sip.BYE, "stale-call", "z9hG4bK.stale-bye", "staletag", 2)
	res := readFor(sip.BYE)
	require.Equal(t, 481, res.StatusCode)
	require.Equal(t, "stale-call", res.CallID().Value())

	send(sip.BYE, "own-call", "z9hG4bK.own-bye", "owntag", 2)
	_, err = uas.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.Equal(t, RequestCopy{Branch: "z9hG4bK.own-bye", CSeq: 2, Method: "BYE"}, uas.LastRequestCopy(false),
		"the step's BYE is the call's own, not the stale one")

	auto := func() []string {
		var out []string
		for _, m := range uas.MessageLog() {
			if m.Auto {
				out = append(out, m.Direction+" "+m.Method+strconv.Itoa(m.Status))
			}
		}
		slices.Sort(out)
		return out
	}
	want := []string{"inbound ACK0", "inbound BYE0", "outbound 481"}
	require.Eventually(t, func() bool { return slices.Equal(auto(), want) }, 5*time.Second, 5*time.Millisecond,
		"the stale ACK, BYE and 481 are logged Auto, got %v", auto())
	for _, m := range uas.MessageLog() {
		require.False(t, m.Method == "ACK" && !m.Auto, "the stale ACK is not logged for the audit")
	}
}

// TestOwnsCallIDAfterPromote: once a non-primary fork branch is promoted,
// AllDialogs hides it and the root, yet the call still owns their Call-ID.
func TestOwnsCallIDAfterPromote(t *testing.T) {
	t.Parallel()

	m := dialog.NewManager()
	m.Set("call")
	callID := m.EnsureBranch("call", "primary").Identity().CallID
	m.EnsureBranch("call", "answered")
	m.Promote("call", "answered")

	require.Empty(t, m.AllDialogs(), "the promoted branch and the root are hidden")
	require.True(t, ownsCallID(m, callID))
	require.False(t, ownsCallID(m, "another-call"))
}
