package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestAwaitFinalBye: a BYE's wait runs until its final response arrives,
// and a non-2xx final ends it as a 2xx does.
func TestAwaitFinalBye(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newPair(t, ctx, answered())

	require.NoError(t, p.UAC.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend}))
	bye := p.UAC.LastRequestCopy(true)
	require.Equal(t, "BYE", bye.Method)
	require.NotEmpty(t, bye.Branch)
	_, err := p.UAS.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	short, cancelShort := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancelShort()
	require.ErrorIs(t, p.UAC.AwaitFinal(short, bye), context.DeadlineExceeded, "no final yet")

	require.NoError(t, p.UAS.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 481, Type: types.StepTypeResponse, ExpectedCSeqMethod: "BYE"}))
	wait, cancelWait := context.WithTimeout(ctx, 5*time.Second)
	defer cancelWait()
	require.NoError(t, p.UAC.AwaitFinal(wait, bye))
}

// TestAwaitFinalCancel: a CANCEL's 200 ends the wait on the CANCEL, which
// shares its INVITE's branch.
func TestAwaitFinalCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newPair(t, ctx)

	require.NoError(t, p.UAC.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	invite := p.UAC.LastRequestCopy(true)
	_, err := p.UAS.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	require.NoError(t, p.UAC.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "CANCEL", Type: types.StepTypeSend}))
	cancelReq := p.UAC.LastRequestCopy(true)
	require.Equal(t, "CANCEL", cancelReq.Method)
	require.Equal(t, invite.Branch, cancelReq.Branch)
	wait, cancelWait := context.WithTimeout(ctx, 5*time.Second)
	defer cancelWait()
	require.NoError(t, p.UAC.AwaitFinal(wait, cancelReq))
}
