package media

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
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

// staticClocks are the RTP clocks of the static audio payload types
// (RFC 3551 §6; G.722 runs its RTP clock at 8000).
var staticClocks = map[uint8]int{
	0: 8000, 3: 8000, 4: 8000, 5: 8000, 6: 16000, 7: 8000, 8: 8000, 9: 8000,
	10: 44100, 11: 44100, 12: 8000, 13: 8000, 14: 90000, 15: 8000, 16: 11025,
	17: 22050, 18: 8000,
}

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

// Packet tracks one received RTP packet that arrived at at.
func (c *Continuity) Packet(h rtp.Header, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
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
		c.ssrcs[h.SSRC] = &ssrcTrack{maxSeq: h.SequenceNumber, badSeq: -1, probation: true}
		return
	}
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
		return
	}
	clock := c.clocks[h.PayloadType]
	if clock == 0 {
		clock = staticClocks[h.PayloadType]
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
	_, sections := sdp.Split(body)
	audio, _ := sdp.Audio(sections)
	for _, a := range audio.Attrs {
		v, ok := strings.CutPrefix(a, "a=rtpmap:")
		if !ok {
			continue
		}
		pt, enc, _ := strings.Cut(v, " ")
		name, rest, _ := strings.Cut(enc, "/")
		rate, _, _ := strings.Cut(rest, "/")
		p, perr := strconv.ParseUint(pt, 10, 7)
		r, rerr := strconv.Atoi(rate)
		if perr != nil || rerr != nil || r <= 0 {
			continue
		}
		clocks[uint8(p)] = r
		if strings.EqualFold(name, "telephone-event") {
			events[uint8(p)] = true
		}
	}
	return clocks, events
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
