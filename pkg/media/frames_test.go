package media

import (
	"bytes"
	"encoding/binary"
	"flag"
	"math/rand/v2"
	"os"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zaf/g711"
)

var updateFrames = flag.Bool("frames.update", false, "rewrite audio/frames-1s.wav from FramesPCM")

// framesWAV is FramesPCM as a 16-bit mono 8 kHz WAV file.
func framesWAV() []byte {
	pcm := FramesPCM()
	var b bytes.Buffer
	data := uint32(2 * len(pcm)) //nolint:gosec // 16000 bytes
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, 36+data)
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(frameRate), uint32(2 * frameRate), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, data)
	_ = binary.Write(&b, binary.LittleEndian, pcm)
	return b.Bytes()
}

// TestFramesWAV: the committed labelled frames file is FramesPCM.
func TestFramesWAV(t *testing.T) {
	t.Parallel()
	const path = "../../audio/frames-1s.wav"
	if *updateFrames {
		require.NoError(t, os.WriteFile(path, framesWAV(), 0o644))
	}
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, framesWAV(), got, "run with -frames.update to rewrite it")
}

// frameAt is the looping labelled frames stream from sample off, 160 samples.
func frameAt(pcm []int16, off int) []int16 {
	out := make([]int16, FrameSamples)
	n := len(pcm)
	for i := range out {
		out[i] = pcm[((off+i)%n+n)%n]
	}
	return out
}

// TestLabelFrame: each frame labels as itself, also through PCMU and when a
// path delay makes a packet straddle two frames, up to about 70 samples of
// the next; silence and noise have no label.
func TestLabelFrame(t *testing.T) {
	t.Parallel()
	pcm := FramesPCM()
	for k := range FrameCount {
		for _, d := range []int{-70, -21, 0, 21, 70} {
			x := frameAt(pcm, k*FrameSamples+d)
			got, ok := LabelFrame(x)
			assert.True(t, ok, "frame %d offset %d", k, d)
			assert.Equal(t, k, got, "frame %d offset %d", k, d)
			for i, v := range x {
				x[i] = g711.DecodeUlawFrame(g711.EncodeUlawFrame(v))
			}
			got, ok = LabelFrame(x)
			assert.True(t, ok && got == k, "PCMU frame %d offset %d: %d %v", k, d, got, ok)
		}
	}
	_, ok := LabelFrame(make([]int16, FrameSamples))
	assert.False(t, ok, "silence")
	noise := make([]int16, FrameSamples)
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // test noise
	for i := range noise {
		noise[i] = int16(r.IntN(8000) - 4000) //nolint:gosec // within int16
	}
	_, ok = LabelFrame(noise)
	assert.False(t, ok, "noise")
	_, ok = LabelFrame(pcm[:80])
	assert.False(t, ok, "a 10 ms frame")
}

// stream sends the labelled frames to a Frames as PCMU packets.
type stream struct {
	f    *Frames
	pcm  []int16
	ssrc uint32
	seq  uint16
	ts   uint32
	at   time.Time
}

func newStream() *stream {
	return &stream{f: &Frames{}, pcm: FramesPCM(), ssrc: 1, seq: 100, at: time.Unix(0, 0)}
}

// send sends frame k (an index into the looping file) on the next sequence
// number.
func (s *stream) send(k int) {
	payload := make([]byte, FrameSamples)
	for i, v := range frameAt(s.pcm, k*FrameSamples+21) {
		payload[i] = g711.EncodeUlawFrame(v)
	}
	s.packet(0, payload)
}

func (s *stream) packet(pt uint8, payload []byte) {
	s.seq++
	s.ts += FrameSamples
	s.at = s.at.Add(20 * time.Millisecond)
	s.f.Packet(&rtp.Packet{Header: rtp.Header{PayloadType: pt, SSRC: s.ssrc, SequenceNumber: s.seq, Timestamp: s.ts}, Payload: payload}, nil, s.at)
}

// g722Start sends a new SSRC's first G.722 packet as the call decodes it:
// silence, as the SSRC's decoder starts from it.
func (s *stream) g722Start(ssrc uint32) {
	s.ssrc, s.seq = ssrc, 5000
	s.g722(make([]int16, FrameSamples))
}

// g722 sends a G.722 packet the call decoded to pcm on the next sequence
// number.
func (s *stream) g722(pcm []int16) {
	s.seq++
	s.ts += FrameSamples
	s.at = s.at.Add(20 * time.Millisecond)
	s.f.Packet(&rtp.Packet{Header: rtp.Header{PayloadType: 9, SSRC: s.ssrc, SequenceNumber: s.seq, Timestamp: s.ts}, Payload: make([]byte, 80)}, pcm, s.at)
}

func (s *stream) take() FramesWindow { return s.f.Take(s.at) }

func TestFramesInOrder(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		run  func(s *stream)
		err  string // empty: passes
	}{
		{"in order across the file's wrap", func(s *stream) {
			for k := range 70 {
				s.send(k)
			}
		}, ""},
		{"silence before the first frame", func(s *stream) {
			s.packet(0, bytes.Repeat([]byte{0xff}, FrameSamples))
			s.packet(13, []byte{40})
			for k := range 5 {
				s.send(k)
			}
		}, ""},
		{"a frame lost, the sequence renumbered", func(s *stream) {
			s.send(0)
			s.send(1)
			s.send(2)
			s.send(4)
		}, "frame label 4 after label 2 at ssrc 1 seq 103->104: 1 frame missing"},
		{"a frame repeated", func(s *stream) {
			s.send(0)
			s.send(1)
			s.send(2)
			s.send(2)
		}, "frame label 2 after label 2 at ssrc 1 seq 103->104: frame repeated"},
		{"a packet lost", func(s *stream) {
			s.send(0)
			s.send(1)
			s.send(2)
			s.seq++
			s.send(4)
		}, "frame label 4 after label 2 at ssrc 1 seq 103->105: 1 frame missing"},
		{"comfort noise in the stream", func(s *stream) {
			s.send(0)
			s.send(1)
			s.packet(13, []byte{40})
			s.send(2)
		}, "a packet without a label (pt 13, 1 bytes) after label 1 at ssrc 1 seq 102->103"},
		{"a tone before the file", func(s *stream) {
			s.send(14)
			s.send(3)
			for k := range 3 {
				s.send(k)
			}
		}, ""},
		{"a new SSRC whose first G.722 packet has no label", func(s *stream) {
			s.send(0)
			s.send(1)
			s.send(2)
			s.g722Start(2)
			s.send(4)
		}, ""},
		{"a new SSRC whose first G.722 packet has no label, a frame lost after it", func(s *stream) {
			s.send(0)
			s.send(1)
			s.send(2)
			s.g722Start(2)
			s.send(5)
		}, "frame label 5 after label 3 at ssrc 2 seq 5001->5002: 1 frame missing"},
		{"a G.722 packet without a label on the same SSRC", func(s *stream) {
			s.send(0)
			s.send(1)
			s.g722(make([]int16, FrameSamples))
			s.send(3)
		}, "a packet without a label (pt 9, 80 bytes) after label 1 at ssrc 1 seq 102->103"},
		{"a late G.722 packet on another SSRC, decoded to nothing", func(s *stream) {
			s.send(0)
			s.send(1)
			s.ssrc, s.seq = 2, 5000
			s.g722([]int16{})
			s.send(2)
		}, "a packet without a label (pt 9, 80 bytes) after label 1 at ssrc 1->2 seq 5001"},
		{"comfort noise on another SSRC in place of a frame", func(s *stream) {
			s.send(0)
			s.send(1)
			ssrc, seq := s.ssrc, s.seq
			s.ssrc, s.seq = 9, 7000
			s.packet(13, []byte{40})
			s.ssrc, s.seq = ssrc, seq+1
			s.send(3)
		}, "a packet without a label (pt 13, 1 bytes) after label 1 at ssrc 1->9 seq 7001"},
		{"a timestamp skips a frame", func(s *stream) {
			s.send(0)
			s.send(1)
			s.ts += FrameSamples
			s.send(2)
		}, "frame label 2 after label 1 at ssrc 1 seq 102->103: timestamp steps 320"},
		{"a new SSRC continues the frames", func(s *stream) {
			s.send(0)
			s.send(1)
			s.ssrc, s.seq = 2, 5000
			s.send(2)
			s.send(3)
		}, ""},
		{"the stream stops", func(s *stream) {
			s.send(0)
			s.send(1)
			s.send(2)
			s.at = s.at.Add(200 * time.Millisecond)
		}, "no labelled frame in the last 200ms, after label 2"},
		{"one frame", func(s *stream) { s.send(0) }, "fewer than two labelled frames received: the sender must play audio/frames-1s.wav"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newStream()
			tt.run(s)
			w := s.take()
			res := EvaluateFramesInOrder(&w)
			assert.Equal(t, tt.err == "", res.Passed, res.Actual)
			assert.Equal(t, tt.err, res.Error)
		})
	}
	assert.False(t, EvaluateFramesInOrder(nil).Passed, "not tracked")
}

// TestFramesTakeCutoff: a packet that arrives after a window's end counts in
// the next window, so neither a frame jump after the cutoff fails the window
// before it nor a frame after the cutoff hides a stream that had stopped.
func TestFramesTakeCutoff(t *testing.T) {
	t.Parallel()
	t.Run("a break after the cutoff", func(t *testing.T) {
		t.Parallel()
		s := newStream()
		for k := range 5 {
			s.send(k)
		}
		end := s.at
		s.send(7)
		w := s.f.Take(end)
		assert.True(t, EvaluateFramesInOrder(&w).Passed, w.First)
		w = s.take()
		assert.Equal(t, "frame label 7 after label 4 at ssrc 1 seq 105->106: 2 frames missing", EvaluateFramesInOrder(&w).Error)
	})
	t.Run("a frame after the cutoff of a stopped stream", func(t *testing.T) {
		t.Parallel()
		s := newStream()
		for k := range 5 {
			s.send(k)
		}
		s.at = s.at.Add(200 * time.Millisecond)
		end := s.at
		s.send(5)
		w := s.f.Take(end)
		assert.Equal(t, "no labelled frame in the last 200ms, after label 4", EvaluateFramesInOrder(&w).Error)
		w = s.take()
		assert.Equal(t, 1, w.Labelled, "frame 5 counts in the next window")
		assert.Zero(t, w.Breaks, w.First)
	})
	t.Run("a window that ends before every packet", func(t *testing.T) {
		t.Parallel()
		s := newStream()
		start := s.at
		for k := range 5 {
			s.send(k)
		}
		w := s.f.Take(start)
		assert.Zero(t, w.Labelled)
		assert.Zero(t, w.Breaks, w.First)
		w = s.take()
		assert.Equal(t, 5, w.Labelled)
		assert.True(t, EvaluateFramesInOrder(&w).Passed, w.First)
	})
}

// TestFramesFold: a long call keeps only the last framesFold of packets
// apart, and the window still counts every one, its first break the one
// that was folded.
func TestFramesFold(t *testing.T) {
	t.Parallel()
	s := newStream()
	for k := range 1000 {
		if k != 10 {
			s.send(k)
		}
	}
	s.send(1001)
	// The last framesFold of frames, both ends kept, and the break beside the last.
	assert.LessOrEqual(t, len(s.f.events), int(framesFold/(20*time.Millisecond))+2)
	w := s.take()
	assert.Equal(t, 1000, w.Labelled)
	assert.Equal(t, 2, w.Breaks)
	assert.Equal(t, "frame label 11 after label 9 at ssrc 1 seq 110->111: 1 frame missing", w.First)
}

// TestFramesAcrossTakes: the last frame carries over, so a frame lost
// between two windows fails the later one, and a window's breaks do not
// carry into the next.
func TestFramesAcrossTakes(t *testing.T) {
	t.Parallel()
	s := newStream()
	for k := range 10 {
		s.send(k)
	}
	w := s.take()
	assert.True(t, EvaluateFramesInOrder(&w).Passed)
	for k := 11; k < 20; k++ {
		s.send(k)
	}
	w = s.take()
	assert.Equal(t, "frame label 11 after label 9 at ssrc 1 seq 110->111: 1 frame missing", EvaluateFramesInOrder(&w).Error)
	for k := 20; k < 30; k++ {
		s.send(k)
	}
	w = s.take()
	assert.True(t, EvaluateFramesInOrder(&w).Passed, w.First)
}
