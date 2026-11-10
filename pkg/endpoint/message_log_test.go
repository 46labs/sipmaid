package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLastMessage: a call's last-message time moves with its own log only,
// so a busy call on the same socket does not hold up another call's audit.
func TestLastMessage(t *testing.T) {
	t.Parallel()

	a, b := newCall(), newCall()
	defer a.media.stop(func() {})
	defer b.media.stop(func() {})
	sa, sb := &Session{c: a}, &Session{c: b}
	assert.True(t, sa.LastMessage().IsZero(), "nothing logged yet")

	before := time.Now()
	a.mu.Lock()
	a.logMessage(LoggedMessage{Direction: "inbound", Method: "BYE"})
	a.mu.Unlock()
	assert.False(t, sa.LastMessage().Before(before))
	assert.Len(t, sa.MessageLog(), 1)
	assert.True(t, sb.LastMessage().IsZero(), "another call's log does not move it")
}

// TestAwaitFinal: the wait ends on a final for its own request only, keyed
// by branch, CSeq and method: a CANCEL shares its INVITE's branch.
func TestAwaitFinal(t *testing.T) {
	t.Parallel()

	c := newCall()
	defer c.media.stop(func() {})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	invite := RequestCopy{Branch: "z9hG4bK-1", CSeq: 1, Method: "INVITE"}
	cancelReq := RequestCopy{Branch: "z9hG4bK-1", CSeq: 1, Method: "CANCEL"}

	done := make(chan error, 1)
	go func() { done <- c.awaitFinal(ctx, cancelReq) }()
	c.mu.Lock()
	c.noteFinal(invite)
	c.mu.Unlock()
	short, cancelShort := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancelShort()
	require.ErrorIs(t, c.awaitFinal(short, cancelReq), context.DeadlineExceeded, "the INVITE's final is not the CANCEL's")

	c.mu.Lock()
	c.noteFinal(cancelReq)
	c.mu.Unlock()
	require.NoError(t, <-done)
	require.NoError(t, c.awaitFinal(ctx, invite))
}

// TestResponseCopyOf: a response carries the identity of the request it
// answers; one with another CSeq names another request.
func TestResponseCopyOf(t *testing.T) {
	t.Parallel()

	req := sip.NewRequest(sip.BYE, sip.Uri{Scheme: "sip", User: "uas", Host: "127.0.0.1"})
	via := sip.ViaHeader{ProtocolName: "SIP", ProtocolVersion: "2.0", Transport: "UDP", Host: "127.0.0.1", Port: 5060, Params: sip.NewParams()}
	via.Params.Add("branch", "z9hG4bK-bye")
	req.AppendHeader(&via)
	req.AppendHeader(&sip.FromHeader{Address: sip.Uri{Scheme: "sip", User: "uac", Host: "127.0.0.1"}, Params: sip.NewParams()})
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: "uas", Host: "127.0.0.1"}, Params: sip.NewParams()})
	callID := sip.CallIDHeader("response-copy")
	req.AppendHeader(&callID)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: 2, MethodName: sip.BYE})

	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	assert.Equal(t, requestCopyOf(req), responseCopyOf(res))

	res.CSeq().SeqNo = 3
	assert.NotEqual(t, requestCopyOf(req), responseCopyOf(res))
}
