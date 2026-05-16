package media

import (
	"math"
	"sync"
	"time"

	"github.com/pion/rtp"
	"github.com/zaf/g711"
)

const (
	// payloadTypeUlaw is the RTP payload type for G.711 µ-law (PCMU).
	payloadTypeUlaw = 0
	// payloadTypeCN is the RTP payload type for Comfort Noise (RFC 3389).
	payloadTypeCN = 13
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
	ssrcRecv    map[uint32]struct{}
	packetsRecv int
	rtcpRecv    int
	sumSqRecv   float64
	countRecv   int64
	cnDetected  bool
	clipping    bool

	// outbound tracking
	ssrcSent    map[uint32]struct{}
	packetsSent int
	rtcpSent    int
	sumSqSent   float64
	countSent   int64
}

// New returns a new Collector for the named participant.
func New(participant string) *Collector {
	return &Collector{
		participant: participant,
		ssrcRecv:    make(map[uint32]struct{}),
		ssrcSent:    make(map[uint32]struct{}),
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

	return Stats{
		Participant: c.participant,
		Duration:    dur,
		SSRCRecv:    ssrcRecv,
		SSRCSent:    ssrcSent,
		PacketsRecv: c.packetsRecv,
		PacketsSent: c.packetsSent,
		RTCPRecv:    c.rtcpRecv,
		RTCPSent:    c.rtcpSent,
		EnergyRecv:  energyRecv,
		EnergySent:  energySent,
		CNDetected:  c.cnDetected,
		Clipping:    c.clipping,
	}
}

// OnRTPRead handles an inbound RTP packet.
// It tracks SSRC, packet count, energy (ulaw only), CN detection (PT 13),
// and clipping (first 200ms, threshold ±7800).
func (c *Collector) OnRTPRead(pkt *rtp.Packet, ts time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.ssrcRecv[pkt.Header.SSRC] = struct{}{}
	c.packetsRecv++

	pt := pkt.Header.PayloadType

	// Comfort Noise detection.
	if pt == payloadTypeCN {
		c.cnDetected = true
	}

	// Energy and clipping — ulaw only.
	if pt == payloadTypeUlaw && len(pkt.Payload) > 0 {
		inWindow := c.started && ts.Sub(c.startAt) <= clippingWindow
		for _, b := range pkt.Payload {
			sample := g711.DecodeUlawFrame(b)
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
}

// OnRTPWrite handles an outbound RTP packet.
// It tracks SSRC, packet count, and energy (ulaw only).
func (c *Collector) OnRTPWrite(pkt *rtp.Packet, ts time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.ssrcSent[pkt.Header.SSRC] = struct{}{}
	c.packetsSent++

	if pkt.Header.PayloadType == payloadTypeUlaw && len(pkt.Payload) > 0 {
		for _, b := range pkt.Payload {
			sample := g711.DecodeUlawFrame(b)
			c.sumSqSent += float64(sample) * float64(sample)
			c.countSent++
		}
	}
}

// OnRTCPRead increments the inbound RTCP packet counter.
func (c *Collector) OnRTCPRead() {
	c.mu.Lock()
	c.rtcpRecv++
	c.mu.Unlock()
}

// OnRTCPWrite increments the outbound RTCP packet counter.
func (c *Collector) OnRTCPWrite() {
	c.mu.Lock()
	c.rtcpSent++
	c.mu.Unlock()
}
