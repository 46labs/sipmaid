package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/emiago/diago/media"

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

// TestPlayHoldStopWithCN: with comfort noise on, the endpoint's stop ends a
// hold whose slot the CN goroutine is waiting for, and returns.
func TestPlayHoldStopWithCN(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, _ := heldPair(t, ctx, 0, withUAC(types.Participant{CN: true, SendCN: true}), withUAS(types.Participant{CN: true}))
	stopped := make(chan error, 1)
	go func() { stopped <- p.UAC.Stop() }()
	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return")
	}
}

// TestHoldStartedWhileASendWaits: a hold started while a send waits for the
// slot sends nothing, and the send takes the slot and goes on from it.
func TestHoldStartedWhileASendWaits(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	sent := &sentRTP{}
	p.UAC.SetRTPObserver(sent)
	c := p.UAC.currentCall

	c.sendMu.Lock() // a play under way
	acquired := make(chan *heldStream, 1)
	go func() {
		held, _ := c.acquireSend()
		c.sendMu.Unlock()
		acquired <- held
	}()
	require.Eventually(t, func() bool {
		c.holdMu.Lock()
		defer c.holdMu.Unlock()
		return c.sendsWaiting == 1
	}, 5*time.Second, time.Millisecond)
	w, _ := c.currentWriter()
	start := time.Now().Add(sendWait)
	c.startHold(c.holdGen, tone440, w, start, 0, false) // the play ends with a hold
	c.sendMu.Unlock()

	select {
	case held := <-acquired:
		require.NotNil(t, held)
		assert.True(t, held.resumable)
		assert.Equal(t, start, held.end)
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting send did not take the slot")
	}
	assert.Never(t, func() bool { return sent.count() > 0 }, 200*time.Millisecond, 10*time.Millisecond, "the hold sent")
	assert.False(t, c.holding())
}

// TestPlayHoldNotAfterEnd: a BYE or CANCEL during a play that would hold, or
// a failed initial INVITE, leaves no hold when the play ends.
func TestPlayHoldNotAfterEnd(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	sent := &sentRTP{}
	p.UAC.SetRTPObserver(sent)
	played := make(chan error, 1)
	go func() { played <- p.UAC.PlayAudio(ctx, tone440, sipaudio.Playback{Hold: true}) }()
	awaitSent(t, sent, 10)
	require.NoError(t, p.UAS.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "BYE", Type: types.StepTypeSend}))
	_, err := p.UAC.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	<-played
	assert.False(t, p.UAC.currentCall.holding())
	p.UAC.currentCall.holdMu.Lock()
	defer p.UAC.currentCall.holdMu.Unlock()
	assert.Nil(t, p.UAC.currentCall.hold)
}

// TestPlayHoldEarlyMediaRejected: a hold on early media ends when the initial
// INVITE fails, on the side that sends the final response and on the side
// that receives it.
func TestPlayHoldEarlyMediaRejected(t *testing.T) {
	t.Parallel()
	for _, holder := range []string{"UAS", "UAC"} {
		t.Run(holder, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			uacAddr, uasAddr := freeUDPPort(t), freeUDPPort(t)
			uas := NewDiago("UAS")
			uas.SetTargetResolver(func(string) string { return uacAddr })
			require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
			t.Cleanup(func() { _ = uas.Stop() })
			uac := NewDiago("UAC")
			uac.SetTargetResolver(func(string) string { return uasAddr })
			require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
			t.Cleanup(func() { _ = uac.Stop() })

			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
			_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 183, Method: "Session Progress", Type: types.StepTypeResponse,
				SDP: &types.SDPConfig{Preview: true}}))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 183, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)
			require.Eventually(t, func() bool { return uas.RTPReady() && uac.RTPReady() }, 5*time.Second, 5*time.Millisecond)

			d := uas
			if holder == "UAC" {
				d = uac
			}
			sent := &sentRTP{}
			d.SetRTPObserver(sent)
			playCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
			defer stop()
			_ = d.PlayAudio(playCtx, tone440, sipaudio.Playback{Hold: true})
			awaitSent(t, sent, sent.count()+5)
			require.True(t, d.currentCall.holding())

			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 486, Method: "Busy Here", Type: types.StepTypeResponse}))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 486, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)
			require.Eventually(t, func() bool { return !d.currentCall.holding() }, 5*time.Second, 5*time.Millisecond)
		})
	}
}

// TestHoldOnlyOnItsWriter: a hold whose writer is no longer the call's sends
// nothing and leaves no stream to go on from.
func TestHoldOnlyOnItsWriter(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	sent := &sentRTP{}
	p.UAC.SetRTPObserver(sent)
	c := p.UAC.currentCall
	c.holdMu.Lock()
	gen := c.holdGen
	c.holdMu.Unlock()
	c.startHold(gen, tone440, &media.RTPPacketWriter{}, time.Now().Add(sendWait), 0, false)
	require.Eventually(t, func() bool { return !c.holding() }, 5*time.Second, 5*time.Millisecond)
	held := c.endHold()
	require.NotNil(t, held)
	assert.False(t, held.resumable)
	assert.Zero(t, sent.count())
}

// TestPlayHoldRepeats: with repeats and a gap, a window that cuts a repeat
// before the last holds from it, and one that closes in a gap holds from
// where the next repeat would have started, as a talkspurt.
func TestPlayHoldRepeats(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		cut    time.Duration
		marker bool
	}{
		{"cut in the first repeat", 500 * time.Millisecond, false},
		{"cut in the gap", 1700 * time.Millisecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p := newMediaPair(t, ctx)
			sent := &sentRTP{}
			p.UAC.SetRTPObserver(sent)
			playCtx, stop := context.WithTimeout(ctx, tc.cut)
			defer stop()
			_ = p.UAC.PlayAudio(playCtx, tone440, sipaudio.Playback{Count: 2, Gap: time.Second, Hold: true})
			n := sent.count()
			require.True(t, p.UAC.currentCall.holding())
			awaitSent(t, sent, n+5)

			sent.mu.Lock()
			defer sent.mu.Unlock()
			prev, first := sent.hdrs[n-1], sent.hdrs[n]
			assert.Equal(t, prev.SSRC, first.SSRC)
			assert.Equal(t, prev.SequenceNumber+1, first.SequenceNumber)
			assert.Equal(t, tc.marker, first.Marker)
			if tc.marker {
				assert.Greater(t, first.Timestamp-prev.Timestamp, uint32(160), "the clock ran through the gap")
			} else {
				assert.Equal(t, prev.Timestamp+160, first.Timestamp)
			}
		})
	}
}
