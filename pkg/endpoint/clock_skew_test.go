package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPlayWAVClockSkew: a skewed clock spaces the frames 20 ms on its own
// count, longer when slow and shorter when fast, and each still advances the
// timestamp 160 samples, as a sender whose clock runs off true sends them.
func TestPlayWAVClockSkew(t *testing.T) {
	t.Parallel()
	const frames, frame = 75, 160 // tone-440.wav: 1.5 s of 20 ms frames at 8 kHz
	for _, tc := range []struct {
		name  string
		skew  int
		every time.Duration
	}{
		{"on time", 0, 20 * time.Millisecond},
		{"5% slow", -50000, 21052631 * time.Nanosecond},
		{"5% fast", 50000, 19047619 * time.Nanosecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.every, sendShape{skew: tc.skew}.frame())
			sink := &writeCapture{}
			w := media.NewRTPPacketWriter(sink, media.CodecAudioUlaw)
			start := time.Now()
			end, err := playWAVFollowing(context.Background(), start, "../../audio/tone-440.wav", 1, sendShape{skew: tc.skew}, func() (*media.RTPPacketWriter, uint8) {
				return w, media.CodecAudioUlaw.PayloadType
			})
			require.NoError(t, err)
			require.Len(t, sink.hdrs, frames)
			for k := range frames {
				assert.Equal(t, start.Add(time.Duration(k+1)*tc.every), sink.due[k], "frame %d", k)
				if k > 0 {
					assert.Equal(t, sink.hdrs[k-1].Timestamp+frame, sink.hdrs[k].Timestamp, "frame %d", k)
				}
			}
			assertSentOnTime(t, sink.at, sink.due)
			assert.Equal(t, start.Add(time.Duration(frames+1)*tc.every), end)
		})
	}
}
