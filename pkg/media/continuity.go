package media

import (
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/pion/rtp"

	"github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/types"
)

// RFC 3550 A.1.
const (
	maxDropout  = 3000
	maxMisorder = 100
)

// Continuity tracks each inbound SSRC's sequence (RFC 3550 A.1) and the
// relative transit between its in-order packets (§6.4.1): a source spliced
// onto a kept SSRC shows as a restart or a transit step.
type Continuity struct {
	mu     sync.Mutex
	clocks map[uint8]int
	events map[uint8]bool
	ssrcs  map[uint32]*ssrcTrack
	win    ContinuityWindow
	// sources counts packets per SSRC for the whole call, first seen first;
	// Take does not reset it.
	sources []SSRCCount
	// gap is rtp_max_gap's window, open from MarkGap to TakeGap: the
	// packets that arrived in it, in arrival order.
	gap     []gapPacket
	gapOpen bool
}

// gapPacket is one packet in the gap window: at is its arrival less its
// sender's lateness, arrived its arrival as the receiver had it.
type gapPacket struct {
	at, arrived time.Time
	where       string
}

// GapWindow is rtp_max_gap's measure over a media step: the packets that
// arrived in it and the longest wall-clock interval between consecutive ones,
// or from the last one to the step's end.
type GapWindow struct {
	Packets int
	Max     time.Duration
	Where   string // where Max was
}

// MarkGap opens a gap window at the step's start. The time before its first
// packet does not count: RTP can start a little after the ACK.
func (c *Continuity) MarkGap() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gap, c.gapOpen = nil, true
}

// TakeGap closes the window at end, the step's media end, and measures it:
// the packets due by end, a stalled sender's written late among them, and
// the time from the last one, as it arrived, to end. What arrived after end
// for later (comfort noise once the speech stops) is outside the step.
func (c *Continuity) TakeGap(end time.Time) GapWindow {
	c.mu.Lock()
	defer c.mu.Unlock()
	var w GapWindow
	var last, arrived time.Time
	measure := func(at time.Time, where string) {
		if g := at.Sub(last); g > w.Max {
			w.Max, w.Where = g, where
		}
	}
	for _, p := range c.gap {
		if p.at.After(end) {
			continue
		}
		if w.Packets > 0 {
			measure(p.at, p.where)
		}
		w.Packets++
		last, arrived = p.at, p.arrived
	}
	if w.Packets > 0 {
		last = arrived
		measure(end, "from the last packet to the step's end")
	}
	c.gap, c.gapOpen = nil, false
	return w
}

// SSRCCount is the packets received with one SSRC.
type SSRCCount struct {
	SSRC    uint32
	Packets int
}

type ssrcTrack struct {
	maxSeq    uint16
	badSeq    int  // the sequence that confirms a restart; -1 for none
	probation bool // a new source until two packets in sequence (A.1 MIN_SEQUENTIAL)
	timed     bool
	seq       uint16
	ts        uint32
	at        time.Time
	clock     int
	// An RFC 4733 event's packets all carry its start timestamp and arrive
	// over its duration; the first has the marker (§2.5.1.4). evTS and evAt
	// are the last event start's timestamp and arrival, noted on every
	// packet, a stream's first included; evStart is false when that event's
	// marked start was not seen. Each start is timed once: evGen counts
	// starts, evTimedGen is the last one timed.
	evTS       uint32
	evAt       time.Time
	evStart    bool
	evGen      uint64
	evTimedGen uint64
}

// seeEvent notes when an event starts, before probation decides whether its
// packets are timed. An update whose start was lost is not a start.
func (c *Continuity) seeEvent(s *ssrcTrack, h rtp.Header, at time.Time) {
	if !c.events[h.PayloadType] {
		return
	}
	if h.Marker {
		s.evGen++
		s.evTS, s.evAt, s.evStart = h.Timestamp, at, true
		return
	}
	if !s.evStart || h.Timestamp != s.evTS {
		s.evTS, s.evStart = h.Timestamp, false
	}
}

// ContinuityWindow is what Continuity saw since the last Take.
type ContinuityWindow struct {
	Pairs    int           // in-order packet pairs timed
	Restarts int           // confirmed sequence restarts inside one SSRC
	Restart  string        // the first restart
	Transit  time.Duration // the largest |D|
	Worst    string        // where it was
}

// SetPayloads sets the RTP clock of each dynamic payload type and which
// carry telephone-events.
func (c *Continuity) SetPayloads(clocks map[uint8]int, events map[uint8]bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clocks, c.events = clocks, events
}

// Packet tracks one received RTP packet that arrived at at, written late
// by its sender, when that is known: late is the sender's delay, not the
// path's, and comes off the arrival.
func (c *Continuity) Packet(h rtp.Header, at time.Time, late time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	arrived := at
	at = at.Add(-late)
	// Every packet counts toward the gap: comfort noise, events, duplicates,
	// any SSRC.
	if c.gapOpen {
		c.gap = append(c.gap, gapPacket{at: at, arrived: arrived, where: fmt.Sprintf("before ssrc=%d seq %d", h.SSRC, h.SequenceNumber)})
	}
	if c.ssrcs == nil {
		c.ssrcs = map[uint32]*ssrcTrack{}
	}
	if i := slices.IndexFunc(c.sources, func(s SSRCCount) bool { return s.SSRC == h.SSRC }); i >= 0 {
		c.sources[i].Packets++
	} else {
		c.sources = append(c.sources, SSRCCount{SSRC: h.SSRC, Packets: 1})
	}
	s, ok := c.ssrcs[h.SSRC]
	if !ok {
		s = &ssrcTrack{maxSeq: h.SequenceNumber, badSeq: -1, probation: true}
		c.ssrcs[h.SSRC] = s
		c.seeEvent(s, h, at)
		return
	}
	c.seeEvent(s, h, at)
	if s.probation {
		if s.probation = h.SequenceNumber != s.maxSeq+1; !s.probation {
			c.time(s, h, at)
		}
		s.maxSeq = h.SequenceNumber
		return
	}
	switch delta := h.SequenceNumber - s.maxSeq; {
	case delta == 0:
		return // duplicate
	case delta < maxDropout:
		s.maxSeq, s.badSeq = h.SequenceNumber, -1
		c.time(s, h, at)
	case delta <= 1<<16-maxMisorder:
		if int(h.SequenceNumber) != s.badSeq {
			s.badSeq = int(h.SequenceNumber + 1)
			return
		}
		c.win.Restarts++
		if c.win.Restart == "" {
			c.win.Restart = fmt.Sprintf("ssrc=%d seq %d->%d", h.SSRC, s.maxSeq, h.SequenceNumber)
		}
		s.maxSeq, s.badSeq, s.timed = h.SequenceNumber, -1, false
		c.time(s, h, at)
	}
	// Otherwise late or reordered: sequenced already, not timed.
}

// time measures an in-order packet's relative transit against the SSRC's
// previous timed packet, then makes it the reference.
func (c *Continuity) time(s *ssrcTrack, h rtp.Header, at time.Time) {
	if c.events[h.PayloadType] {
		// Timed once, at its first packet's arrival, as sent at its start.
		if !s.evStart || h.Timestamp != s.evTS || s.evTimedGen == s.evGen {
			return
		}
		s.evTimedGen = s.evGen
		at = s.evAt
	}
	clock := c.clocks[h.PayloadType]
	if clock == 0 {
		// A type the description left out keeps its RFC 3551 clock.
		static, _ := sdp.Static(h.PayloadType)
		clock = static.Clock
	}
	if clock == 0 {
		return
	}
	if s.timed && s.clock == clock {
		elapsed := int64(at.Sub(s.at).Seconds() * float64(clock))
		d := elapsed - int64(int32(h.Timestamp-s.ts))
		transit := time.Duration(d) * time.Second / time.Duration(clock)
		c.win.Pairs++
		if transit.Abs() > c.win.Transit {
			c.win.Transit = transit.Abs()
			c.win.Worst = fmt.Sprintf("ssrc=%d seq %d->%d ts %d->%d after %s", h.SSRC, s.seq, h.SequenceNumber, s.ts, h.Timestamp, at.Sub(s.at).Round(time.Millisecond))
		}
	}
	s.timed, s.seq, s.ts, s.at, s.clock = true, h.SequenceNumber, h.Timestamp, at, clock
}

// Sources is every SSRC received on the call so far, with its packet count.
func (c *Continuity) Sources() []SSRCCount {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.sources)
}

// Take returns the window since the last Take and starts a new one.
func (c *Continuity) Take() ContinuityWindow {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.win
	c.win = ContinuityWindow{}
	return w
}

// PayloadClocks reads the audio section's a=rtpmap lines: each payload
// type's clock, and the telephone-event types.
func PayloadClocks(body []byte) (map[uint8]int, map[uint8]bool) {
	clocks, events := map[uint8]int{}, map[uint8]bool{}
	for _, f := range sdp.Formats(body) {
		if f.Clock > 0 {
			clocks[f.PT] = f.Clock
		}
		if f.Is("telephone-event") {
			events[f.PT] = true
		}
	}
	return clocks, events
}

// EvaluateMaxGap checks `rtp_max_gap=BOUND` on a window: at least one packet
// in the step, and no interval over BOUND. A nil window is a call that was
// not tracked.
func EvaluateMaxGap(bound string, w *GapWindow) assert.Result {
	rule := types.AssertRule{Domain: types.AssertMedia, Subject: "rtp_max_gap", Operator: types.AssertEquals, Value: bound}
	limit, err := time.ParseDuration(bound)
	switch {
	case err != nil || limit <= 0:
		return assert.Result{Rule: rule, Error: fmt.Sprintf("rtp_max_gap needs a positive duration, got %q", bound)}
	case w == nil:
		return assert.Result{Rule: rule, Error: "the call's RTP is not tracked"}
	}
	res := assert.Result{Rule: rule, Actual: fmt.Sprintf("packets=%d max_gap=%s", w.Packets, w.Max.Round(time.Millisecond))}
	switch {
	case w.Packets == 0:
		res.Error = "no RTP received in the step"
	case w.Max > limit:
		res.Error = fmt.Sprintf("RTP gap %s over %s, %s", w.Max.Round(time.Millisecond), limit, w.Where)
	default:
		res.Passed = true
	}
	return res
}

// DefaultContinuityBound is rtp_continuous's |D| bound without one given.
const DefaultContinuityBound = "200ms"

// EvaluateContinuity checks `rtp_continuous[=BOUND]` on a window: at least
// one pair timed, no sequence restart, and no |D| over BOUND. A nil window
// is a call that was not tracked.
func EvaluateContinuity(bound string, w *ContinuityWindow) assert.Result {
	rule := types.AssertRule{Domain: types.AssertMedia, Subject: "rtp_continuous", Operator: types.AssertEquals, Value: bound}
	limit, err := time.ParseDuration(bound)
	switch {
	case err != nil || limit <= 0:
		return assert.Result{Rule: rule, Error: fmt.Sprintf("rtp_continuous needs a positive duration, got %q", bound)}
	case w == nil:
		return assert.Result{Rule: rule, Error: "the call's RTP is not tracked"}
	}
	res := assert.Result{Rule: rule, Actual: fmt.Sprintf("pairs=%d restarts=%d max_transit=%s", w.Pairs, w.Restarts, w.Transit.Round(time.Millisecond))}
	switch {
	case w.Pairs == 0:
		res.Error = "no in-order packet pair timed"
	case w.Restarts > 0:
		res.Error = "sequence restarted inside one SSRC: " + w.Restart
	case w.Transit > limit:
		res.Error = fmt.Sprintf("relative transit %s over %s: %s", w.Transit.Round(time.Millisecond), limit, w.Worst)
	default:
		res.Passed = true
	}
	return res
}
