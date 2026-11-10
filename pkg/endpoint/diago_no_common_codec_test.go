package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestAnswerWithNoCommonCodec: a codec=pcmu UAS offered PCMA only cannot
// answer the INVITE (pee #1289). A scripted 200 fails its step and sends
// nothing unless @allow_illegal; a 180, which carries no answer, and a 488
// go out.
func TestAnswerWithNoCommonCodec(t *testing.T) {
	t.Parallel()

	invite := func(t *testing.T) (*pair, context.Context) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		t.Cleanup(cancel)
		p := newPair(t, ctx, withUAC(types.Participant{Codec: "pcma"}), withUAS(types.Participant{Codec: "pcmu"}))
		require.NoError(t, p.UAC.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
		_, err := p.UAS.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
		require.NoError(t, err)
		return p, ctx
	}

	t.Run("200 fails", func(t *testing.T) {
		t.Parallel()

		p, ctx := invite(t)
		err := p.UAS.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
		require.ErrorContains(t, err, "the offer carries PCMA, telephone-event, none of this participant's codecs (PCMU)")
		_, err = p.UAC.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 500*time.Millisecond)
		require.Error(t, err, "no 200 reaches the UAC")
	})

	t.Run("@allow_illegal sends the 200", func(t *testing.T) {
		t.Parallel()

		p, ctx := invite(t)
		require.NoError(t, p.UAS.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse, AllowIllegal: true}))
		_, err := p.UAC.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
		require.NoError(t, err)
	})

	t.Run("180 and 488 go out", func(t *testing.T) {
		t.Parallel()

		p, ctx := invite(t)
		require.NoError(t, p.UAS.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse}))
		_, err := p.UAC.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second)
		require.NoError(t, err)
		require.NoError(t, p.UAS.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 488, Method: "Not Acceptable Here", Type: types.StepTypeResponse}))
		_, err = p.UAC.Expect(ctx, types.Step{StatusCode: 488, Type: types.StepTypeResponse}, 5*time.Second)
		require.NoError(t, err)
	})
}
