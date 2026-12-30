package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPlayWAVLate: every late-th frame goes out a frame late, lateGap
// before the packet after it, with the timestamp and sequence number it has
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
			returned := time.Now()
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
				after := returned // a hold's first frame can follow the last at once
				if k+1 < frames {
					assert.Equal(t, sink.due[k+1], sink.due[k], "frame %d is released with the frame after it", k)
					after = sink.at[k+1]
				}
				assert.GreaterOrEqual(t, after.Sub(sink.at[k]), lateGap, "frame %d leaves lateGap before what follows it", k)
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

// TestPlayWAVLateEdges: the count runs from the talkspurt's first frame,
// burst frames included, and restarts on a new stream, whose first frame
// carries the marker on time; a frame held when the window closes still
// goes out.
func TestPlayWAVLateEdges(t *testing.T) {
	t.Parallel()
	const tone = "../../audio/tone-440.wav"
	slot := func(start time.Time, k int) time.Time { return start.Add(time.Duration(k+1) * 20 * time.Millisecond) }
	t.Run("burst frames count", func(t *testing.T) {
		t.Parallel()
		sink := &writeCapture{}
		w := media.NewRTPPacketWriter(sink, media.CodecAudioUlaw)
		start := time.Now()
		_, err := playWAVFollowing(context.Background(), start, tone, 1, sendShape{burst: 3, late: 5}, func() (*media.RTPPacketWriter, uint8) {
			return w, media.CodecAudioUlaw.PayloadType
		})
		require.NoError(t, err)
		assert.Equal(t, slot(start, 3), sink.due[3], "frame 3 keeps its slot")
		assert.Equal(t, slot(start, 5), sink.due[4], "the fifth frame is held")
	})
	t.Run("a new stream restarts the count", func(t *testing.T) {
		t.Parallel()
		old, cur := &writeCapture{}, &writeCapture{}
		w1, w2 := media.NewRTPPacketWriter(old, media.CodecAudioUlaw), media.NewRTPPacketWriter(cur, media.CodecAudioUlaw)
		calls := 0
		start := time.Now()
		// current is read once up front and once per frame: frame 4, the
		// fifth and due late on the old stream, is the new stream's first.
		_, err := playWAVFollowing(context.Background(), start, tone, 1, sendShape{late: 5}, func() (*media.RTPPacketWriter, uint8) {
			calls++
			if calls > 5 {
				return w2, media.CodecAudioUlaw.PayloadType
			}
			return w1, media.CodecAudioUlaw.PayloadType
		})
		require.NoError(t, err)
		require.Len(t, old.hdrs, 4)
		require.NotEmpty(t, cur.hdrs)
		assert.True(t, cur.hdrs[0].Marker, "the new stream's first packet")
		assert.Equal(t, slot(start, 4), cur.due[0], "and it goes out on time")
		assert.Equal(t, slot(start, 9), cur.due[4], "the new stream's fifth frame is held")
	})
	t.Run("a frame held at the window's end", func(t *testing.T) {
		t.Parallel()
		sink := &writeCapture{}
		w := media.NewRTPPacketWriter(sink, media.CodecAudioUlaw)
		start := time.Now()
		// Frame 9, due at 200 ms, is held for frame 10, due at 220 ms.
		ctx, cancel := context.WithDeadline(context.Background(), start.Add(210*time.Millisecond))
		defer cancel()
		_, err := playWAVFollowing(ctx, start, tone, 1, sendShape{late: 10}, func() (*media.RTPPacketWriter, uint8) {
			return w, media.CodecAudioUlaw.PayloadType
		})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Len(t, sink.hdrs, 10, "every frame due before the deadline")
		assert.Equal(t, sink.hdrs[8].SequenceNumber+1, sink.hdrs[9].SequenceNumber)
		assert.Equal(t, slot(start, 9), sink.due[9])
	})
}
