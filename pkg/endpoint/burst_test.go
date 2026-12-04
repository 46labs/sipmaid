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

// writeCapture keeps the header, payload size, write time and declared due
// time of each RTP packet.
type writeCapture struct {
	mu    sync.Mutex
	hdrs  []rtp.Header
	sizes []int
	at    []time.Time
	due   []time.Time
}

// playWAVFollowing is playWAVEncoded as G.711.
func playWAVFollowing(ctx context.Context, at time.Time, wavPath string, loops int, shape sendShape, current func() (*media.RTPPacketWriter, uint8)) (time.Time, error) {
	end, _, err := playWAVEncoded(ctx, at, wavPath, loops, shape, current, func(_ *media.RTPPacketWriter, pt uint8) (frameEncoder, error) {
		return g711Encoder(pt)
	})
	return end, err
}

func (w *writeCapture) WriteRTP(p *rtp.Packet) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.hdrs = append(w.hdrs, p.Header)
	w.sizes = append(w.sizes, len(p.Payload))
	w.at = append(w.at, time.Now())
	w.due = append(w.due, declaredDue(p.SSRC))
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
			_, err := playWAVFollowing(context.Background(), start, "../../audio/tone-440.wav", 1, sendShape{burst: tc.burst}, func() (*media.RTPPacketWriter, uint8) {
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
			if tc.burst > 0 {
				assert.GreaterOrEqual(t, sink.at[0].Sub(start), time.Duration(tc.burst)*20*time.Millisecond-5*time.Millisecond,
					"the burst waits until its last frame is due")
			}
			for i := 1; i < tc.burst; i++ {
				assert.Equal(t, sink.due[0], sink.due[i], "burst packet %d is released with the first", i)
			}
			assertSentOnTime(t, sink.at, sink.due)
			// After the burst the cadence resumes: the next frame waits until it
			// is due, frame k at start+(k+1)*20 ms. Measured from start, not from
			// the packet before, which a stall can write late.
			next := max(tc.burst, 1)
			assert.GreaterOrEqual(t, sink.at[next].Sub(start), time.Duration(next+1)*20*time.Millisecond-5*time.Millisecond, "packet %d", next)
		})
	}
}

// TestBurstKeepsWriterClock: after a play that is all burst, the next send's
// timestamp follows its last frame by the wall time between them, not by
// the burst counted twice.
func TestBurstKeepsWriterClock(t *testing.T) {
	t.Parallel()
	const frames = 50 // tone-1khz.wav: 1 s of 20 ms frames at 8 kHz
	sink := &writeCapture{}
	w := media.NewRTPPacketWriter(sink, media.CodecAudioUlaw)
	c := &call{}
	play := func(burst int) {
		at := time.Now()
		c.resumeClock(w, 8000, at)
		end, err := playWAVFollowing(context.Background(), at, "../../audio/tone-1khz.wav", 1, sendShape{burst: burst}, func() (*media.RTPPacketWriter, uint8) {
			return w, media.CodecAudioUlaw.PayloadType
		})
		require.NoError(t, err)
		c.sentAt = end
	}
	play(frames)
	play(0)

	require.Len(t, sink.hdrs, 2*frames)
	// Measured between due times, which a stall does not move: the RTP clock
	// follows the schedule.
	last, next := sink.hdrs[frames-1], sink.hdrs[frames]
	slot := sink.due[frames].Sub(sink.due[frames-1])
	assert.InDelta(t, slot.Seconds()*8000, float64(next.Timestamp-last.Timestamp), 80, "the RTP clock follows the schedule within 10 ms")
	assert.True(t, next.Marker, "the next send's first packet")
}

// stallingCapture is a writeCapture whose write of packet stallAt blocks for
// stall, as a process that stops running for that long does.
type stallingCapture struct {
	writeCapture
	stallAt int
	stall   time.Duration
}

func (s *stallingCapture) WriteRTP(p *rtp.Packet) error {
	if len(s.hdrs) == s.stallAt {
		time.Sleep(s.stall)
	}
	return s.writeCapture.WriteRTP(p)
}

// TestPlayWAVKeepsTimeThroughStall: frames due while the sender is stalled go
// out when it runs again, so the play ends when it would have without the
// stall. A sender that waits a frame after each write instead loses the stall
// from every play after it, and a window cuts the last one short. The stall
// is the stimulus; the bound leaves 400 ms of scheduling slack below it.
func TestPlayWAVKeepsTimeThroughStall(t *testing.T) {
	t.Parallel()
	const frames, frame = 75, 160 // tone-440.wav: 1.5 s of 20 ms frames at 8 kHz
	sink := &stallingCapture{stallAt: 10, stall: 600 * time.Millisecond}
	w := media.NewRTPPacketWriter(sink, media.CodecAudioUlaw)
	start := time.Now()
	end, err := playWAVFollowing(context.Background(), start, "../../audio/tone-440.wav", 1, sendShape{}, func() (*media.RTPPacketWriter, uint8) {
		return w, media.CodecAudioUlaw.PayloadType
	})
	require.NoError(t, err)
	assert.Equal(t, start.Add(time.Duration(frames+1)*sendWait), end, "the play is due to end a frame after its last frame is due")

	require.Len(t, sink.hdrs, frames)
	for i := 1; i < frames; i++ {
		assert.Equal(t, sink.hdrs[i-1].Timestamp+frame, sink.hdrs[i].Timestamp, "packet %d", i)
	}
	assert.Less(t, sink.at[frames-1].Sub(start), 1900*time.Millisecond, "the last frame is due at 1.5 s; the stall is made up")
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
		_, err := playWAVFollowing(context.Background(), time.Now(), path, 1, sendShape{burst: burst}, func() (*media.RTPPacketWriter, uint8) {
			return w, media.CodecAudioUlaw.PayloadType
		})
		require.NoError(t, err)
		assert.Equal(t, []int{160, 160}, sink.sizes, "burst %d", burst)
		require.Len(t, sink.hdrs, 2)
		assert.Equal(t, sink.hdrs[0].Timestamp+160, sink.hdrs[1].Timestamp, "burst %d", burst)
	}
}

// TestPlayWAVOverdueAtWindow: frames a stall left overdue go out when they
// were due before the window closed, and only those, as unstalled they would
// have; a cancel sends none.
func TestPlayWAVOverdueAtWindow(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-time.Second)
	for _, tc := range []struct {
		name string
		ctx  func() (context.Context, context.CancelFunc)
		want int
		err  error
	}{
		{"window closed 500 ms in", func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), at.Add(500*time.Millisecond))
		}, 24, context.DeadlineExceeded},
		{"cancelled", func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		}, 0, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := tc.ctx()
			defer cancel()
			sink := &writeCapture{}
			w := media.NewRTPPacketWriter(sink, media.CodecAudioUlaw)
			_, err := playWAVFollowing(ctx, at, "../../audio/tone-440.wav", 1, sendShape{}, func() (*media.RTPPacketWriter, uint8) {
				return w, media.CodecAudioUlaw.PayloadType
			})
			require.ErrorIs(t, err, tc.err)
			assert.Len(t, sink.hdrs, tc.want, "frame k is due 20 ms after the one before, the first 20 ms after the start")
		})
	}
}

// lapsedCtx has a deadline in the past that its own timer has not yet acted
// on, as after a process stall: it ends once its deadline is read, after the
// waiter's timer has fired.
type lapsedCtx struct {
	context.Context
	deadline time.Time
	ended    chan struct{}
	end      *sync.Once
}

func (c lapsedCtx) Deadline() (time.Time, bool) {
	c.end.Do(func() { close(c.ended) })
	return c.deadline, true
}
func (c lapsedCtx) Done() <-chan struct{} { return c.ended }
func (c lapsedCtx) Err() error {
	select {
	case <-c.ended:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// TestWaitDueReadsDeadline: what is due at or after the deadline does not go
// out though the timer fired before ctx ended; what is due before it does.
func TestWaitDueReadsDeadline(t *testing.T) {
	t.Parallel()
	now := time.Now()
	deadline := now.Add(-10 * time.Millisecond)
	for _, tc := range []struct {
		name string
		due  time.Time
		err  error
	}{
		{"due before the deadline", now.Add(-20 * time.Millisecond), nil},
		{"due at the deadline", deadline, context.DeadlineExceeded},
		{"due after the deadline", now, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := lapsedCtx{Context: context.Background(), deadline: deadline, ended: make(chan struct{}), end: new(sync.Once)}
			// The timer has fired and ctx has not ended when waitDue selects.
			timer := time.NewTimer(0)
			defer timer.Stop()
			assert.Equal(t, tc.err, waitDue(ctx, timer, tc.due))
		})
	}
}
