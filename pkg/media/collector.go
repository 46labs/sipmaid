package media

import (
	"fmt"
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
	// soundRMS is the G.711 packet RMS above which it carries sound: µ-law
	// and A-law silence decode to a handful of counts, speech to thousands.
	soundRMS = 64
)

// Collector accumulates per-participant RTP/RTCP statistics.
// It implements the same method signatures as endpoint.RTPObserver without
// importing that package (structural satisfaction; the runner wires them together).
//
// All methods are safe for concurrent use.
type Collector struct {
	mu          sync.Mutex
	participant string

	// time boundaries; windowAt starts the first-200 ms window no_clipping
	// and level_steady read: Start, or later StartWindow.
	started  bool
	startAt  time.Time
	windowAt time.Time
	stopAt   time.Time

	// inbound tracking
	ssrcRecv            map[uint32]struct{}
	packetsRecv         int
	rtcpRecv            RTCPTypeCounts
	rtcpSourceSSRCsRecv map[uint32]int
	sumSqRecv           float64
	countRecv           int64
	voicedRecv          int
	firstSoundRecv      time.Time
	payloadRecv         map[uint8]int
	cnDetected          bool
	// dtmfRecv counts, by payload type, packets shaped as a telephone-event.
	dtmfRecv map[uint8]int
	clipping bool
	// speech holds each inbound SSRC's latest packets by sequence number, to
	// find a CN packet in an audio frame's slot (cnInSpeech, the first one's
	// seq and SSRC).
	speech         map[uint32]*speechTrack
	cnInSpeech     int
	cnInSpeechSeq  uint16
	cnInSpeechSSRC uint32
	// levelsRecv is the level of each received audio packet with samples in
	// the clipping window, in arrival order.
	levelsRecv []PacketLevel

	// outbound tracking
	ssrcSent            map[uint32]struct{}
	packetsSent         int
	rtcpSent            RTCPTypeCounts
	rtcpSourceSSRCsSent map[uint32]int
	sumSqSent           float64
	countSent           int64
	voicedSent          int
	firstSoundSent      time.Time
	payloadSent         map[uint8]int
	cnSent              bool

	// srSent maps the LSR value of each SR this participant sent (the middle
	// 32 bits of its NTP time, RFC 3550 §6.4.1) to the SR's SSRC.
	// roundTrips counts received report blocks that echo one of them.
	srSent     map[uint32]uint32
	roundTrips int
	// blocks counts the received report blocks by the SSRC each names;
	// lossy counts those that report loss, firstLoss describes the first.
	blocks    map[uint32]int
	lossy     int
	firstLoss string

	// cnTypes are dynamic payload types negotiated for CN, besides 13.
	cnTypes []uint8
	// nonAudio are negotiated non-audio payload types; nil when none were.
	nonAudio []uint8
	// audioTypes are the negotiated audio payload types; nil before a
	// committed session.
	audioTypes []uint8

	// DTMF (RFC 4733 telephone-event) receive-side aggregation.
	// dtmfIndex maps (SSRC, RTP timestamp) → position in dtmfEvents so
	// repeated packets for the same digit update an existing entry
	// rather than appending duplicates. dtmfEvents preserves insertion
	// order for the Stats snapshot.
	dtmfIndex  map[dtmfEventKey]int
	dtmfEvents []DTMFEvent

	// pcm holds a G.711 packet's samples while it is measured. Guarded by mu.
	pcm []int16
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
		dtmfRecv:            make(map[uint8]int),
		payloadSent:         make(map[uint8]int),
		srSent:              make(map[uint32]uint32),
		blocks:              make(map[uint32]int),
		speech:              make(map[uint32]*speechTrack),
	}
}

// speechRing is how many of an SSRC's latest packets trackSpeechLocked keeps,
// by sequence number, so a packet reordered among its neighbours still meets
// them.
const speechRing = 16

// speechPacket is a received RTP packet's kind, seq, timestamp and marker;
// counted marks a CN already counted.
type speechPacket struct {
	seq     uint16
	ts      uint32
	kind    uint8
	marker  bool
	valid   bool
	counted bool
}

// speechTrack is one SSRC's latest packets and its frame step: the timestamp
// step between two audio packets one sequence number apart, the second not
// marked as a talkspurt's start.
type speechTrack struct {
	ring [speechRing]speechPacket
	step uint32
}

func (t *speechTrack) at(seq uint16) *speechPacket {
	p := &t.ring[seq%speechRing]
	if !p.valid || p.seq != seq {
		return nil
	}
	return p
}

const (
	packetOther uint8 = iota
	packetAudio
	packetCN
)

// trackSpeechLocked counts a CN packet that took an audio frame's slot: audio
// packets one sequence number before and after it on its SSRC, each one frame
// step from it in timestamp, as a sender filling a missed frame sends it. A
// pause longer than one frame moves the next audio's timestamp further on;
// one CN in a one-frame pause counts, as it looks the same. The marker does
// not tell them apart: a sender that marks the audio after any CN (RFC 3551
// §4.1) marks it after a filled frame too. Every CN kept is checked
// again on each arrival, so one whose neighbour, or the step, came later
// still counts. Caller holds mu.
func (c *Collector) trackSpeechLocked(pkt *rtp.Packet, kind uint8) {
	t := c.speech[pkt.SSRC]
	if t == nil {
		t = &speechTrack{}
		c.speech[pkt.SSRC] = t
	}
	seq := pkt.SequenceNumber
	if t.at(seq) != nil {
		return // a duplicate
	}
	t.ring[seq%speechRing] = speechPacket{seq: seq, ts: pkt.Timestamp, kind: kind, marker: pkt.Marker, valid: true}
	for _, s := range []uint16{seq - 1, seq} {
		a, b := t.at(s), t.at(s+1)
		if a != nil && b != nil && a.kind == packetAudio && b.kind == packetAudio && !b.marker {
			t.step = b.ts - a.ts
		}
	}
	for i := range t.ring {
		cn := &t.ring[i]
		if !cn.valid || cn.kind != packetCN || cn.counted {
			continue
		}
		prev, next := t.at(cn.seq-1), t.at(cn.seq+1)
		if prev == nil || next == nil ||
			prev.kind != packetAudio || next.kind != packetAudio ||
			t.step == 0 || cn.ts-prev.ts != t.step || next.ts-cn.ts != t.step {
			continue
		}
		cn.counted = true
		if c.cnInSpeech == 0 {
			c.cnInSpeechSeq, c.cnInSpeechSSRC = cn.seq, pkt.SSRC
		}
		c.cnInSpeech++
	}
}

// SetCNTypes sets the payload types negotiated for CN (a dynamic CN/8000),
// besides the static 13.
func (c *Collector) SetCNTypes(pts ...uint8) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cnTypes = append([]uint8(nil), pts...)
}

// SetNonAudioTypes sets the negotiated non-audio payload types AudioRecv excludes.
func (c *Collector) SetNonAudioTypes(pts ...uint8) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nonAudio = append([]uint8(nil), pts...)
}

// SetAudioTypes sets the negotiated audio payload types, the only ones
// NegotiatedAudioRecv counts and cn_in_speech_absent reads as audio.
func (c *Collector) SetAudioTypes(pts ...uint8) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.audioTypes = append([]uint8(nil), pts...)
}

func (c *Collector) isCN(pt uint8) bool {
	return pt == payloadTypeCN || slices.Contains(c.cnTypes, pt)
}

// Start marks the beginning of the media window.
func (c *Collector) Start() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.started = true
	c.startAt = time.Now()
	c.windowAt = c.startAt
}

// StartWindow starts the first-200 ms window now: the step's media became
// ready after Start (an ICE leg connecting), and what a packet before it
// recorded for the window (its level, clipping) is dropped.
func (c *Collector) StartWindow() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.windowAt = time.Now()
	c.levelsRecv = nil
	c.clipping = false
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

	// By payload type, with the types as negotiated now: a delayed offer may
	// settle them after its first packets arrived.
	var cnRecv, audioRecv, negotiatedRecv int
	for pt, n := range c.payloadRecv {
		if slices.Contains(c.audioTypes, pt) {
			negotiatedRecv += n - c.dtmfRecv[pt]
		}
		switch {
		case c.isCN(pt):
			cnRecv += n
		case c.nonAudio != nil:
			if !slices.Contains(c.nonAudio, pt) {
				audioRecv += n
			}
		default:
			audioRecv += n - c.dtmfRecv[pt]
		}
	}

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
	sourcesRecv := maps.Clone(c.rtcpSourceSSRCsRecv)
	sourcesSent := maps.Clone(c.rtcpSourceSSRCsSent)

	// Defensive copy of the DTMF events slice so callers can't mutate
	// the Collector's internal log through the snapshot.
	dtmfEvents := make([]DTMFEvent, len(c.dtmfEvents))
	copy(dtmfEvents, c.dtmfEvents)

	return Stats{
		PayloadRecv:         maps.Clone(c.payloadRecv),
		PayloadSent:         maps.Clone(c.payloadSent),
		Participant:         c.participant,
		Duration:            dur,
		SSRCRecv:            ssrcRecv,
		SSRCSent:            ssrcSent,
		PacketsRecv:         c.packetsRecv,
		PacketsSent:         c.packetsSent,
		RTCPRecv:            c.rtcpRecv,
		RTCPRoundTrips:      c.roundTrips,
		RTCPBlocksRecv:      maps.Clone(c.blocks),
		RTCPLossyRecv:       c.lossy,
		RTCPFirstLoss:       c.firstLoss,
		RTCPSent:            c.rtcpSent,
		RTCPSourcesRecv:     sourcesRecv,
		RTCPSourcesSent:     sourcesSent,
		EnergyRecv:          energyRecv,
		EnergySent:          energySent,
		VoicedRecv:          c.voicedRecv,
		VoicedSent:          c.voicedSent,
		FirstSoundRecv:      c.firstSoundRecv,
		FirstSoundSent:      c.firstSoundSent,
		CNDetected:          c.cnDetected || cnRecv > 0,
		CNRecv:              cnRecv,
		CNInSpeech:          c.cnInSpeech,
		CNInSpeechSeq:       c.cnInSpeechSeq,
		CNInSpeechSSRC:      c.cnInSpeechSSRC,
		AudioRecv:           audioRecv,
		NegotiatedAudioRecv: negotiatedAudio(c.audioTypes, negotiatedRecv, audioRecv),
		CNSent:              c.cnSent,
		Clipping:            c.clipping,
		LevelsRecv:          slices.Clone(c.levelsRecv),
		DTMFEvents:          dtmfEvents,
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

// samples returns pcm when the caller decoded the packet, the packet's
// samples when it is G.711, and nil for audio the collector cannot read.
// Caller holds mu; the result is valid until the next call.
func (c *Collector) samples(pkt *rtp.Packet, pcm []int16) []int16 {
	if pcm != nil {
		return pcm
	}
	if _, isG711 := decodeG711(pkt.PayloadType, 0); !isG711 || len(pkt.Payload) == 0 {
		return nil
	}
	c.pcm = c.pcm[:0]
	for _, b := range pkt.Payload {
		s, _ := decodeG711(pkt.PayloadType, b)
		c.pcm = append(c.pcm, s)
	}
	return c.pcm
}

// OnRTPRead handles an inbound RTP packet.
// It tracks SSRC, packet count, energy (G.711 only), voiced packets of
// other codecs, CN detection (PT 13), clipping (first 200ms, threshold
// ±7800), and DTMF telephone-events (heuristic: dynamic PT 96-127 with a
// valid 4-byte payload shape).
func (c *Collector) OnRTPRead(pkt *rtp.Packet, ts time.Time) {
	c.OnRTPReadAudio(pkt, nil, ts)
}

// OnRTPReadAudio is OnRTPRead with the packet's audio decoded by the
// caller: G.722, whose decoder must follow the stream from its start, which
// a collector installed for one step does not see. Its energy, sound and
// clipping are read from pcm as G.711's are from the payload.
func (c *Collector) OnRTPReadAudio(pkt *rtp.Packet, pcm []int16, ts time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.ssrcRecv[pkt.SSRC] = struct{}{}
	c.packetsRecv++
	c.payloadRecv[pkt.PayloadType]++

	pt := pkt.PayloadType

	// Comfort Noise carries no sound, events or codec audio.
	if c.isCN(pt) {
		c.cnDetected = true
		c.trackSpeechLocked(pkt, packetCN)
		return
	}

	audio := c.samples(pkt, pcm)
	if c.firstSoundRecv.IsZero() && hasSound(pkt, audio) {
		c.firstSoundRecv = ts
	}

	// Energy and clipping: G.711, or audio the caller decoded.
	if audio != nil {
		inWindow := c.started && !ts.Before(c.windowAt) && ts.Sub(c.windowAt) <= clippingWindow
		if inWindow && len(audio) > 0 {
			c.levelsRecv = append(c.levelsRecv, PacketLevel{SSRC: pkt.SSRC, Seq: pkt.SequenceNumber, DBFS: levelDBFS(audio)})
		}
		for _, sample := range audio {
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
	// hypothetical multi-distinct-digit case, which is out of scope.
	events := parseDTMFEvents(pkt)
	for _, ev := range events {
		c.recordDTMFLocked(ev)
	}
	if len(events) > 0 {
		c.dtmfRecv[pt]++
	}
	if audio == nil && isVoicedOpaque(pt, pkt.Payload, len(events) > 0) {
		c.voicedRecv++
	}
	kind := packetAudio
	if len(events) > 0 || (c.nonAudio != nil && slices.Contains(c.nonAudio, pt)) ||
		(c.audioTypes != nil && !slices.Contains(c.audioTypes, pt)) {
		kind = packetOther
	}
	c.trackSpeechLocked(pkt, kind)
}

// levelDBFS is a packet's RMS level in dBFS, a full-scale sine at 0, and
// levelFloor for silence: a muted packet among a tone's counts as far below
// it.
func levelDBFS(audio []int16) float64 {
	var sq float64
	for _, s := range audio {
		sq += float64(s) * float64(s)
	}
	rms := math.Sqrt(sq / float64(len(audio)))
	if rms == 0 {
		return levelFloor
	}
	return max(20*math.Log10(rms/32768)+10*math.Log10(2), levelFloor)
}

// hasSound reports a packet carrying sound: its audio (G.711, or decoded by
// the caller) above silence, or with none, a packet isVoicedOpaque counts.
// Decoded audio with no samples (a late G.722 packet) is no sound.
func hasSound(pkt *rtp.Packet, audio []int16) bool {
	if audio == nil {
		return isVoicedOpaque(pkt.PayloadType, pkt.Payload, len(parseDTMFEvents(pkt)) > 0)
	}
	if len(audio) == 0 {
		return false
	}
	var sq float64
	for _, s := range audio {
		sq += float64(s) * float64(s)
	}
	return math.Sqrt(sq/float64(len(audio))) > soundRMS
}

// isVoicedOpaque reports whether a packet of a codec the collector cannot
// decode (anything but G.711 and CN, and not a telephone-event) is large
// enough to carry sound rather than silence or DTX.
func isVoicedOpaque(pt uint8, payload []byte, dtmf bool) bool {
	if dtmf || pt == payloadTypeCN {
		return false
	}
	if _, isG711 := decodeG711(pt, 0); isG711 {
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
// other codecs, and CN emission (PT 13). CNSent latches true, so assertions
// can verify the local endpoint generated CN whether or not the peer
// accepted it.
func (c *Collector) OnRTPWrite(pkt *rtp.Packet, ts time.Time) {
	c.OnRTPWriteAudio(pkt, nil, ts)
}

// OnRTPWriteAudio is OnRTPWrite with the packet's audio decoded by the
// caller (see OnRTPReadAudio).
func (c *Collector) OnRTPWriteAudio(pkt *rtp.Packet, pcm []int16, ts time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.ssrcSent[pkt.SSRC] = struct{}{}
	c.packetsSent++
	c.payloadSent[pkt.PayloadType]++

	pt := pkt.PayloadType
	if c.isCN(pt) {
		c.cnSent = true
		return
	}
	audio := c.samples(pkt, pcm)
	if c.firstSoundSent.IsZero() && hasSound(pkt, audio) {
		c.firstSoundSent = ts
	}

	for _, sample := range audio {
		c.sumSqSent += float64(sample) * float64(sample)
		c.countSent++
	}
	if audio == nil && isVoicedOpaque(pt, pkt.Payload, len(parseDTMFEvents(pkt)) > 0) {
		c.voicedSent++
	}
}

// OnRTCPRead handles an inbound RTCP packet. The packet's runtime type is
// inspected and the corresponding per-type counter is incremented; the
// source SSRC (or set of SSRCs for SDES/BYE) is also tracked so the
// cross-leg passthrough check can require SSRC continuity.
//
// Diago's RTCP read path (media/rtp_parse.go) only constructs
// SR/RR/SDES/BYE; every other type — including PLI/FIR
// (PSFB=206) and NACK (RTPFB=205) — arrives as *rtcp.RawPacket. The
// raw bytes are decoded via Header() + offset-4 SenderSSRC lookup so
// feedback packets are not silently misfiled into Other.
func (c *Collector) OnRTCPRead(pkt rtcp.Packet) {
	c.mu.Lock()
	bumpRTCPCount(&c.rtcpRecv, c.rtcpSourceSSRCsRecv, pkt)
	var reports []rtcp.ReceptionReport
	switch p := pkt.(type) {
	case *rtcp.SenderReport:
		reports = p.Reports
	case *rtcp.ReceiverReport:
		reports = p.Reports
	}
	for _, r := range reports {
		if ssrc, ok := c.srSent[r.LastSenderReport]; ok && r.LastSenderReport != 0 && ssrc == r.SSRC {
			c.roundTrips++
		}
		c.blocks[r.SSRC]++
		// Cumulative lost is a signed 24-bit count: duplicates make it
		// negative (RFC 3550 §6.4.1).
		if lost := int32(r.TotalLost<<8) >> 8; r.FractionLost > 0 || lost > 0 { //nolint:gosec // the 24 bits sign-extend
			if c.lossy == 0 {
				c.firstLoss = fmt.Sprintf("ssrc=%d fraction=%d lost=%d", r.SSRC, r.FractionLost, lost)
			}
			c.lossy++
		}
	}
	c.mu.Unlock()
}

// OnRTCPWrite handles an outbound RTCP packet. Symmetric to OnRTCPRead, and
// keeps each SR's LSR value for rtcp_round_trip.
func (c *Collector) OnRTCPWrite(pkt rtcp.Packet) {
	c.mu.Lock()
	bumpRTCPCount(&c.rtcpSent, c.rtcpSourceSSRCsSent, pkt)
	if sr, ok := pkt.(*rtcp.SenderReport); ok {
		c.srSent[uint32(sr.NTPTime>>16)] = sr.SSRC
	}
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

// negotiatedAudio is the audio received on a negotiated audio type, or with
// none known yet (no committed session), all audio received.
func negotiatedAudio(types []uint8, negotiated, all int) int {
	if types == nil {
		return all
	}
	return negotiated
}
