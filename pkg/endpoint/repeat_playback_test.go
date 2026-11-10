package endpoint

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sipaudio "github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/types"
)

// sentRTP keeps the header and time of each RTP packet written.
type sentRTP struct {
	mu   sync.Mutex
	hdrs []rtp.Header
	at   []time.Time
	due  []time.Time // declared by the sender; a stall does not move it
}

func (s *sentRTP) OnRTPRead(*rtp.Packet, time.Time) {}

func (s *sentRTP) OnRTPWrite(pkt *rtp.Packet, ts time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hdrs = append(s.hdrs, pkt.Header)
	s.at = append(s.at, ts)
	s.due = append(s.due, declaredDue(pkt.SSRC))
}

// stallingSent is a sentRTP whose write of packet stallAt blocks for stall,
// as a process that stops running for that long does.
type stallingSent struct {
	sentRTP
	stallAt int
	stall   time.Duration
}

func (s *stallingSent) OnRTPWrite(pkt *rtp.Packet, ts time.Time) {
	s.mu.Lock()
	n := len(s.hdrs)
	s.mu.Unlock()
	if n == s.stallAt {
		time.Sleep(s.stall)
	}
	s.sentRTP.OnRTPWrite(pkt, ts)
}

// TestPlayRepeats: back to back the repeats are one talkspurt, timestamps
// advancing a frame a packet and packets 20 ms apart; with a gap each repeat
// starts a talkspurt whose timestamp jumps by the pause.
func TestPlayRepeats(t *testing.T) {
	t.Parallel()

	const frames, frame = 75, 160 // tone-440.wav: 1.5 s of 20 ms frames at 8 kHz

	t.Run("back to back", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		p := newMediaPair(t, ctx)
		sent := &sentRTP{}
		p.UAC.SetRTPObserver(sent)
		require.NoError(t, p.UAC.PlayAudio(ctx, "../../audio/tone-440.wav", sipaudio.Playback{Count: 3}))
		require.Len(t, sent.hdrs, 3*frames)
		for i := 1; i < len(sent.hdrs); i++ {
			assert.Equal(t, sent.hdrs[i-1].Timestamp+frame, sent.hdrs[i].Timestamp, "packet %d", i)
			assert.False(t, sent.hdrs[i].Marker, "packet %d", i)
			assert.Equal(t, 20*time.Millisecond, sent.due[i].Sub(sent.due[i-1]), "packet %d is due a frame after the one before", i)
			assert.False(t, sent.at[i].Before(sent.due[i]), "packet %d goes out no earlier than due", i)
		}
	})
	t.Run("with a gap", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		const gap = 300 * time.Millisecond
		p := newMediaPair(t, ctx)
		sent := &sentRTP{}
		p.UAC.SetRTPObserver(sent)
		require.NoError(t, p.UAC.PlayAudio(ctx, "../../audio/tone-440.wav", sipaudio.Playback{Count: 2, Gap: gap}))
		require.Len(t, sent.hdrs, 2*frames)
		second := sent.hdrs[frames]
		assert.True(t, second.Marker, "the second repeat starts a talkspurt")
		jump := second.Timestamp - sent.hdrs[frames-1].Timestamp
		assert.GreaterOrEqual(t, jump, uint32(frame+int(gap.Seconds()*8000)))
		assert.Less(t, jump, uint32(frame+int((gap+100*time.Millisecond).Seconds()*8000)))
		slot := sent.due[frames].Sub(sent.due[frames-1])
		assert.GreaterOrEqual(t, slot, gap)
		assert.False(t, sent.at[frames].Before(sent.due[frames]), "the second repeat goes out no earlier than due")
		assert.InDelta(t, slot.Seconds()*8000, float64(jump), 64, "the RTP clock follows the schedule within 8 ms")
	})
	t.Run("a stall into a gap", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		const gap = 300 * time.Millisecond
		p := newMediaPair(t, ctx)
		sent := &stallingSent{stallAt: frames - 1, stall: 300 * time.Millisecond}
		p.UAC.SetRTPObserver(sent)
		require.NoError(t, p.UAC.PlayAudio(ctx, "../../audio/tone-440.wav", sipaudio.Playback{Count: 2, Gap: gap}))
		sent.mu.Lock()
		defer sent.mu.Unlock()
		require.Len(t, sent.hdrs, 2*frames)
		// The second play is due the first play, its last frame's 20 ms and
		// the gap after the first: its RTP timestamp follows the schedule,
		// not the wall clock the stall ran over.
		slot := time.Duration(frames+1)*20*time.Millisecond + gap
		assert.InDelta(t, slot.Seconds()*8000, float64(sent.hdrs[frames].Timestamp-sent.hdrs[0].Timestamp), 1, "the second play keeps its slot")
	})
	t.Run("a re-INVITE in a gap", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		p := newMediaPair(t, ctx)
		sent := &sentRTP{}
		p.UAC.SetRTPObserver(sent)
		done := make(chan error, 1)
		go func() {
			done <- p.UAC.PlayAudio(ctx, "../../audio/tone-440.wav", sipaudio.Playback{Count: 2, Gap: 2 * time.Second})
		}()
		require.Eventually(t, func() bool {
			sent.mu.Lock()
			defer sent.mu.Unlock()
			return len(sent.hdrs) == frames
		}, 5*time.Second, 5*time.Millisecond, "the first repeat sent")
		p.reInvite(types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}, 200)
		require.NoError(t, <-done)
		sent.mu.Lock()
		defer sent.mu.Unlock()
		require.Len(t, sent.hdrs, 2*frames)
		second := sent.hdrs[frames]
		assert.Equal(t, uint8(8), second.PayloadType, "the second repeat is on the new codec")
		assert.True(t, second.Marker, "and starts a talkspurt on the new writer")
	})
	t.Run("opus with a gap", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		const gap = 300 * time.Millisecond
		uac, _, _ := codecPair(t, ctx, "opus")
		sent := &sentRTP{}
		uac.SetRTPObserver(sent)
		require.NoError(t, uac.PlayAudio(ctx, "../../audio/tone-1khz.opus", sipaudio.Playback{Count: 2, Gap: gap}))
		sent.mu.Lock()
		defer sent.mu.Unlock()
		half := len(sent.hdrs) / 2
		require.Positive(t, half)
		second := sent.hdrs[half]
		assert.True(t, second.Marker, "the second repeat starts a talkspurt")
		jump := second.Timestamp - sent.hdrs[half-1].Timestamp
		assert.GreaterOrEqual(t, jump, uint32(gap.Seconds()*48000), "the RTP clock runs through the pause")
		slot := sent.due[half].Sub(sent.due[half-1])
		assert.False(t, sent.at[half].Before(sent.due[half]), "the second repeat goes out no earlier than due")
		assert.InDelta(t, slot.Seconds()*48000, float64(jump), 384, "the RTP clock follows the schedule within 8 ms")
	})
	t.Run("cancelled in a gap", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		p := newMediaPair(t, ctx)
		sent := &sentRTP{}
		p.UAC.SetRTPObserver(sent)
		playCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		err := p.UAC.PlayAudio(playCtx, "../../audio/tone-440.wav", sipaudio.Playback{Count: 5, Gap: 10 * time.Second})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Len(t, sent.hdrs, frames, "no repeat starts after the window closes")
	})
}
