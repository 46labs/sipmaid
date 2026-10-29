package endpoint

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeCapture keeps the header and write time of each RTP packet.
type writeCapture struct {
	mu   sync.Mutex
	hdrs []rtp.Header
	at   []time.Time
}

func (w *writeCapture) WriteRTP(p *rtp.Packet) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.hdrs = append(w.hdrs, p.Header)
	w.at = append(w.at, time.Now())
	return nil
}

// TestPlayWAVBurst: a play's first burst frames go out back to back, marker
// on the first only, with the timestamps and sequence numbers they have paced;
// the frames after keep the 20 ms cadence.
func TestPlayWAVBurst(t *testing.T) {
	t.Parallel()
	const frames, frame = 75, 160 // tone-440.wav: 1.5 s of 20 ms frames at 8 kHz
	for _, tc := range []struct {
		name  string
		burst int
	}{
		{"no burst", 0},
		{"one frame", 1},
		{"three frames", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &writeCapture{}
			w := media.NewRTPPacketWriter(sink, media.CodecAudioUlaw)
			start := time.Now()
			require.NoError(t, playWAVFollowing(context.Background(), "../../audio/tone-440.wav", 1, tc.burst, func() (*media.RTPPacketWriter, uint8) {
				return w, media.CodecAudioUlaw.PayloadType
			}))
			require.Len(t, sink.hdrs, frames)
			assert.True(t, sink.hdrs[0].Marker, "the first packet starts the talkspurt")
			for i := 1; i < frames; i++ {
				assert.False(t, sink.hdrs[i].Marker, "packet %d", i)
				assert.Equal(t, sink.hdrs[i-1].Timestamp+frame, sink.hdrs[i].Timestamp, "packet %d", i)
				assert.Equal(t, sink.hdrs[i-1].SequenceNumber+1, sink.hdrs[i].SequenceNumber, "packet %d", i)
			}
			if tc.burst > 0 {
				assert.GreaterOrEqual(t, sink.at[0].Sub(start), time.Duration(tc.burst)*20*time.Millisecond-5*time.Millisecond,
					"the burst waits until its last frame is due")
			}
			for i := 1; i < tc.burst; i++ {
				assert.Less(t, sink.at[i].Sub(sink.at[i-1]), 5*time.Millisecond, "burst packet %d", i)
			}
			// After the burst the cadence resumes: the next frame is a frame time later.
			next := max(tc.burst, 1)
			assert.GreaterOrEqual(t, sink.at[next].Sub(sink.at[next-1]), 10*time.Millisecond, "packet %d", next)
		})
	}
}
