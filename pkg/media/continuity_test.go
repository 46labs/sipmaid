package media

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
)

// pkt is one received packet: SSRC, sequence, timestamp, payload type,
// arrival in ms after t0 and the marker.
type pkt struct {
	ssrc uint32
	seq  uint16
	ts   uint32
	pt   uint8
	ms   int
	m    bool // the RTP marker
}

// run returns n 20 ms PCMU packets from seq/ts, arriving from ms on.
func run(ssrc uint32, seq uint16, ts uint32, ms, n int) []pkt {
	out := make([]pkt, n)
	for i := range out {
		out[i] = pkt{ssrc, seq + uint16(i), ts + uint32(i)*160, 0, ms + i*20, false}
	}
	return out
}

func cat(runs ...[]pkt) []pkt {
	var out []pkt
	for _, r := range runs {
		out = append(out, r...)
	}
	return out
}

func feedContinuity(c *Continuity, pkts []pkt) {
	t0 := time.Unix(1_700_000_000, 0)
	for _, p := range pkts {
		c.Packet(rtp.Header{SSRC: p.ssrc, SequenceNumber: p.seq, Timestamp: p.ts, PayloadType: p.pt, Marker: p.m}, t0.Add(time.Duration(p.ms)*time.Millisecond), 0)
	}
}

func TestContinuity(t *testing.T) {
	// An RFC 4733 event's first packet carries the marker, its updates do not.
	start := func(seq uint16, ts uint32, ms int) pkt { return pkt{1, seq, ts, 101, ms, true} }
	update := func(seq uint16, ts uint32, ms int) pkt { return pkt{1, seq, ts, 101, ms, false} }
	tests := []struct {
		name     string
		pkts     []pkt
		pairs    int
		restarts int
		transit  time.Duration // the largest |D|, to the millisecond
	}{
		{"continuous", run(1, 100, 5000, 0, 50), 48, 0, 0},
		{"a stray first packet is probation, not a restart", cat([]pkt{{1, 5000, 5000, 0, 0, false}}, run(1, 100, 5160, 20, 10)), 8, 0, 0},
		{"TL-20 splice: sequence on, timestamp +1e9", cat(run(1, 100, 5000, 0, 10), run(1, 110, 1_000_005_000, 200, 10)), 18, 0, 124999800 * time.Millisecond},
		{"backwards splice", cat(run(1, 100, 900_000, 0, 10), run(1, 110, 5000, 200, 10)), 18, 0, 112075 * time.Millisecond},
		{"splice with a sequence restart behind", cat(run(1, 5000, 5000, 0, 10), run(1, 100, 1_000_005_000, 200, 10)), 16, 1, 0},
		{"splice with a sequence restart ahead", cat(run(1, 100, 5000, 0, 10), run(1, 20000, 1_000_005_000, 200, 10)), 16, 1, 0},
		{"clock frozen across a 2 s pause", cat(run(1, 100, 5000, 0, 10), run(1, 110, 5000+1600, 2200, 10)), 18, 0, 2000 * time.Millisecond},
		{"DTX: clock advances through a 2 s pause", cat(run(1, 100, 5000, 0, 10), run(1, 110, 5000+1600+16000, 2200, 10)), 18, 0, 0},
		{"loss inside the dropout window", cat(run(1, 100, 5000, 0, 10), run(1, 2000, 5000+1900*160, 1900*20, 10)), 18, 0, 0},
		{"one lone gap past the window is suspect, not a restart", cat(run(1, 100, 5000, 0, 10), []pkt{{1, 9000, 5000, 0, 220, false}}, run(1, 110, 5000+1600, 240, 5)), 13, 0, 40 * time.Millisecond},
		{"reordered and duplicate packets are not timed", cat(run(1, 100, 5000, 0, 3), []pkt{{1, 104, 5640, 0, 80, false}, {1, 103, 5480, 0, 85, false}, {1, 104, 5640, 0, 86, false}, {1, 105, 5800, 0, 100, false}}), 3, 0, 0},
		{"sequence and timestamp wrap", run(1, 65530, 1<<32-480, 0, 20), 18, 0, 0},
		{"a new SSRC is a new source", cat(run(1, 100, 5000, 0, 10), run(2, 7, 1_000_000_000, 200, 10)), 16, 0, 0},
		{"a telephone-event is timed by its first packet", cat(run(1, 100, 5000, 0, 5), []pkt{start(105, 5800, 100), update(106, 5800, 150), update(107, 5800, 200)}, run(1, 108, 5000+8*160, 160, 5)), 9, 0, 0},
		{"a digit first, then audio from the event's end", cat([]pkt{start(100, 9000, 0), update(101, 9000, 50), update(102, 9000, 200), update(103, 9000, 210)}, run(1, 104, 9000+1760, 220, 5)), 5, 0, 0},
		{"a digit first at 160, then CN on another clock", cat([]pkt{start(100, 160, 0), update(101, 160, 200)}, []pkt{{1, 102, 2_220_123_912, 13, 1300, false}}), 1, 0, 259356743 * time.Millisecond},
		{"a digit first, then CN a second behind it", cat([]pkt{start(100, 320, 0), update(101, 320, 200)}, []pkt{{1, 102, 24000, 13, 1300, false}}), 1, 0, 1660 * time.Millisecond},
		{"an event whose start is lost is not timed", cat(run(1, 100, 5000, 0, 5), []pkt{update(106, 5800, 150), update(107, 5800, 200)}, run(1, 108, 5000+8*160, 160, 5)), 8, 0, 0},
		{"a new marked digit on the last digit's timestamp is timed again", cat(run(1, 100, 5000, 0, 5), []pkt{start(105, 5800, 100), update(106, 5800, 150), start(107, 5800, 1100)}), 5, 0, 1000 * time.Millisecond},
		{"comfort noise on the audio clock", cat(run(1, 100, 5000, 0, 5), []pkt{{1, 105, 5800, 13, 100, false}, {1, 106, 5800 + 8000, 13, 1100, false}}), 5, 0, 0},
		{"unknown clock is not timed", []pkt{{1, 100, 0, 120, 0, false}, {1, 101, 160, 120, 20, false}}, 0, 0, 0},
		{"no packet pair", run(1, 100, 5000, 0, 1), 0, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Continuity{}
			c.SetPayloads(map[uint8]int{101: 8000}, map[uint8]bool{101: true})
			feedContinuity(c, tt.pkts)
			w := c.Take()
			assert.Equal(t, tt.pairs, w.Pairs, "pairs")
			assert.Equal(t, tt.restarts, w.Restarts, "restarts: %s", w.Restart)
			assert.Equal(t, tt.transit.Round(time.Millisecond), w.Transit.Round(time.Millisecond), "transit: %s", w.Worst)
		})
	}
}

func TestContinuityClockChange(t *testing.T) {
	// PCMU at 8 kHz, then Opus at 48 kHz on the same SSRC: the pair across
	// the change is not timed.
	c := &Continuity{}
	c.SetPayloads(map[uint8]int{111: 48000}, nil)
	feedContinuity(c, cat(run(1, 100, 5000, 0, 3), []pkt{{1, 103, 900_000, 111, 60, false}, {1, 104, 900_000 + 960, 111, 80, false}}))
	w := c.Take()
	assert.Equal(t, 2, w.Pairs)
	assert.Zero(t, w.Transit.Round(time.Millisecond), w.Worst)
}

func TestContinuityTakeStartsAWindow(t *testing.T) {
	c := &Continuity{}
	feedContinuity(c, cat(run(1, 100, 5000, 0, 10), run(1, 110, 1_000_005_000, 200, 1)))
	assert.Positive(t, c.Take().Transit)
	// The state carries on: the next window judges from the last packet.
	feedContinuity(c, run(1, 111, 1_000_005_160, 220, 5))
	w := c.Take()
	assert.Equal(t, 5, w.Pairs)
	assert.Zero(t, w.Transit.Round(time.Millisecond), w.Worst)
}

func TestPayloadClocks(t *testing.T) {
	body := []byte("v=0\r\nm=audio 4000 RTP/AVP 0 111 101\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:111 opus/48000/2\r\na=rtpmap:101 telephone-event/48000\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 VP8/90000\r\n")
	clocks, events := PayloadClocks(body)
	assert.Equal(t, map[uint8]int{0: 8000, 111: 48000, 101: 48000}, clocks)
	assert.Equal(t, map[uint8]bool{101: true}, events)
}

func TestEvaluateContinuity(t *testing.T) {
	ok := &ContinuityWindow{Pairs: 50, Transit: 30 * time.Millisecond}
	tests := []struct {
		name  string
		bound string
		w     *ContinuityWindow
		pass  bool
	}{
		{"within the bound", "200ms", ok, true},
		{"over the bound", "20ms", ok, false},
		{"untracked call", "200ms", nil, false},
		{"no pair", "200ms", &ContinuityWindow{}, false},
		{"restart", "200ms", &ContinuityWindow{Pairs: 50, Restarts: 1, Restart: "ssrc=1 seq 5->900"}, false},
		{"bad bound", "soon", ok, false},
	}
	for _, tt := range tests {
		res := EvaluateContinuity(tt.bound, tt.w)
		assert.Equal(t, tt.pass, res.Passed, "%s: %s %s", tt.name, res.Actual, res.Error)
	}
	assert.True(t, EvaluateCheck("rtp_continuous", Stats{Continuity: ok}).Passed, "the bare check takes the default bound")
}

// TestContinuityGap: the longest interval between packets in the window, or
// from the last one to the end, with the lead-in and packets outside the
// window left out.
func TestContinuityGap(t *testing.T) {
	t0 := time.Unix(1000, 0)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	h := func(seq uint16, pt uint8) rtp.Header {
		return rtp.Header{SSRC: 1, SequenceNumber: seq, PayloadType: pt}
	}
	for _, tt := range []struct {
		name    string
		arrive  []int // ms after the mark
		end     int
		packets int
		max     time.Duration
	}{
		{"steady", []int{300, 320, 340, 360}, 370, 4, 20 * time.Millisecond},
		{"a pause mid-step", []int{0, 20, 520, 540}, 550, 4, 500 * time.Millisecond},
		{"stopped before the end", []int{0, 20, 40}, 1040, 3, time.Second},
		{"lead-in does not count", []int{900, 920}, 930, 2, 20 * time.Millisecond},
		{"nothing received", nil, 1000, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var c Continuity
			c.Packet(h(1, 0), at(-500), 0) // before the mark
			c.MarkGap()
			for i, ms := range tt.arrive {
				pt := uint8(0)
				if i%2 == 1 {
					pt = 13 // comfort noise counts
				}
				c.Packet(h(uint16(2+i), pt), at(ms), 0)
			}
			w := c.TakeGap(at(tt.end))
			assert.Equal(t, tt.packets, w.Packets)
			assert.Equal(t, tt.max, w.Max)
			c.Packet(h(99, 0), at(tt.end+5000), 0)
			assert.Zero(t, c.TakeGap(at(tt.end+6000)).Packets, "a closed window counts nothing")
		})
	}
}

func TestEvaluateMaxGap(t *testing.T) {
	for _, tt := range []struct {
		bound string
		w     *GapWindow
		pass  bool
	}{
		{"100ms", &GapWindow{Packets: 50, Max: 40 * time.Millisecond}, true},
		{"100ms", &GapWindow{Packets: 50, Max: 300 * time.Millisecond, Where: "before ssrc=1 seq 9"}, false},
		{"100ms", &GapWindow{}, false},
		{"100ms", nil, false},
		{"0s", &GapWindow{Packets: 1}, false},
		{"x", &GapWindow{Packets: 1}, false},
	} {
		assert.Equal(t, tt.pass, EvaluateMaxGap(tt.bound, tt.w).Passed, "%s %+v", tt.bound, tt.w)
	}
}

// TestContinuitySenderLateness: frames a sender wrote late by its own stall
// arrive late together; with that lateness known they time as on schedule,
// and a delay the path adds after the write still shows.
func TestContinuitySenderLateness(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	// A 250 ms stall from 200 ms: the frames due in it go out when it ends.
	const frames, stallStart, stallEnd = 60, 200 * time.Millisecond, 450 * time.Millisecond
	run := func(known bool, pathDelay func(i int) time.Duration) (ContinuityWindow, GapWindow) {
		c := &Continuity{}
		c.MarkGap()
		for i := range frames {
			due := time.Duration(i) * 20 * time.Millisecond
			write := due
			if due >= stallStart && due < stallEnd {
				write = stallEnd
			}
			late := time.Duration(0)
			if known {
				late = write - due
			}
			h := rtp.Header{SSRC: 7, SequenceNumber: uint16(i), Timestamp: uint32(i * 160), PayloadType: 0} //nolint:gosec // test values
			c.Packet(h, t0.Add(write+time.Millisecond+pathDelay(i)), late)
		}
		return c.Take(), c.TakeGap(t0.Add(time.Duration(frames) * 20 * time.Millisecond))
	}
	none := func(int) time.Duration { return 0 }

	w, g := run(false, none)
	assert.Greater(t, w.Transit, 200*time.Millisecond, "unknown, the stall reads as transit")
	assert.Greater(t, g.Max, 200*time.Millisecond)

	w, g = run(true, none)
	assert.Less(t, w.Transit, 5*time.Millisecond, "known, the stall is the sender's")
	assert.Less(t, g.Max, 25*time.Millisecond)

	w, _ = run(true, func(i int) time.Duration {
		if i >= 40 {
			return 250 * time.Millisecond
		}
		return 0
	})
	assert.Greater(t, w.Transit, 200*time.Millisecond, "a delay on the path after the write still shows")
}

// TestContinuityTailGap: the silence from the last packet to the step's end
// is what the receiver had: a stall delaying the last frames and the end
// alike makes none, and a late last frame shortens the silence after it.
func TestContinuityTailGap(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	h := func(seq uint16) rtp.Header {
		return rtp.Header{SSRC: 7, SequenceNumber: seq, Timestamp: uint32(seq) * 160}
	}

	c := &Continuity{}
	c.MarkGap()
	c.Packet(h(1), at(20), 0)
	c.Packet(h(2), at(290), 250*time.Millisecond) // due at 40, written in a stall that ended at 290
	g := c.TakeGap(at(300))
	assert.Equal(t, 20*time.Millisecond, g.Max, "the frames' own spacing, not the stall; the tail is 10 ms: %s", g.Where)

	c = &Continuity{}
	c.MarkGap()
	c.Packet(h(1), at(20), 0)
	c.Packet(h(2), at(300), 100*time.Millisecond) // due at 200, written at 300
	g = c.TakeGap(at(1000))
	assert.Equal(t, 700*time.Millisecond, g.Max, "700 ms of silence followed the last packet: %s", g.Where)

	// The media ends at 60; comfort noise 120 ms on arrives in the tail the
	// step waits out, after the step.
	c = &Continuity{}
	c.MarkGap()
	for i := range 3 {
		c.Packet(h(uint16(1+i)), at(20*(i+1)), 0)
	}
	c.Packet(h(4), at(180), 0)
	g = c.TakeGap(at(60))
	assert.Equal(t, 3, g.Packets, "the packet after the end is not the step's")
	assert.Equal(t, 20*time.Millisecond, g.Max, g.Where)
}
