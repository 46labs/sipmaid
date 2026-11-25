package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sipaudio "github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/types"
)

const (
	tone440    = "../../audio/tone-440.wav"
	toneFrames = 75 // tone-440.wav: 1.5 s of 20 ms frames
)

func (s *sentRTP) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.hdrs)
}

func awaitSent(t *testing.T, s *sentRTP, n int) {
	t.Helper()
	require.Eventually(t, func() bool { return s.count() >= n }, 10*time.Second, 5*time.Millisecond, "%d packets sent", n)
}

// heldPair is a media pair whose UAC played tone440 with Hold, cut after cut
// when it is above zero, and has sent 10 held packets since.
func heldPair(t *testing.T, ctx context.Context, cut time.Duration, opts ...pairOpt) (*pair, *sentRTP) {
	t.Helper()
	p := newMediaPair(t, ctx, opts...)
	sent := &sentRTP{}
	p.UAC.SetRTPObserver(sent)
	playCtx, stop := ctx, context.CancelFunc(func() {})
	if cut > 0 {
		playCtx, stop = context.WithTimeout(ctx, cut)
	}
	defer stop()
	_ = p.UAC.PlayAudio(playCtx, tone440, sipaudio.Playback{Hold: true})
	awaitSent(t, sent, sent.count()+10)
	require.True(t, p.UAC.currentCall.holding())
	return p, sent
}

// TestPlayHold: the play after a hold continues its stream: one SSRC, the
// next sequence number, 160 samples on, due 20 ms later, the marker on the
// first packet only. Also when the window cut the held play.
func TestPlayHold(t *testing.T) {
	t.Parallel()
	for name, cut := range map[string]time.Duration{"whole play": 0, "cut by the window": 500 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p, sent := heldPair(t, ctx, cut)
			require.NoError(t, p.UAC.PlayAudio(ctx, tone440, sipaudio.Playback{}))
			assert.False(t, p.UAC.currentCall.holding())

			sent.mu.Lock()
			defer sent.mu.Unlock()
			h := sent.hdrs
			assert.True(t, h[0].Marker)
			for i := 1; i < len(h); i++ {
				assert.Equal(t, h[i-1].SSRC, h[i].SSRC, "packet %d", i)
				assert.Equal(t, h[i-1].SequenceNumber+1, h[i].SequenceNumber, "packet %d", i)
				assert.Equal(t, h[i-1].Timestamp+160, h[i].Timestamp, "packet %d", i)
				assert.False(t, h[i].Marker, "packet %d", i)
				assert.Equal(t, 20*time.Millisecond, sent.due[i].Sub(sent.due[i-1]), "packet %d", i)
			}
			assertSentOnTime(t, sent.at, sent.due)
		})
	}
}

// TestPlayHoldEnds: DTMF, a re-INVITE that moves the stream, a BYE either way
// and the endpoint's stop each end a hold.
func TestPlayHoldEnds(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(context.Context, *pair) error{
		"DTMF": func(ctx context.Context, p *pair) error { return p.UAC.SendDTMF(ctx, "1") },
		"new writer": func(_ context.Context, p *pair) error {
			p.reInvite(types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}, 200)
			return nil
		},
		"BYE sent": func(ctx context.Context, p *pair) error {
			return p.UAC.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend})
		},
		"BYE received": func(ctx context.Context, p *pair) error {
			if err := p.UAS.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "BYE", Type: types.StepTypeSend}); err != nil {
				return err
			}
			_, err := p.UAC.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
			return err
		},
		"stop": func(_ context.Context, p *pair) error { return p.UAC.Stop() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p, _ := heldPair(t, ctx, 0)
			require.NoError(t, end(ctx, p))
			require.Eventually(t, func() bool { return !p.UAC.currentCall.holding() }, 5*time.Second, 5*time.Millisecond)
		})
	}
}

// TestPlayHoldNoCN: comfort noise owes nothing while a hold sends audio.
func TestPlayHoldNoCN(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, sent := heldPair(t, ctx, 0, withUAC(types.Participant{CN: true, SendCN: true}), withUAS(types.Participant{CN: true}))
	awaitSent(t, sent, toneFrames+25)
	require.NoError(t, p.UAC.PlayAudio(ctx, tone440, sipaudio.Playback{}))
	sent.mu.Lock()
	defer sent.mu.Unlock()
	for i, h := range sent.hdrs {
		assert.NotEqual(t, uint8(cnPayloadType), h.PayloadType, "packet %d", i)
	}
}
