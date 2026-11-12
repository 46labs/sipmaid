package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPlayWAVLate: every late-th frame goes out a frame late, back to back
// before the frame after it, with the timestamp and sequence number it has
// paced; the others keep the 20 ms cadence. A held last frame goes out a
// frame late on its own.
func TestPlayWAVLate(t *testing.T) {
	t.Parallel()
	const frames, frame = 75, 160 // tone-440.wav: 1.5 s of 20 ms frames at 8 kHz
	for _, tc := range []struct {
		name string
		late int
		held []int
	}{
		{"none", 0, nil},
		{"every tenth", 10, []int{9, 19, 29, 39, 49, 59, 69}},
		{"the last", frames, []int{frames - 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &writeCapture{}
			w := media.NewRTPPacketWriter(sink, media.CodecAudioUlaw)
			start := time.Now()
			end, err := playWAVFollowing(context.Background(), start, "../../audio/tone-440.wav", 1, sendShape{late: tc.late}, func() (*media.RTPPacketWriter, uint8) {
				return w, media.CodecAudioUlaw.PayloadType
			})
			require.NoError(t, err)
			require.Len(t, sink.hdrs, frames)
			assert.True(t, sink.hdrs[0].Marker, "the first packet starts the talkspurt")
			for i := 1; i < frames; i++ {
				assert.False(t, sink.hdrs[i].Marker, "packet %d", i)
				assert.Equal(t, sink.hdrs[i-1].Timestamp+frame, sink.hdrs[i].Timestamp, "packet %d", i)
				assert.Equal(t, sink.hdrs[i-1].SequenceNumber+1, sink.hdrs[i].SequenceNumber, "packet %d", i)
			}
			held := map[int]bool{}
			for _, k := range tc.held {
				held[k] = true
				// Frame k is due at start+(k+1)*20 ms; held, it goes out with frame k+1.
				assert.GreaterOrEqual(t, sink.at[k].Sub(start), time.Duration(k+2)*20*time.Millisecond-5*time.Millisecond, "frame %d is a frame late", k)
				if k+1 < frames {
					assert.Equal(t, sink.due[k+1], sink.due[k], "frame %d is released with the frame after it", k)
				}
			}
			for k := range frames {
				if !held[k] {
					assert.Equal(t, start.Add(time.Duration(k+1)*20*time.Millisecond), sink.due[k], "frame %d keeps its slot", k)
				}
			}
			assertSentOnTime(t, sink.at, sink.due)
			// A late frame moves no later play: the send ends when the last frame was due to end.
			assert.Equal(t, start.Add(time.Duration(frames+1)*20*time.Millisecond), end)
		})
	}
}
