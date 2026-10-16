package media

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
)

// pkt is one received packet: SSRC, sequence, timestamp, payload type and
// arrival in ms after t0.
type pkt struct {
	ssrc uint32
	seq  uint16
	ts   uint32
	pt   uint8
	ms   int
}

// run returns n 20 ms PCMU packets from seq/ts, arriving from ms on.
func run(ssrc uint32, seq uint16, ts uint32, ms, n int) []pkt {
	out := make([]pkt, n)
	for i := range out {
		out[i] = pkt{ssrc, seq + uint16(i), ts + uint32(i)*160, 0, ms + i*20}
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
		c.Packet(rtp.Header{SSRC: p.ssrc, SequenceNumber: p.seq, Timestamp: p.ts, PayloadType: p.pt}, t0.Add(time.Duration(p.ms)*time.Millisecond))
	}
}

func TestContinuity(t *testing.T) {
	event := func(seq uint16, ts uint32, ms int) pkt { return pkt{1, seq, ts, 101, ms} }
	tests := []struct {
		name     string
		pkts     []pkt
		pairs    int
		restarts int
		transit  time.Duration // the largest |D|, to the millisecond
	}{
		{"continuous", run(1, 100, 5000, 0, 50), 48, 0, 0},
		{"a stray first packet is probation, not a restart", cat([]pkt{{1, 5000, 5000, 0, 0}}, run(1, 100, 5160, 20, 10)), 8, 0, 0},
		{"TL-20 splice: sequence on, timestamp +1e9", cat(run(1, 100, 5000, 0, 10), run(1, 110, 1_000_005_000, 200, 10)), 18, 0, 124999800 * time.Millisecond},
		{"backwards splice", cat(run(1, 100, 900_000, 0, 10), run(1, 110, 5000, 200, 10)), 18, 0, 112075 * time.Millisecond},
		{"splice with a sequence restart behind", cat(run(1, 5000, 5000, 0, 10), run(1, 100, 1_000_005_000, 200, 10)), 16, 1, 0},
		{"splice with a sequence restart ahead", cat(run(1, 100, 5000, 0, 10), run(1, 20000, 1_000_005_000, 200, 10)), 16, 1, 0},
		{"clock frozen across a 2 s pause", cat(run(1, 100, 5000, 0, 10), run(1, 110, 5000+1600, 2200, 10)), 18, 0, 2000 * time.Millisecond},
		{"DTX: clock advances through a 2 s pause", cat(run(1, 100, 5000, 0, 10), run(1, 110, 5000+1600+16000, 2200, 10)), 18, 0, 0},
		{"loss inside the dropout window", cat(run(1, 100, 5000, 0, 10), run(1, 2000, 5000+1900*160, 1900*20, 10)), 18, 0, 0},
		{"one lone gap past the window is suspect, not a restart", cat(run(1, 100, 5000, 0, 10), []pkt{{1, 9000, 5000, 0, 220}}, run(1, 110, 5000+1600, 240, 5)), 13, 0, 40 * time.Millisecond},
		{"reordered and duplicate packets are not timed", cat(run(1, 100, 5000, 0, 3), []pkt{{1, 104, 5640, 0, 80}, {1, 103, 5480, 0, 85}, {1, 104, 5640, 0, 86}, {1, 105, 5800, 0, 100}}), 3, 0, 0},
		{"sequence and timestamp wrap", run(1, 65530, 1<<32-480, 0, 20), 18, 0, 0},
		{"a new SSRC is a new source", cat(run(1, 100, 5000, 0, 10), run(2, 7, 1_000_000_000, 200, 10)), 16, 0, 0},
		{"telephone-events keep their start timestamp, untimed", cat(run(1, 100, 5000, 0, 5), []pkt{event(105, 5800, 100), event(106, 5800, 150), event(107, 5800, 200)}, run(1, 108, 5000+8*160, 160, 5)), 8, 0, 0},
		{"comfort noise on the audio clock", cat(run(1, 100, 5000, 0, 5), []pkt{{1, 105, 5800, 13, 100}, {1, 106, 5800 + 8000, 13, 1100}}), 5, 0, 0},
		{"unknown clock is not timed", []pkt{{1, 100, 0, 120, 0}, {1, 101, 160, 120, 20}}, 0, 0, 0},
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
	feedContinuity(c, cat(run(1, 100, 5000, 0, 3), []pkt{{1, 103, 900_000, 111, 60}, {1, 104, 900_000 + 960, 111, 80}}))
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
