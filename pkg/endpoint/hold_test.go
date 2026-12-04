package endpoint

import (
	"context"
	"errors"
	"fmt"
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
		// Release the hold so the pair's cleanup can stop the endpoint.
		c := p.UAC.currentCall
		c.holdMu.Lock()
		if h := c.hold; h != nil {
			h.cancel()
		}
		c.holdMu.Unlock()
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
		held := c.acquireSend()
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
	c.sentAt = start                                             // the play was due to end
	c.startHold(c.holdGeneration(), tone440, w, start, 0, false) // and ends with a hold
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

// TestPlayHoldNotAfterEnd: a BYE during a playback that would hold leaves no
// hold when it ends: a single play, one of several repeats, or a play queued
// behind another that takes the slot after the BYE.
func TestPlayHoldNotAfterEnd(t *testing.T) {
	t.Parallel()
	for name, play := range map[string]func(context.Context, *pair) error{
		"play": func(ctx context.Context, p *pair) error {
			return p.UAC.PlayAudio(ctx, tone440, sipaudio.Playback{Hold: true})
		},
		"repeats": func(ctx context.Context, p *pair) error {
			return p.UAC.PlayAudio(ctx, tone440, sipaudio.Playback{Count: 2, Gap: 200 * time.Millisecond, Hold: true})
		},
		"queued play": func(ctx context.Context, p *pair) error {
			first := make(chan error, 1)
			go func() { first <- p.UAC.PlayAudio(ctx, tone440, sipaudio.Playback{}) }()
			require.Eventually(t, func() bool {
				c := p.UAC.currentCall
				if !c.sendMu.TryLock() {
					return true
				}
				c.sendMu.Unlock()
				return false
			}, 5*time.Second, time.Millisecond, "the first play holds the slot")
			err := p.UAC.PlayAudio(ctx, tone440, sipaudio.Playback{Hold: true})
			return errors.Join(err, <-first)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p := newMediaPair(t, ctx)
			sent := &sentRTP{}
			p.UAC.SetRTPObserver(sent)
			played := make(chan error, 1)
			go func() { played <- play(ctx, p) }()
			awaitSent(t, sent, 10)
			require.NoError(t, p.UAS.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "BYE", Type: types.StepTypeSend}))
			_, err := p.UAC.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			<-played
			assert.False(t, p.UAC.currentCall.holding())
			p.UAC.currentCall.holdMu.Lock()
			defer p.UAC.currentCall.holdMu.Unlock()
			assert.Nil(t, p.UAC.currentCall.hold)
		})
	}
}

// TestHoldReplacedStops: a hold started while another sends cancels it, so
// the endpoint's stop, which waits for the latest hold only, returns.
func TestHoldReplacedStops(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, _ := heldPair(t, ctx, 0)
	c := p.UAC.currentCall
	w, _ := c.currentWriter()
	c.startHold(c.holdGeneration(), tone440, w, time.Now().Add(sendWait), 0, true)
	stopped := make(chan error, 1)
	go func() { stopped <- p.UAC.Stop() }()
	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return")
	}
}

// TestPlayHoldNothingSent: a play whose window had already closed sends no
// frame and starts no hold.
func TestPlayHoldNothingSent(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	sent := &sentRTP{}
	p.UAC.SetRTPObserver(sent)
	expired, stop := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer stop()
	_ = p.UAC.PlayAudio(expired, tone440, sipaudio.Playback{Hold: true})
	assert.False(t, p.UAC.currentCall.holding())
	assert.Zero(t, sent.count())
}

// TestPlayWAVSentOn: playWAVEncoded returns the writer its last frame went
// out on: not one a codec change put in place after it, nor any when it sent
// none.
func TestPlayWAVSentOn(t *testing.T) {
	t.Parallel()
	g711 := func(_ *media.RTPPacketWriter, pt uint8) (frameEncoder, error) { return g711Encoder(pt) }
	sink1, sink2 := &writeCapture{}, &writeCapture{}
	w1, w2 := media.NewRTPPacketWriter(sink1, media.CodecAudioUlaw), media.NewRTPPacketWriter(sink2, media.CodecAudioAlaw)
	// The codec changes once every frame is out, before the play sees EOF.
	current := func() (*media.RTPPacketWriter, uint8) {
		sink1.mu.Lock()
		defer sink1.mu.Unlock()
		if len(sink1.hdrs) == toneFrames {
			return w2, media.CodecAudioAlaw.PayloadType
		}
		return w1, media.CodecAudioUlaw.PayloadType
	}
	_, last, err := playWAVEncoded(context.Background(), time.Now(), tone440, 1, sendShape{}, current, g711)
	require.NoError(t, err)
	assert.Same(t, w1, last)
	assert.Empty(t, sink2.hdrs)

	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	_, last, err = playWAVEncoded(expired, time.Now(), tone440, 1, sendShape{}, func() (*media.RTPPacketWriter, uint8) {
		return w1, media.CodecAudioUlaw.PayloadType
	}, g711)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Nil(t, last)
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
	c.startHold(c.holdGeneration(), tone440, &media.RTPPacketWriter{}, time.Now().Add(sendWait), 0, false)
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
			// A hold from a gap starts where the next repeat would have.
			require.Eventually(t, p.UAC.currentCall.holding, 2*time.Second, 5*time.Millisecond)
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

// TestPlayHoldConcurrentSends: two sends that end a hold together go out one
// after the other on the stream's schedule: the second never goes on from the
// hold the first ended, so no frame is due before one already sent, and audio
// after DTMF starts a talkspurt.
func TestPlayHoldConcurrentSends(t *testing.T) {
	t.Parallel()
	for name, second := range map[string]func(context.Context, *pair) error{
		"two plays":     func(ctx context.Context, p *pair) error { return p.UAC.PlayAudio(ctx, tone440, sipaudio.Playback{}) },
		"play and DTMF": func(ctx context.Context, p *pair) error { return p.UAC.SendDTMF(ctx, "1") },
	} {
		for i := range 10 {
			t.Run(fmt.Sprintf("%s %d", name, i), func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				p, sent := heldPair(t, ctx, 0)
				n := sent.count()
				errs := make(chan error, 2)
				go func() { errs <- p.UAC.PlayAudio(ctx, tone440, sipaudio.Playback{}) }()
				go func() { errs <- second(ctx, p) }()
				require.NoError(t, <-errs)
				require.NoError(t, <-errs)

				sent.mu.Lock()
				defer sent.mu.Unlock()
				assertSentOnTime(t, sent.at[n:], sent.due[n:])
				for j := n; j < len(sent.hdrs); j++ {
					assert.False(t, sent.due[j].Before(sent.due[j-1]), "packet %d is due before the one sent before it", j)
					if sent.hdrs[j].PayloadType == 0 && sent.hdrs[j-1].PayloadType != 0 {
						assert.True(t, sent.hdrs[j].Marker, "audio packet %d after DTMF starts a talkspurt", j)
					}
				}
			})
		}
	}
}

// TestPlayHoldAfterBYE: a playback that starts after the call's BYE starts
// no hold, and one after the next initial INVITE does.
func TestPlayHoldAfterBYE(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	require.NoError(t, p.UAS.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "BYE", Type: types.StepTypeSend}))
	_, err := p.UAC.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	playCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	_ = p.UAC.PlayAudio(playCtx, tone440, sipaudio.Playback{Hold: true})
	assert.False(t, p.UAC.currentCall.holding())

	p.UAC.currentCall.reopenHolds() // as a new initial INVITE does
	playCtx, stop = context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	_ = p.UAC.PlayAudio(playCtx, tone440, sipaudio.Playback{Hold: true})
	assert.True(t, p.UAC.currentCall.holding())
}

// TestPlayHoldGapLeavesCN: when the window closes in a gap between repeats,
// comfort noise fills the rest of the gap and the hold starts where the next
// repeat would have.
func TestPlayHoldGapLeavesCN(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx, withUAC(types.Participant{CN: true, SendCN: true}), withUAS(types.Participant{CN: true}))
	sent := &sentRTP{}
	p.UAC.SetRTPObserver(sent)
	playCtx, stop := context.WithTimeout(ctx, 1700*time.Millisecond)
	defer stop()
	_ = p.UAC.PlayAudio(playCtx, tone440, sipaudio.Playback{Count: 2, Gap: time.Second, Hold: true})
	cut := time.Now()
	require.Eventually(t, func() bool {
		sent.mu.Lock()
		defer sent.mu.Unlock()
		return len(sent.hdrs) > 0 && sent.hdrs[len(sent.hdrs)-1].PayloadType == 0 && sent.at[len(sent.at)-1].After(cut)
	}, 5*time.Second, 5*time.Millisecond, "the hold sends")
	sent.mu.Lock()
	defer sent.mu.Unlock()
	cn := 0
	for i, h := range sent.hdrs {
		if h.PayloadType == cnPayloadType && sent.at[i].After(cut.Add(cnInterval)) {
			cn++
		}
	}
	assert.Positive(t, cn, "comfort noise a CN interval after the window closed, before the hold")
}

// TestPlayHoldReInviteAfterBYE: an in-dialog INVITE that arrives after the
// call's BYE does not turn holds back on.
func TestPlayHoldReInviteAfterBYE(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	require.NoError(t, p.UAC.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend}))
	_, err := p.UAS.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, p.UAC.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	_, err = p.UAS.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	playCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	_ = p.UAS.PlayAudio(playCtx, tone440, sipaudio.Playback{Hold: true})
	assert.False(t, p.UAS.currentCall.holding())
}
