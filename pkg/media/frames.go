package media

import (
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/pion/rtp"

	"github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
)

// The labelled frames file (frames_in_order): FrameCount frames of 20 ms at
// 8 kHz, frame k a sine at FrameFreq(k). Each frame holds 6+k whole cycles,
// so the frequencies are orthogonal over a frame and a frame's label is the
// one frequency it holds.
const (
	// FrameCount is the number of labelled frames in the file.
	FrameCount = 50
	// FrameSamples is a labelled frame's length at 8 kHz.
	FrameSamples = 160
	// FramePeak is the labelled frames' peak, below no_clipping's threshold.
	FramePeak = 4300
	// frameRate is the rate labels are read at: G.711, and G.722 as sipmaid
	// decodes it.
	frameRate = 8000
	// labelShare is the least share of a frame's energy its label's
	// frequency must hold: a received frame that straddles two file frames
	// is labelled by the one it holds more than about 55% of.
	labelShare = 0.3
	// labelRMS is the least RMS a labelled frame has, 20 dB under the file's.
	labelRMS = FramePeak / math.Sqrt2 / 10
	// framesCoverage is how close to the window's end the last labelled
	// frame must arrive.
	framesCoverage = 100 * time.Millisecond
)

// FrameFreq is frame k's frequency in Hz: 300 + 50k.
func FrameFreq(k int) float64 { return 300 + 50*float64(k) }

// FramesPCM is the labelled frames file's samples, 8 kHz mono.
func FramesPCM() []int16 {
	pcm := make([]int16, 0, FrameCount*FrameSamples)
	for k := range FrameCount {
		for n := range FrameSamples {
			pcm = append(pcm, int16(math.Round(FramePeak*math.Sin(2*math.Pi*FrameFreq(k)*float64(n)/frameRate))))
		}
	}
	return pcm
}

// goertzelCoeffs is 2cos(2πf/rate) for each label's frequency.
var goertzelCoeffs = func() [FrameCount]float64 {
	var c [FrameCount]float64
	for k := range c {
		c[k] = 2 * math.Cos(2*math.Pi*FrameFreq(k)/frameRate)
	}
	return c
}()

// LabelFrame is the label of a 20 ms frame: the label whose frequency holds
// the most of its power, false when the frame is quiet or no label holds
// labelShare of its energy.
func LabelFrame(pcm []int16) (int, bool) {
	if len(pcm) != FrameSamples {
		return 0, false
	}
	energy := 0.0
	for _, v := range pcm {
		energy += float64(v) * float64(v)
	}
	if energy < labelRMS*labelRMS*FrameSamples {
		return 0, false
	}
	best, bestPower := 0, 0.0
	for k, c := range goertzelCoeffs {
		var s1, s2 float64
		for _, v := range pcm {
			s1, s2 = float64(v)+c*s1-s2, s1
		}
		if p := s1*s1 + s2*s2 - c*s1*s2; p > bestPower {
			best, bestPower = k, p
		}
	}
	// A whole-cycle sine holding all the energy has power N·energy/2.
	if bestPower < labelShare*FrameSamples*energy/2 {
		return 0, false
	}
	return best, true
}

// Frames labels the audio frames one call receives, across steps, plays and
// SSRCs, for frames_in_order.
type Frames struct {
	mu       sync.Mutex
	started  bool // a labelled frame was received
	label    int
	ssrc     uint32
	seq      uint16
	ts       uint32
	lastAt   time.Time
	labelled int
	breaks   int
	first    string
}

// FramesWindow is what Frames saw since the last Take.
type FramesWindow struct {
	Labelled int    // labelled frames
	Breaks   int    // packets that are not the next labelled frame
	First    string // the first break
}

// Packet takes one received RTP packet that arrived at at: pcm is the audio
// the call decoded for it (G.722), nil for G.711, which Packet decodes. A
// repeat of the packet before it is skipped. Up to the first frame labelled
// 0, where every play of the file starts, every packet is skipped, so a tone
// before the file is not judged. After it, each packet must be the next
// labelled frame: the label after the one before and, on the same SSRC, the
// next sequence number and a timestamp one frame (160) on. Anything else (a frame missing, repeated or without
// a label, comfort noise, another ptime) is a break, except the first packet
// of a new SSRC without a label: sipmaid's G.722 decoder for the SSRC starts
// from silence, so it counts as the next frame unjudged.
func (f *Frames) Packet(pkt *rtp.Packet, pcm []int16, at time.Time) {
	if at.IsZero() {
		at = time.Now()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.started && pkt.SSRC == f.ssrc && pkt.SequenceNumber == f.seq {
		return
	}
	label, ok := LabelFrame(decodeFrame(pkt, pcm))
	if !f.started {
		if ok && label == 0 {
			f.next(label, pkt, at)
		}
		return
	}
	where := fmt.Sprintf("ssrc %d seq %d->%d", pkt.SSRC, f.seq, pkt.SequenceNumber)
	if pkt.SSRC != f.ssrc {
		where = fmt.Sprintf("ssrc %d->%d seq %d", f.ssrc, pkt.SSRC, pkt.SequenceNumber)
	}
	if !ok && pkt.SSRC != f.ssrc {
		f.next((f.label+1)%FrameCount, pkt, at)
		f.labelled--
		return
	}
	if !ok {
		f.brk(fmt.Sprintf("a packet without a label (pt %d, %d bytes) after label %d at %s", pkt.PayloadType, len(pkt.Payload), f.label, where))
		f.ssrc, f.seq, f.ts = pkt.SSRC, pkt.SequenceNumber, pkt.Timestamp
		return
	}
	switch step := (label - f.label + FrameCount) % FrameCount; {
	case step == 0:
		f.brk(fmt.Sprintf("frame label %d after label %d at %s: frame repeated", label, f.label, where))
	case step > FrameCount/2:
		f.brk(fmt.Sprintf("frame label %d after label %d at %s: %d frames back", label, f.label, where, FrameCount-step))
	case step > 1:
		f.brk(fmt.Sprintf("frame label %d after label %d at %s: %d frame%s missing", label, f.label, where, step-1, plural(step-1)))
	case pkt.SSRC == f.ssrc && pkt.SequenceNumber != f.seq+1:
		f.brk(fmt.Sprintf("frame label %d after label %d at %s: sequence skips %d", label, f.label, where, pkt.SequenceNumber-f.seq-1))
	case pkt.SSRC == f.ssrc && pkt.Timestamp-f.ts != FrameSamples:
		f.brk(fmt.Sprintf("frame label %d after label %d at %s: timestamp steps %d", label, f.label, where, int32(pkt.Timestamp-f.ts))) //nolint:gosec // a signed timestamp difference
	}
	f.next(label, pkt, at)
}

func (f *Frames) next(label int, pkt *rtp.Packet, at time.Time) {
	f.started = true
	f.label, f.ssrc, f.seq, f.ts, f.lastAt = label, pkt.SSRC, pkt.SequenceNumber, pkt.Timestamp, at
	f.labelled++
}

func (f *Frames) brk(what string) {
	if f.breaks == 0 {
		f.first = what
	}
	f.breaks++
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// decodeFrame is the packet's audio: pcm when the call decoded it, G.711
// decoded here, nil for a packet that is not audio sipmaid decodes.
func decodeFrame(pkt *rtp.Packet, pcm []int16) []int16 {
	if pcm != nil {
		return pcm
	}
	if _, ok := decodeG711(pkt.PayloadType, 0); !ok {
		return nil
	}
	pcm = make([]int16, len(pkt.Payload))
	for i, b := range pkt.Payload {
		pcm[i], _ = decodeG711(pkt.PayloadType, b)
	}
	return pcm
}

// Take returns the window since the last Take, up to end, the step's media
// end. A last labelled frame more than framesCoverage before end is a break:
// the stream stopped. The last frame carries over, so the next window's
// first packet is judged against it.
func (f *Frames) Take(end time.Time) FramesWindow {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.started {
		if since := end.Sub(f.lastAt); since > framesCoverage {
			f.brk(fmt.Sprintf("no labelled frame in the last %s, after label %d", since.Round(time.Millisecond), f.label))
		}
	}
	w := FramesWindow{Labelled: f.labelled, Breaks: f.breaks, First: f.first}
	f.labelled, f.breaks, f.first = 0, 0, ""
	return w
}

// EvaluateFramesInOrder checks `frames_in_order` on a window: at least two
// labelled frames and no break. A nil window is a call whose frames are not
// tracked.
func EvaluateFramesInOrder(w *FramesWindow) assert.Result {
	rule := types.AssertRule{Domain: types.AssertMedia, Subject: "frames_in_order", Operator: types.AssertPresent}
	if w == nil {
		return assert.Result{Rule: rule, Error: "the call's audio frames are not tracked"}
	}
	res := assert.Result{Rule: rule, Actual: fmt.Sprintf("frames=%d breaks=%d", w.Labelled, w.Breaks)}
	switch {
	case w.Breaks > 0:
		res.Error = w.First
	case w.Labelled < 2:
		res.Error = "fewer than two labelled frames received: the sender must play audio/frames-1s.wav"
	default:
		res.Passed = true
	}
	return res
}
