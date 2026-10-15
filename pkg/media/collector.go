package media

import (
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/zaf/g711"
)

const (
	// payloadTypeUlaw is the RTP payload type for G.711 µ-law (PCMU).
	payloadTypeUlaw = 0
	// payloadTypeAlaw is the RTP payload type for G.711 A-law (PCMA).
	payloadTypeAlaw = 8
	// payloadTypeCN is the RTP payload type for Comfort Noise (RFC 3389).
	payloadTypeCN = 13
	// voicedMinPayload is the payload size above which a packet of a codec
	// the collector cannot decode counts as carrying sound: an Opus frame of
	// a tone runs to tens of bytes, DTX and comfort noise to a few, and a
	// telephone-event to four.
	voicedMinPayload = 10
	// clippingThreshold is the int16 magnitude above which a sample is considered clipped.
	// ±7800 covers the top ~75% of the µ-law range at 8-bit granularity.
	clippingThreshold int16 = 7800
	// clippingWindow is how long after Start() to check for clipping.
	clippingWindow = 200 * time.Millisecond
)

// Collector accumulates per-participant RTP/RTCP statistics.
// It implements the same method signatures as endpoint.RTPObserver without
// importing that package (structural satisfaction; the runner wires them together).
//
// All methods are safe for concurrent use.
type Collector struct {
	mu          sync.Mutex
	participant string

	// time boundaries
	started bool
	startAt time.Time
	stopAt  time.Time

	// inbound tracking
	ssrcRecv            map[uint32]struct{}
	packetsRecv         int
	rtcpRecv            RTCPTypeCounts
	rtcpSourceSSRCsRecv map[uint32]int
	sumSqRecv           float64
	countRecv           int64
	voicedRecv          int
	payloadRecv         map[uint8]int
	cnDetected          bool
	clipping            bool
	// ts_monotonic: highest packet per inbound SSRC, the pairs judged, the
	// pairs whose earlier packet came from a previous media step, and jumps.
	tsRecv      map[uint32]tsPoint
	tsPairs     int
	tsSpans     int
	tsJumpCount int
	tsJumps     []TimestampJump

	// outbound tracking
	ssrcSent            map[uint32]struct{}
	packetsSent         int
	rtcpSent            RTCPTypeCounts
	rtcpSourceSSRCsSent map[uint32]int
	sumSqSent           float64
	countSent           int64
	voicedSent          int
	payloadSent         map[uint8]int
	cnSent              bool

	// DTMF (RFC 4733 telephone-event) receive-side aggregation.
	// dtmfIndex maps (SSRC, RTP timestamp) → position in dtmfEvents so
	// repeated packets for the same digit update an existing entry
	// rather than appending duplicates. dtmfEvents preserves insertion
	// order for the Stats snapshot.
	dtmfIndex  map[dtmfEventKey]int
	dtmfEvents []DTMFEvent
}

// New returns a new Collector for the named participant.
func New(participant string) *Collector {
	return &Collector{
		participant:         participant,
		ssrcRecv:            make(map[uint32]struct{}),
		ssrcSent:            make(map[uint32]struct{}),
		rtcpSourceSSRCsRecv: make(map[uint32]int),
		rtcpSourceSSRCsSent: make(map[uint32]int),
		dtmfIndex:           make(map[dtmfEventKey]int),
		payloadRecv:         make(map[uint8]int),
		payloadSent:         make(map[uint8]int),
	}
}

// Start marks the beginning of the media window.
func (c *Collector) Start() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.started = true
	c.startAt = time.Now()
}

// Stop marks the end of the media window.
func (c *Collector) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		c.stopAt = time.Now()
	}
}

// Stats returns a snapshot of the accumulated statistics.
// RMS energy values are computed from the accumulated sum-of-squares.
func (c *Collector) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Duration
	var dur time.Duration
	if c.started && !c.stopAt.IsZero() {
		dur = c.stopAt.Sub(c.startAt)
	}

	// Build SSRC slices (deterministic: sorted by insertion order is good enough;
	// we just need a stable snapshot so iterate the map).
	ssrcRecv := make([]uint32, 0, len(c.ssrcRecv))
	for s := range c.ssrcRecv {
		ssrcRecv = append(ssrcRecv, s)
	}
	ssrcSent := make([]uint32, 0, len(c.ssrcSent))
	for s := range c.ssrcSent {
		ssrcSent = append(ssrcSent, s)
	}

	// RMS energy
	var energyRecv, energySent float64
	if c.countRecv > 0 {
		energyRecv = math.Sqrt(c.sumSqRecv / float64(c.countRecv))
	}
	if c.countSent > 0 {
		energySent = math.Sqrt(c.sumSqSent / float64(c.countSent))
	}

	// Defensive copies of the RTCP-source maps so callers can't mutate
	// collector internals through the snapshot.
	sourcesRecv := make(map[uint32]int, len(c.rtcpSourceSSRCsRecv))
	for k, v := range c.rtcpSourceSSRCsRecv {
		sourcesRecv[k] = v
	}
	sourcesSent := make(map[uint32]int, len(c.rtcpSourceSSRCsSent))
	for k, v := range c.rtcpSourceSSRCsSent {
		sourcesSent[k] = v
	}

	// Defensive copy of the DTMF events slice so callers can't mutate
	// the Collector's internal log through the snapshot.
	dtmfEvents := make([]DTMFEvent, len(c.dtmfEvents))
	copy(dtmfEvents, c.dtmfEvents)

	return Stats{
		PayloadRecv:        maps.Clone(c.payloadRecv),
		PayloadSent:        maps.Clone(c.payloadSent),
		Participant:        c.participant,
		Duration:           dur,
		SSRCRecv:           ssrcRecv,
		SSRCSent:           ssrcSent,
		PacketsRecv:        c.packetsRecv,
		PacketsSent:        c.packetsSent,
		RTCPRecv:           c.rtcpRecv,
		RTCPSent:           c.rtcpSent,
		RTCPSourcesRecv:    sourcesRecv,
		RTCPSourcesSent:    sourcesSent,
		EnergyRecv:         energyRecv,
		EnergySent:         energySent,
		VoicedRecv:         c.voicedRecv,
		VoicedSent:         c.voicedSent,
		CNDetected:         c.cnDetected,
		CNSent:             c.cnSent,
		Clipping:           c.clipping,
		DTMFEvents:         dtmfEvents,
		TimestampJumps:     slices.Clone(c.tsJumps),
		TimestampJumpCount: c.tsJumpCount,
		TimestampPairs:     c.tsPairs,
		TimestampSpans:     c.tsSpans,
	}
}

// decodeG711 returns the linear sample for a G.711 byte of the given payload
// type, and false for any other payload type.
func decodeG711(pt uint8, b byte) (int16, bool) {
	switch pt {
	case payloadTypeUlaw:
		return g711.DecodeUlawFrame(b), true
	case payloadTypeAlaw:
		return g711.DecodeAlawFrame(b), true
	}
	return 0, false
}

// OnRTPRead handles an inbound RTP packet.
// It tracks SSRC, packet count, energy (G.711 only), voiced packets of
// other codecs, CN detection (PT 13), clipping (first 200ms, threshold
// ±7800), and DTMF telephone-events (cluster 5 #4 — heuristic detection
// on dynamic PT 96-127 with a valid 4-byte payload shape).
func (c *Collector) OnRTPRead(pkt *rtp.Packet, ts time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.ssrcRecv[pkt.SSRC] = struct{}{}
	c.packetsRecv++
	c.payloadRecv[pkt.PayloadType]++

	pt := pkt.PayloadType

	// Comfort Noise detection.
	if pt == payloadTypeCN {
		c.cnDetected = true
	}

	// Energy and clipping — G.711 only.
	if _, g711 := decodeG711(pt, 0); g711 && len(pkt.Payload) > 0 {
		inWindow := c.started && ts.Sub(c.startAt) <= clippingWindow
		for _, b := range pkt.Payload {
			sample, _ := decodeG711(pt, b)
			sq := float64(sample) * float64(sample)
			c.sumSqRecv += sq
			c.countRecv++

			if inWindow && !c.clipping {
				if sample > clippingThreshold || sample < -clippingThreshold {
					c.clipping = true
				}
			}
		}
	}

	// DTMF telephone-event aggregation. parseDTMFEvents returns nil
	// for any payload that doesn't match the RFC 4733 shape — including
	// the static PTs above (ulaw=0, CN=13) — so this is mutually
	// exclusive with the energy / CN paths above. RFC 4733 §2.5 allows
	// multiple events packed in one packet; recordDTMFLocked keys on
	// (SSRC, RTP timestamp), so packed blocks collapse into a single
	// stored DTMFEvent (Duration = max across blocks, EndOfEvent
	// latches if any block sets it). This is faithful to §2.5.1's
	// redundancy use case (the documented intent) and lossy for the
	// hypothetical multi-distinct-digit case (out of scope for
	// cluster-5 cert — see plan decision record).
	events := parseDTMFEvents(pkt)
	for _, ev := range events {
		c.recordDTMFLocked(ev)
	}
	if isVoicedOpaque(pt, pkt.Payload, len(events) > 0) {
		c.voicedRecv++
	}
	// A telephone-event packet carries its event's start timestamp
	// (RFC 4733 §2.3.1), so it is left out of the continuity check.
	if len(events) == 0 {
		c.trackTimestampLocked(pkt, ts)
	}
}

// tsPoint is the highest-sequence packet seen of one inbound SSRC.
type tsPoint struct {
	seq     uint16
	ts      uint32
	arrival time.Time
	// resumed marks a point handed over from an earlier media step.
	resumed bool
}

// TimestampState is the highest-sequence packet seen per inbound SSRC. The
// runner hands it from one media step's collector to the next, so a source
// spliced onto the SSRC between steps (a transfer, an answer) is judged
// across the gap.
type TimestampState map[uint32]tsPoint

// Timestamps returns a copy of the per-SSRC continuity state.
func (c *Collector) Timestamps() TimestampState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(TimestampState(c.tsRecv))
}

// ResumeTimestamps seeds the continuity state from an earlier collector of
// the same participant.
func (c *Collector) ResumeTimestamps(s TimestampState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tsRecv = make(map[uint32]tsPoint, len(s))
	for ssrc, p := range s {
		p.resumed = true
		c.tsRecv[ssrc] = p
	}
}

// TimestampJump is one ts_monotonic violation: inside one SSRC, a packet
// ahead in sequence carried a timestamp that went backwards, or that
// advanced further than the time since the previous packet allows.
type TimestampJump struct {
	SSRC    uint32
	Seq     uint16
	FromTS  uint32
	ToTS    uint32
	Delta   int64 // RTP clock ticks, signed
	Elapsed time.Duration
}

const (
	// tsMaxSeqStep is the furthest ahead in sequence a packet is still
	// judged against the previous one: 60 s at 20 ms. Beyond it the stream
	// is taken to have restarted (RFC 3550 A.1 uses 3000 as MAX_DROPOUT).
	tsMaxSeqStep = 3000
	// tsSlack absorbs jitter and sender bursts.
	tsSlack = 200 * time.Millisecond
	// tsMaxJumpsKept bounds the jumps stored; tsJumpCount counts them all.
	tsMaxJumpsKept = 20
)

// clockRate is the RTP clock of a payload type: 8000 for the static audio
// types PEE-style SBCs carry (RFC 3551 §6; G.722 is 8000 by that table's
// erratum), 48000 for any dynamic type, the highest voice clock (Opus,
// RFC 7587 §4.1), so the bound stays an upper bound when the rtpmap is
// unknown.
func clockRate(pt uint8) float64 {
	switch pt {
	case 0, 3, 4, 5, 7, 8, 9, 12, 13, 15, 18:
		return 8000
	case 6:
		return 16000
	case 10, 11:
		return 44100
	}
	return 48000
}

// trackTimestampLocked judges a packet ahead in sequence of the SSRC's
// highest one so far (RFC 3550 §5.1: "the timestamp ... MUST increase
// linearly and monotonically in time"): its timestamp must not go
// backwards, nor advance further than the time since that packet at the
// payload's clock, plus slack. Lost packets in between do not stop the
// judgment. Reordered and duplicate packets are skipped, and a step beyond
// tsMaxSeqStep restarts the state unjudged. Caller must hold c.mu.
func (c *Collector) trackTimestampLocked(pkt *rtp.Packet, arrival time.Time) {
	if c.tsRecv == nil {
		c.tsRecv = make(map[uint32]tsPoint)
	}
	next := tsPoint{seq: pkt.SequenceNumber, ts: pkt.Timestamp, arrival: arrival}
	prev, ok := c.tsRecv[pkt.SSRC]
	if !ok {
		c.tsRecv[pkt.SSRC] = next
		return
	}
	step := int16(pkt.SequenceNumber - prev.seq)
	if step <= 0 {
		return
	}
	c.tsRecv[pkt.SSRC] = next
	if step > tsMaxSeqStep {
		return
	}
	c.tsPairs++
	if prev.resumed {
		c.tsSpans++
	}
	delta := int64(int32(pkt.Timestamp - prev.ts))
	elapsed := arrival.Sub(prev.arrival)
	limit := int64((elapsed + tsSlack).Seconds() * clockRate(pkt.PayloadType))
	if delta >= 0 && delta <= limit {
		return
	}
	c.tsJumpCount++
	if len(c.tsJumps) < tsMaxJumpsKept {
		c.tsJumps = append(c.tsJumps, TimestampJump{
			SSRC: pkt.SSRC, Seq: pkt.SequenceNumber,
			FromTS: prev.ts, ToTS: pkt.Timestamp, Delta: delta, Elapsed: elapsed,
		})
	}
}

// isVoicedOpaque reports whether a packet of a codec the collector cannot
// decode (anything but G.711 and CN, and not a telephone-event) is large
// enough to carry sound rather than silence or DTX.
func isVoicedOpaque(pt uint8, payload []byte, dtmf bool) bool {
	if dtmf || pt == payloadTypeCN {
		return false
	}
	if _, g711 := decodeG711(pt, 0); g711 {
		return false
	}
	return len(payload) > voicedMinPayload
}

// recordDTMFLocked appends a new DTMF event or updates an existing one
// keyed by (SSRC, RTP timestamp). Subsequent packets for the same key
// update Duration (taking the larger value) and latch EndOfEvent once
// the E bit is seen. Caller must hold c.mu.
func (c *Collector) recordDTMFLocked(ev DTMFEvent) {
	key := dtmfEventKey{ssrc: ev.SSRC, timestamp: ev.StartTimestamp}
	if idx, ok := c.dtmfIndex[key]; ok {
		existing := &c.dtmfEvents[idx]
		if ev.Duration > existing.Duration {
			existing.Duration = ev.Duration
		}
		if ev.EndOfEvent {
			existing.EndOfEvent = true
		}
		return
	}
	c.dtmfEvents = append(c.dtmfEvents, ev)
	c.dtmfIndex[key] = len(c.dtmfEvents) - 1
}

// OnRTPWrite handles an outbound RTP packet.
// It tracks SSRC, packet count, energy (G.711 only), voiced packets of
// other codecs, and CN emission (PT 13). Cluster 5 #5: CNSent latches true so cert assertions can
// verify the local endpoint generated CN regardless of whether the
// peer accepted it on the wire.
func (c *Collector) OnRTPWrite(pkt *rtp.Packet, ts time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.ssrcSent[pkt.SSRC] = struct{}{}
	c.packetsSent++
	c.payloadSent[pkt.PayloadType]++

	pt := pkt.PayloadType
	if pt == payloadTypeCN {
		c.cnSent = true
	}

	if _, g711 := decodeG711(pt, 0); g711 && len(pkt.Payload) > 0 {
		for _, b := range pkt.Payload {
			sample, _ := decodeG711(pt, b)
			c.sumSqSent += float64(sample) * float64(sample)
			c.countSent++
		}
	}
	if isVoicedOpaque(pt, pkt.Payload, len(parseDTMFEvents(pkt)) > 0) {
		c.voicedSent++
	}
}

// OnRTCPRead handles an inbound RTCP packet. The packet's runtime type is
// inspected and the corresponding per-type counter is incremented; the
// source SSRC (or set of SSRCs for SDES/BYE) is also tracked so the
// cross-leg passthrough check can require SSRC continuity.
//
// Diago's RTCP read path (emiago/diago v0.28.0 media/rtp_parse.go:105)
// only constructs SR/RR/SDES/BYE; every other type — including PLI/FIR
// (PSFB=206) and NACK (RTPFB=205) — arrives as *rtcp.RawPacket. The
// raw bytes are decoded via Header() + offset-4 SenderSSRC lookup so
// feedback packets are not silently misfiled into Other.
func (c *Collector) OnRTCPRead(pkt rtcp.Packet) {
	c.mu.Lock()
	bumpRTCPCount(&c.rtcpRecv, c.rtcpSourceSSRCsRecv, pkt)
	c.mu.Unlock()
}

// OnRTCPWrite handles an outbound RTCP packet. Symmetric to OnRTCPRead.
func (c *Collector) OnRTCPWrite(pkt rtcp.Packet) {
	c.mu.Lock()
	bumpRTCPCount(&c.rtcpSent, c.rtcpSourceSSRCsSent, pkt)
	c.mu.Unlock()
}

// bumpRTCPCount routes pkt to the matching counter on cs by runtime
// type. *rtcp.RawPacket is decoded via the wire header to recover the
// PSFB/RTPFB feedback types diago does not type-promote. Caller must
// hold the Collector lock.
func bumpRTCPCount(cs *RTCPTypeCounts, sources map[uint32]int, pkt rtcp.Packet) {
	switch p := pkt.(type) {
	case *rtcp.SenderReport:
		cs.SR++
		trackSource(sources, p.SSRC)
	case *rtcp.ReceiverReport:
		cs.RR++
		trackSource(sources, p.SSRC)
	case *rtcp.SourceDescription:
		cs.SDES++
		for _, ch := range p.Chunks {
			trackSource(sources, ch.Source)
		}
	case *rtcp.Goodbye:
		cs.BYE++
		for _, s := range p.Sources {
			trackSource(sources, s)
		}
	case *rtcp.PictureLossIndication:
		cs.PLI++
		trackSource(sources, p.SenderSSRC)
	case *rtcp.FullIntraRequest:
		cs.FIR++
		trackSource(sources, p.SenderSSRC)
	case *rtcp.TransportLayerNack:
		cs.NACK++
		trackSource(sources, p.SenderSSRC)
	case *rtcp.RawPacket:
		// Diago hands feedback packets through as raw bytes. Decode
		// the header to route, and extract SenderSSRC from offset 4
		// for PSFB/RTPFB per RFC 4585 §6.1 packet shape.
		raw := []byte(*p)
		if len(raw) < 8 {
			cs.Other++
			return
		}
		var h rtcp.Header
		if err := h.Unmarshal(raw); err != nil {
			cs.Other++
			return
		}
		senderSSRC := uint32(raw[4])<<24 | uint32(raw[5])<<16 | uint32(raw[6])<<8 | uint32(raw[7])
		switch h.Type {
		case rtcp.TypePayloadSpecificFeedback: // RFC 4585 §6.3 (PSFB)
			switch h.Count { // FMT field shares the header Count slot
			case rtcp.FormatPLI:
				cs.PLI++
				trackSource(sources, senderSSRC)
			case rtcp.FormatFIR:
				cs.FIR++
				trackSource(sources, senderSSRC)
			default:
				cs.Other++
			}
		case rtcp.TypeTransportSpecificFeedback: // RFC 4585 §6.2 (RTPFB)
			// FMT=1 is Generic NACK; other FMTs (TMMBR, etc.) fall through.
			if h.Count == 1 {
				cs.NACK++
				trackSource(sources, senderSSRC)
			} else {
				cs.Other++
			}
		default:
			cs.Other++
		}
	default:
		cs.Other++
	}
}

func trackSource(m map[uint32]int, ssrc uint32) {
	if ssrc == 0 {
		// SSRC 0 is "no contributing source" / unknown — don't track.
		return
	}
	m[ssrc]++
}
