//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// opusOn102 is an offer of opus on payload type 102, as FreeSWITCH makes
// one, where diago's own opus is 96.
const opusOn102 = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n" +
	"m=audio 40000 RTP/AVP 102 101\r\na=rtpmap:102 opus/48000/2\r\na=rtpmap:101 telephone-event/8000\r\na=fmtp:101 0-15\r\n"

// TestAnswerOpusOnOfferType: a codec=opus UAS offered opus on 102 answers
// opus on 102, to an initial INVITE and to a re-INVITE (pee #1339).
func TestAnswerOpusOnOfferType(t *testing.T) {
	offerStep := types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: opusOn102}}
	answer := func(t *testing.T, ctx context.Context, p *pair) string {
		t.Helper()
		_, err := p.UAS.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
		require.NoError(t, err)
		require.NoError(t, p.UAS.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
		_, err = p.UAC.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
		require.NoError(t, err)
		return string(p.UAC.LastReceivedBody())
	}

	t.Run("initial INVITE", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		p := newPair(t, ctx, withUAC(types.Participant{Codec: "opus"}), withUAS(types.Participant{Codec: "opus"}))
		require.NoError(t, p.UAC.Send(ctx, offerStep))
		body := answer(t, ctx, p)
		assert.Contains(t, body, "RTP/AVP 102")
		assert.Contains(t, body, "a=rtpmap:102 opus/48000/2")
	})

	t.Run("re-INVITE", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		p := newPair(t, ctx, withUAC(types.Participant{Codec: "opus"}), withUAS(types.Participant{Codec: "opus"}), rtpArmed())
		require.Contains(t, string(p.UAC.LastReceivedBody()), "a=rtpmap:96 opus/48000/2", "the call starts on diago's 96")
		require.NoError(t, p.UAC.Send(ctx, offerStep))
		body := answer(t, ctx, p)
		assert.Contains(t, body, "a=rtpmap:102 opus/48000/2")
		assert.NotContains(t, body, "a=rtpmap:96 opus")
	})
}
