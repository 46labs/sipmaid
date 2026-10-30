package endpoint

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/emiago/diago/audio"
	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeCapture keeps the header, payload size and write time of each RTP
// packet.
type writeCapture struct {
	mu    sync.Mutex
	hdrs  []rtp.Header
	sizes []int
	at    []time.Time
}

func (w *writeCapture) WriteRTP(p *rtp.Packet) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.hdrs = append(w.hdrs, p.Header)
	w.sizes = append(w.sizes, len(p.Payload))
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

// TestBurstKeepsWriterClock: a play that is all burst leaves the writer's
// clock at its last frame, so the next talkspurt's timestamp follows it by
// the pause in between, not by the burst counted twice.
func TestBurstKeepsWriterClock(t *testing.T) {
	t.Parallel()
	const frames, frame = 50, 160 // tone-1khz.wav: 1 s of 20 ms frames at 8 kHz
	sink := &writeCapture{}
	w := media.NewRTPPacketWriter(sink, media.CodecAudioUlaw)
	_, err := w.Write(make([]byte, frame))
	require.NoError(t, err)

	w.ResetTimestamp()
	require.NoError(t, playWAVFollowing(context.Background(), "../../audio/tone-1khz.wav", 1, frames, func() (*media.RTPPacketWriter, uint8) {
		return w, media.CodecAudioUlaw.PayloadType
	}))
	w.ResetTimestamp()
	_, err = w.Write(make([]byte, frame))
	require.NoError(t, err)

	require.Len(t, sink.hdrs, frames+2)
	last, next := sink.hdrs[frames], sink.hdrs[frames+1]
	pause := next.Timestamp - last.Timestamp - frame
	elapsed := uint32(sink.at[frames+1].Sub(sink.at[frames]).Seconds()*8000) + 2*frame
	assert.LessOrEqual(t, pause, elapsed, "timestamp pause after the burst, in samples")
	assert.True(t, next.Marker, "the talkspurt's first packet")
}

// TestPlayWAVPadsShortFrame: a WAV that ends inside a frame sends its last
// frame padded with silence to 20 ms, paced or burst, so every packet's
// timestamp advance matches its payload.
func TestPlayWAVPadsShortFrame(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "short.wav")
	f, err := os.Create(path)
	require.NoError(t, err)
	ww := audio.NewWavWriter(f)
	ww.NumChans = 1
	_, err = ww.Write(make([]byte, 480)) // a frame and a half of PCM16
	require.NoError(t, err)
	require.NoError(t, ww.Close())
	require.NoError(t, f.Close())

	for _, burst := range []int{0, 2} {
		sink := &writeCapture{}
		w := media.NewRTPPacketWriter(sink, media.CodecAudioUlaw)
		require.NoError(t, playWAVFollowing(context.Background(), path, 1, burst, func() (*media.RTPPacketWriter, uint8) {
			return w, media.CodecAudioUlaw.PayloadType
		}))
		assert.Equal(t, []int{160, 160}, sink.sizes, "burst %d", burst)
		require.Len(t, sink.hdrs, 2)
		assert.Equal(t, sink.hdrs[0].Timestamp+160, sink.hdrs[1].Timestamp, "burst %d", burst)
	}
}
