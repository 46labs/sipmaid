package media_test

import (
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/media"
)

// makeRTPPacket builds a minimal RTP packet with the given SSRC, payload type, and payload.
func makeRTPPacket(ssrc uint32, pt uint8, payload []byte) *rtp.Packet {
	return &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			SSRC:           ssrc,
			PayloadType:    pt,
			SequenceNumber: 1,
			Timestamp:      0,
		},
		Payload: payload,
	}
}

// ulawSilence returns n ulaw-encoded bytes that decode near zero (silence).
// ulaw byte 0xFF decodes to -8 (near silence).
func ulawSilence(n int) []byte {
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = 0xFF // ulaw silence
	}
	return buf
}

// ulawTone returns n ulaw-encoded bytes representing a loud tone.
// ulaw byte 0x00 decodes to the maximum magnitude (~32124), which causes clipping.
func ulawMaxAmplitude(n int) []byte {
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = 0x00 // max positive amplitude in ulaw
	}
	return buf
}

// ulawMidTone returns n ulaw-encoded bytes representing a moderate tone (above energy threshold).
// ulaw 0x3F decodes to -1980 (negative values occupy 0x00..0x7F in the ulaw table).
func ulawMidTone(n int) []byte {
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = 0x3F // decodes to int16(-1980), well above the bidirectional energy threshold
	}
	return buf
}

func TestNew(t *testing.T) {
	c := media.New("alice")
	require.NotNil(t, c)
	stats := c.Stats()
	assert.Equal(t, "alice", stats.Participant)
	assert.Zero(t, stats.PacketsRecv)
	assert.Zero(t, stats.PacketsSent)
}

func TestStartStop_Duration(t *testing.T) {
	c := media.New("alice")
	c.Start()
	// Duration is the wall time between Start and Stop.
	time.Sleep(50 * time.Millisecond)
	c.Stop()
	stats := c.Stats()
	assert.GreaterOrEqual(t, stats.Duration, 40*time.Millisecond)
	assert.Less(t, stats.Duration, 500*time.Millisecond)
}

func TestStopWithoutStart_ZeroDuration(t *testing.T) {
	c := media.New("alice")
	// Stop without Start should not panic and should yield zero duration.
	c.Stop()
	assert.Zero(t, c.Stats().Duration)
}

// TestOnRTP_SSRCTracking: every packet counts, and each SSRC is kept once, on
// the read or the write side.
func TestOnRTP_SSRCTracking(t *testing.T) {
	for _, tc := range []struct {
		name      string
		write     bool
		ssrcs     []uint32 // one packet each, in order
		wantSSRCs []uint32
	}{
		{"read, one SSRC", false, []uint32{0xDEADBEEF, 0xDEADBEEF}, []uint32{0xDEADBEEF}},
		{"read, two SSRCs", false, []uint32{0x1111, 0x2222, 0x1111}, []uint32{0x1111, 0x2222}},
		{"write, one SSRC", true, []uint32{0xCAFEBABE, 0xCAFEBABE}, []uint32{0xCAFEBABE}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := media.New("alice")
			now := time.Now()
			for _, ssrc := range tc.ssrcs {
				pkt := makeRTPPacket(ssrc, 0, ulawSilence(160))
				if tc.write {
					c.OnRTPWrite(pkt, now)
				} else {
					c.OnRTPRead(pkt, now)
				}
			}
			stats := c.Stats()
			packets, ssrcs := stats.PacketsRecv, stats.SSRCRecv
			if tc.write {
				packets, ssrcs = stats.PacketsSent, stats.SSRCSent
			}
			assert.Equal(t, len(tc.ssrcs), packets)
			assert.ElementsMatch(t, tc.wantSSRCs, ssrcs)
		})
	}
}

// TestOnRTP_EnergyAccumulation: ten packets of ulaw silence (0xFF, near zero)
// stay well under the bidirectional threshold of 10.0; ten of a mid tone (0x3F,
// -1980) go well over it, read or written.
func TestOnRTP_EnergyAccumulation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		write   bool
		payload []byte
		loud    bool
	}{
		{"read silence", false, ulawSilence(160), false},
		{"read tone", false, ulawMidTone(160), true},
		{"write tone", true, ulawMidTone(160), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := media.New("alice")
			pkt := makeRTPPacket(1, 0, tc.payload)
			now := time.Now()
			for range 10 {
				if tc.write {
					c.OnRTPWrite(pkt, now)
				} else {
					c.OnRTPRead(pkt, now)
				}
			}
			stats := c.Stats()
			energy := stats.EnergyRecv
			if tc.write {
				energy = stats.EnergySent
			}
			if tc.loud {
				assert.Greater(t, energy, 10.0)
			} else {
				assert.Less(t, energy, 1.0)
			}
		})
	}
}

// TestOnRTPRead_CNDetection: payload type 13 is comfort noise, any other is not.
func TestOnRTPRead_CNDetection(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pt      uint8
		payload []byte
		want    bool
	}{
		{"PT 13", 13, []byte{0x00}, true},
		{"PT 0", 0, ulawSilence(160), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := media.New("alice")
			c.OnRTPRead(makeRTPPacket(1, tc.pt, tc.payload), time.Now())
			assert.Equal(t, tc.want, c.Stats().CNDetected)
		})
	}
}

// CN and audio packets are counted apart; a telephone-event is neither.
func TestOnRTPRead_CNAndAudioCounts(t *testing.T) {
	c := media.New("alice")
	c.OnRTPRead(makeRTPPacket(1, 13, []byte{0x40}), time.Now())
	c.OnRTPRead(makeRTPPacket(2, 13, []byte{0x40}), time.Now())
	c.OnRTPRead(makeRTPPacket(3, 0, ulawSilence(160)), time.Now())
	c.OnRTPRead(makeRTPPacket(4, 101, []byte{0x01, 0x8a, 0x03, 0x20}), time.Now())
	s := c.Stats()
	assert.Equal(t, 2, s.CNRecv)
	assert.Equal(t, 1, s.AudioRecv)
}

// With the negotiated non-audio types set, only other payload types count as
// audio: bundled video and a telephone-event of any shape do not.
func TestOnRTPRead_AudioByNegotiatedTypes(t *testing.T) {
	c := media.New("alice")
	c.SetNonAudioTypes(13, 101, 96)
	c.OnRTPRead(makeRTPPacket(1, 0, ulawSilence(160)), time.Now())
	c.OnRTPRead(makeRTPPacket(2, 101, []byte{0x01}), time.Now())
	c.OnRTPRead(makeRTPPacket(3, 96, make([]byte, 900)), time.Now())
	c.OnRTPRead(makeRTPPacket(4, 13, []byte{0x40}), time.Now())
	s := c.Stats()
	assert.Equal(t, 1, s.AudioRecv)
	assert.Equal(t, 1, s.CNRecv)
}

// A CN packet counts as in speech when it took an audio frame's slot: audio
// one sequence number before and after it on its SSRC, each one frame step
// from it in timestamp, the one after not marked. The frame step comes from
// two consecutive packets, so most cases start with one more audio packet.
func TestOnRTPRead_CNInSpeech(t *testing.T) {
	type pk struct {
		ssrc   uint32
		pt     uint8
		seq    uint16
		ts     uint32
		marker bool
	}
	dtmf := []byte{0x01, 0x8a, 0x03, 0x20}
	for _, tc := range []struct {
		name    string
		pkts    []pk
		want    int
		wantSeq uint16
	}{
		{"filler in a frame's slot", []pk{{1, 0, 9, 1440, false}, {1, 0, 10, 1600, false}, {1, 13, 11, 1760, false}, {1, 0, 12, 1920, false}}, 1, 11},
		{"pause between talkspurts", []pk{{1, 0, 9, 1440, false}, {1, 0, 10, 1600, false}, {1, 13, 11, 1760, false}, {1, 0, 12, 5600, false}}, 0, 0},
		{"pause of several CN", []pk{{1, 0, 9, 1440, false}, {1, 0, 10, 1600, false}, {1, 13, 11, 1760, false}, {1, 13, 12, 1920, false}, {1, 0, 13, 2080, false}}, 0, 0},
		{"CN at the start", []pk{{1, 13, 10, 1600, false}, {1, 0, 11, 1760, false}, {1, 0, 12, 1920, false}}, 0, 0},
		{"telephone-event before the CN", []pk{{1, 0, 9, 1440, false}, {1, 101, 10, 1600, false}, {1, 13, 11, 1760, false}, {1, 0, 12, 1920, false}}, 0, 0},
		{"timestamp wraps", []pk{{1, 0, 9, 4294967040, false}, {1, 0, 10, 4294967200, false}, {1, 13, 11, 64, false}, {1, 0, 12, 224, false}}, 1, 11},
		{"sequence wraps", []pk{{1, 0, 65534, 1440, false}, {1, 0, 65535, 1600, false}, {1, 13, 0, 1760, false}, {1, 0, 1, 1920, false}}, 1, 0},
		{"another SSRC between", []pk{{1, 0, 9, 1440, false}, {1, 0, 10, 1600, false}, {2, 0, 50, 9000, false}, {1, 13, 11, 1760, false}, {2, 0, 51, 9160, false}, {1, 0, 12, 1920, false}}, 1, 11},
		{"CN arrives after the audio past it", []pk{{1, 0, 9, 1440, false}, {1, 0, 10, 1600, false}, {1, 0, 12, 1920, false}, {1, 13, 11, 1760, false}}, 1, 11},
		{"audio before the CN arrives last", []pk{{1, 0, 9, 1440, false}, {1, 13, 11, 1760, false}, {1, 0, 12, 1920, false}, {1, 0, 10, 1600, false}}, 1, 11},
		{"a packet lost on each side", []pk{{1, 0, 9, 1280, false}, {1, 0, 10, 1600, false}, {1, 13, 12, 1920, false}, {1, 0, 14, 2240, false}}, 0, 0},
		{"CN halfway through a silence", []pk{{1, 0, 9, 1440, false}, {1, 0, 10, 1600, false}, {1, 13, 11, 3200, false}, {1, 0, 12, 4800, false}}, 0, 0},
		{"CN repeated", []pk{{1, 0, 9, 1440, false}, {1, 0, 10, 1600, false}, {1, 13, 11, 1760, false}, {1, 13, 11, 1760, false}, {1, 0, 12, 1920, false}}, 1, 11},
		{"filler after the stream's first packet", []pk{{1, 0, 10, 1600, false}, {1, 13, 11, 1760, false}, {1, 0, 12, 1920, false}, {1, 0, 13, 2080, false}}, 1, 11},
		{"no frame step known", []pk{{1, 0, 10, 1600, false}, {1, 13, 11, 1760, false}, {1, 0, 12, 1920, false}}, 0, 0},
		{"stream starting with CN", []pk{{1, 13, 10, 160, true}, {1, 0, 11, 320, false}, {1, 13, 12, 480, false}, {1, 0, 13, 640, false}, {1, 0, 14, 800, false}}, 1, 12},
		{"CN in an audio slot, next audio marked", []pk{{1, 0, 9, 1440, false}, {1, 0, 10, 1600, false}, {1, 13, 11, 1760, false}, {1, 0, 12, 1920, true}}, 1, 11},
		{"only CN known, no step", []pk{{1, 13, 11, 1760, true}, {1, 0, 12, 1920, true}}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := media.New("alice")
			for _, p := range tc.pkts {
				payload := ulawSilence(160)
				switch p.pt {
				case 13:
					payload = []byte{0x40}
				case 101:
					payload = dtmf
				}
				pkt := makeRTPPacket(p.ssrc, p.pt, payload)
				pkt.SequenceNumber, pkt.Timestamp, pkt.Marker = p.seq, p.ts, p.marker
				c.OnRTPRead(pkt, time.Now())
			}
			s := c.Stats()
			assert.Equal(t, tc.want, s.CNInSpeech)
			assert.Equal(t, tc.wantSeq, s.CNInSpeechSeq)
		})
	}
}

// With the negotiated audio types set, a packet on another type is neither
// audio around a CN nor NegotiatedAudioRecv; with none set, all audio counts.
func TestOnRTPRead_NegotiatedAudio(t *testing.T) {
	t.Parallel()
	send := func(c *media.Collector, pt uint8, seq uint16, ts uint32) {
		payload := ulawSilence(160)
		if pt == 13 {
			payload = []byte{0x40}
		}
		pkt := makeRTPPacket(1, pt, payload)
		pkt.SequenceNumber, pkt.Timestamp = seq, ts
		c.OnRTPRead(pkt, time.Now())
	}

	c := media.New("alice")
	c.SetAudioTypes(0)
	send(c, 0, 9, 1440)
	send(c, 0, 10, 1600)
	send(c, 13, 11, 1760)
	send(c, 96, 12, 1920)
	s := c.Stats()
	assert.Equal(t, 0, s.CNInSpeech, "audio on an unnegotiated type")
	assert.Equal(t, 2, s.NegotiatedAudioRecv)
	assert.Equal(t, 3, s.AudioRecv)

	c = media.New("alice")
	c.SetAudioTypes(0)
	send(c, 96, 1, 160)
	assert.Equal(t, 0, c.Stats().NegotiatedAudioRecv, "only an unnegotiated type")

	c = media.New("alice")
	send(c, 96, 1, 160)
	assert.Equal(t, 1, c.Stats().NegotiatedAudioRecv, "no committed session")
}

// TestClipping: clipping is checked on packets in the first 200 ms after Start.
// At 8 kHz that is 1600 samples; one max-amplitude packet (0x00) in the window
// sets it. Later packets, a normal tone, and a collector never started do not.
func TestClipping(t *testing.T) {
	for _, tc := range []struct {
		name    string
		start   bool
		offset  time.Duration
		payload []byte
		want    bool
	}{
		{"max amplitude within 200ms", true, 0, ulawMaxAmplitude(160), true},
		{"max amplitude after 200ms", true, 300 * time.Millisecond, ulawMaxAmplitude(160), false},
		{"normal tone", true, 0, ulawMidTone(160), false},
		// Without a Start() the clipping window cannot be computed.
		{"not started", false, 0, ulawMaxAmplitude(160), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := media.New("alice")
			if tc.start {
				c.Start()
			}
			c.OnRTPRead(makeRTPPacket(1, 0, tc.payload), time.Now().Add(tc.offset))
			assert.Equal(t, tc.want, c.Stats().Clipping)
		})
	}
}

func TestRTCPCounters_PerType_TypedPackets(t *testing.T) {
	c := media.New("alice")
	c.OnRTCPRead(&rtcp.SenderReport{SSRC: 0x1111})
	c.OnRTCPRead(&rtcp.SenderReport{SSRC: 0x1111})
	c.OnRTCPRead(&rtcp.ReceiverReport{SSRC: 0x2222})
	c.OnRTCPRead(&rtcp.SourceDescription{Chunks: []rtcp.SourceDescriptionChunk{{Source: 0x3333}}})
	c.OnRTCPRead(&rtcp.Goodbye{Sources: []uint32{0x4444}})
	c.OnRTCPRead(&rtcp.PictureLossIndication{SenderSSRC: 0x5555})
	c.OnRTCPRead(&rtcp.FullIntraRequest{SenderSSRC: 0x6666})
	c.OnRTCPRead(&rtcp.TransportLayerNack{SenderSSRC: 0x7777})
	c.OnRTCPWrite(&rtcp.SenderReport{SSRC: 0xDEAD})
	stats := c.Stats()

	assert.Equal(t, 2, stats.RTCPRecv.SR)
	assert.Equal(t, 1, stats.RTCPRecv.RR)
	assert.Equal(t, 1, stats.RTCPRecv.SDES)
	assert.Equal(t, 1, stats.RTCPRecv.BYE)
	assert.Equal(t, 1, stats.RTCPRecv.PLI)
	assert.Equal(t, 1, stats.RTCPRecv.FIR)
	assert.Equal(t, 1, stats.RTCPRecv.NACK)
	assert.Equal(t, 0, stats.RTCPRecv.Other)
	assert.Equal(t, 8, stats.RTCPRecv.Total())

	// Source SSRC tracking: every distinct SSRC from each typed packet
	// gets recorded; the two SR{0x1111} reads collapse to one entry
	// with count 2.
	assert.Equal(t, 2, stats.RTCPSourcesRecv[0x1111], "SR ssrc 0x1111 seen twice")
	assert.Equal(t, 1, stats.RTCPSourcesRecv[0x2222])
	assert.Equal(t, 1, stats.RTCPSourcesRecv[0x3333])
	assert.Equal(t, 1, stats.RTCPSourcesRecv[0x4444])
	assert.Equal(t, 1, stats.RTCPSourcesRecv[0x5555])
	assert.Equal(t, 1, stats.RTCPSourcesRecv[0x6666])
	assert.Equal(t, 1, stats.RTCPSourcesRecv[0x7777])

	assert.Equal(t, 1, stats.RTCPSent.SR)
	assert.Equal(t, 1, stats.RTCPSent.Total())
	assert.Equal(t, 1, stats.RTCPSourcesSent[0xDEAD])
}

// TestRTCPCounters_RawPacket_PSFB exercises the diago wire path: PSFB
// and RTPFB packets arrive as *rtcp.RawPacket (diago v0.28.0 does not
// type-promote them). The collector must decode the header and route.
func TestRTCPCounters_RawPacket_PSFB(t *testing.T) {
	c := media.New("alice")

	// Build a real PLI packet via pion's Marshal, then re-wrap as RawPacket
	// so we exercise the same shape diago hands to the collector.
	plyPkt := &rtcp.PictureLossIndication{SenderSSRC: 0xABCD0001, MediaSSRC: 0xABCD0002}
	plyBytes, err := plyPkt.Marshal()
	require.NoError(t, err)
	rawPLI := rtcp.RawPacket(plyBytes)
	c.OnRTCPRead(&rawPLI)

	firPkt := &rtcp.FullIntraRequest{SenderSSRC: 0xABCD0003, MediaSSRC: 0xABCD0004,
		FIR: []rtcp.FIREntry{{SSRC: 0xABCD0004, SequenceNumber: 1}}}
	firBytes, err := firPkt.Marshal()
	require.NoError(t, err)
	rawFIR := rtcp.RawPacket(firBytes)
	c.OnRTCPRead(&rawFIR)

	nackPkt := &rtcp.TransportLayerNack{SenderSSRC: 0xABCD0005, MediaSSRC: 0xABCD0006,
		Nacks: []rtcp.NackPair{{PacketID: 100, LostPackets: 0}}}
	nackBytes, err := nackPkt.Marshal()
	require.NoError(t, err)
	rawNACK := rtcp.RawPacket(nackBytes)
	c.OnRTCPRead(&rawNACK)

	stats := c.Stats()
	assert.Equal(t, 1, stats.RTCPRecv.PLI, "PLI decoded from RawPacket")
	assert.Equal(t, 1, stats.RTCPRecv.FIR, "FIR decoded from RawPacket")
	assert.Equal(t, 1, stats.RTCPRecv.NACK, "NACK decoded from RawPacket")
	assert.Equal(t, 0, stats.RTCPRecv.Other, "feedback types must not fall into Other")

	assert.Equal(t, 1, stats.RTCPSourcesRecv[0xABCD0001], "PLI SenderSSRC tracked")
	assert.Equal(t, 1, stats.RTCPSourcesRecv[0xABCD0003], "FIR SenderSSRC tracked")
	assert.Equal(t, 1, stats.RTCPSourcesRecv[0xABCD0005], "NACK SenderSSRC tracked")
}

// TestRTCPCounters_RawPacket_Other confirms that truly unknown RTCP
// types (e.g., APP) still land in Other rather than crashing.
func TestRTCPCounters_RawPacket_Other(t *testing.T) {
	c := media.New("alice")
	// Empty RawPacket — too short for header parse, must go to Other.
	short := rtcp.RawPacket{}
	c.OnRTCPRead(&short)
	stats := c.Stats()
	assert.Equal(t, 1, stats.RTCPRecv.Other)
}

// TestRTCPCounters_RawPacket_MalformedHeader closes coverage of the
// h.Unmarshal error branch in bumpRTCPCount: ≥8 bytes (long enough to
// pass the len gate) but with an invalid RTCP version, forcing the
// header parser to fail. Must increment Other, not panic.
func TestRTCPCounters_RawPacket_MalformedHeader(t *testing.T) {
	c := media.New("alice")
	// Version 0 (top two bits of byte 0 = 00) — pion/rtcp Header.Unmarshal
	// rejects this with errBadVersion.
	bad := rtcp.RawPacket{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	c.OnRTCPRead(&bad)
	stats := c.Stats()
	assert.Equal(t, 1, stats.RTCPRecv.Other, "malformed header must route to Other")
}

// rawRTCPHeader builds a minimal 8-byte RTCP header with the given
// packet-type and FMT (Count slot). SSRC bytes 4-7 are zero. Used to
// drive the PSFB/RTPFB FMT-routing branches.
func rawRTCPHeader(pt uint8, fmt uint8) rtcp.RawPacket {
	const version2 = 0x80
	// First byte: V=2 (top 2 bits) + P=0 (1 bit) + Count/FMT (5 bits).
	b0 := version2 | (fmt & 0x1F)
	// Length = 1 word (4 bytes after header) so total = 8 bytes.
	return rtcp.RawPacket{b0, pt, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00}
}

// TestRTCPCounters_RawPacket_UnknownPSFBFMT closes the default arm of
// the PSFB FMT switch. PT 206 with FMT outside {1=PLI, 4=FIR} must
// route to Other.
func TestRTCPCounters_RawPacket_UnknownPSFBFMT(t *testing.T) {
	c := media.New("alice")
	// PT=206 (PSFB), FMT=2 (SLI — not handled), should land in Other.
	pkt := rawRTCPHeader(206, 2)
	c.OnRTCPRead(&pkt)
	// PT=206, FMT=15 (reserved) — same.
	pkt2 := rawRTCPHeader(206, 15)
	c.OnRTCPRead(&pkt2)
	stats := c.Stats()
	assert.Equal(t, 2, stats.RTCPRecv.Other)
	assert.Equal(t, 0, stats.RTCPRecv.PLI)
	assert.Equal(t, 0, stats.RTCPRecv.FIR)
}

// TestRTCPCounters_RawPacket_UnknownRTPFBFMT closes the non-NACK arm
// of the RTPFB switch. PT 205 with FMT ≠ 1 must route to Other.
func TestRTCPCounters_RawPacket_UnknownRTPFBFMT(t *testing.T) {
	c := media.New("alice")
	pkt := rawRTCPHeader(205, 3) // TMMBR (RFC 5104) — not handled
	c.OnRTCPRead(&pkt)
	stats := c.Stats()
	assert.Equal(t, 1, stats.RTCPRecv.Other)
	assert.Equal(t, 0, stats.RTCPRecv.NACK)
}

// TestRTCPCounters_RawPacket_UnknownRTCPType closes the outer-default
// arm — Header.Type that is neither PSFB nor RTPFB nor one of the
// pre-typed types diago promotes.
func TestRTCPCounters_RawPacket_UnknownRTCPType(t *testing.T) {
	c := media.New("alice")
	pkt := rawRTCPHeader(207, 0) // PT=207 (XR — Extended Reports)
	c.OnRTCPRead(&pkt)
	stats := c.Stats()
	assert.Equal(t, 1, stats.RTCPRecv.Other)
}

// TestRTCPCounters_IgnoresZeroSourceSSRC pins the trackSource zero-SSRC
// suppression: counters still increment, but RTCPSourcesRecv/Sent
// must not record SSRC 0 (which means "no contributing source" in
// RFC 3550 — tracking it would pollute the cross-leg continuity gate).
func TestRTCPCounters_IgnoresZeroSourceSSRC(t *testing.T) {
	c := media.New("alice")
	c.OnRTCPRead(&rtcp.SenderReport{SSRC: 0})
	c.OnRTCPWrite(&rtcp.SenderReport{SSRC: 0})
	stats := c.Stats()
	assert.Equal(t, 1, stats.RTCPRecv.SR, "counter still increments")
	assert.Equal(t, 1, stats.RTCPSent.SR)
	assert.Empty(t, stats.RTCPSourcesRecv, "SSRC 0 must not be tracked")
	assert.Empty(t, stats.RTCPSourcesSent)
}

// TestRTCPCounters_RawPacket_PaddedPLI exercises a padded PSFB
// fixture: P bit set in the header, padding bytes appended at the
// tail. The SenderSSRC at offset 4 is stable regardless of padding,
// so PLI must still be recognized and the source tracked.
func TestRTCPCounters_RawPacket_PaddedPLI(t *testing.T) {
	c := media.New("alice")
	// Build a real PLI, then append 4 pad bytes and set the P bit.
	pli := &rtcp.PictureLossIndication{SenderSSRC: 0xDADA0001, MediaSSRC: 0xDADA0002}
	body, err := pli.Marshal()
	require.NoError(t, err)
	// Append 4 padding bytes (last byte = pad count per RFC 3550 §6.4).
	padded := append([]byte{}, body...)
	padded = append(padded, 0x00, 0x00, 0x00, 0x04)
	// Set P bit (bit 5 of byte 0) and bump Length field (bytes 2-3) by
	// 1 (additional word).
	padded[0] |= 0x20
	padded[2] = byte((len(padded)/4 - 1) >> 8)
	padded[3] = byte(len(padded)/4 - 1)
	raw := rtcp.RawPacket(padded)
	c.OnRTCPRead(&raw)
	stats := c.Stats()
	assert.Equal(t, 1, stats.RTCPRecv.PLI, "padded PLI must still classify as PLI")
	assert.Equal(t, 1, stats.RTCPSourcesRecv[0xDADA0001])
}

// TestStats_RTCPSourcesMapsAreDefensiveCopies pins that the maps
// returned by Stats() are independent of the collector's internal
// state — mutating the snapshot must not leak back, and the next
// snapshot must reflect new ingestion not the test's mutation.
func TestStats_RTCPSourcesMapsAreDefensiveCopies(t *testing.T) {
	c := media.New("alice")
	c.OnRTCPRead(&rtcp.SenderReport{SSRC: 0x1111})

	s1 := c.Stats()
	require.Equal(t, 1, s1.RTCPSourcesRecv[0x1111])
	// Mutate the snapshot — must NOT bleed back.
	s1.RTCPSourcesRecv[0x9999] = 99
	s1.RTCPSourcesSent[0x8888] = 77

	c.OnRTCPRead(&rtcp.SenderReport{SSRC: 0x2222})
	s2 := c.Stats()
	assert.NotContains(t, s2.RTCPSourcesRecv, uint32(0x9999), "mutation must not leak into collector")
	assert.NotContains(t, s2.RTCPSourcesSent, uint32(0x8888))
	assert.Equal(t, 1, s2.RTCPSourcesRecv[0x1111])
	assert.Equal(t, 1, s2.RTCPSourcesRecv[0x2222])
}

func TestStats_IsSnapshot(t *testing.T) {
	// Stats() should return a value snapshot, not a reference.
	c := media.New("alice")
	pkt := makeRTPPacket(1, 0, ulawSilence(160))
	c.OnRTPRead(pkt, time.Now())
	s1 := c.Stats()
	c.OnRTPRead(pkt, time.Now())
	s2 := c.Stats()
	assert.Equal(t, 1, s1.PacketsRecv)
	assert.Equal(t, 2, s2.PacketsRecv)
}

func TestOnRTPRead_NonUlaw_PT_Ignored(t *testing.T) {
	// Non-ulaw payload types (e.g., PT 8 = PCMA) should not panic.
	// Energy computation only applies to ulaw (PT 0); for other PTs energy stays zero.
	c := media.New("alice")
	pkt := makeRTPPacket(1, 8, []byte{0xAA, 0xBB})
	c.OnRTPRead(pkt, time.Now())
	stats := c.Stats()
	assert.Equal(t, 1, stats.PacketsRecv)
}

// TestOnRTP_VoicedOpaque pins how packets of codecs the collector cannot
// decode count as sound: an Opus frame of a tone does, a DTX-sized frame, a
// telephone-event and comfort noise do not, and G.711 keeps using energy.
func TestOnRTP_VoicedOpaque(t *testing.T) {
	opus := make([]byte, 60)
	for i := range opus {
		opus[i] = byte(i)
	}
	cases := []struct {
		name    string
		pt      uint8
		payload []byte
		voiced  int
	}{
		{"opus tone", 111, opus, 1},
		{"opus dtx", 111, []byte{0xfc, 0xff, 0xfe}, 0},
		{"telephone-event", 101, []byte{5, 0x8a, 0x03, 0x20}, 0},
		{"comfort noise", 13, make([]byte, 20), 0},
		{"ulaw", 0, ulawMidTone(160), 0},
		{"alaw", 8, make([]byte, 160), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := media.New("alice")
			pkt := makeRTPPacket(1, tc.pt, tc.payload)
			c.OnRTPRead(pkt, time.Now())
			c.OnRTPWrite(pkt, time.Now())
			stats := c.Stats()
			assert.Equal(t, tc.voiced, stats.VoicedRecv, "VoicedRecv")
			assert.Equal(t, tc.voiced, stats.VoicedSent, "VoicedSent")
		})
	}
}

// TestOnRTPRead_EnergyAlaw pins that A-law carries energy like µ-law.
func TestOnRTPRead_EnergyAlaw(t *testing.T) {
	c := media.New("alice")
	// A-law 0x2A decodes to a mid-level sample.
	payload := make([]byte, 160)
	for i := range payload {
		payload[i] = 0x2A
	}
	c.OnRTPRead(makeRTPPacket(1, 8, payload), time.Now())
	assert.Greater(t, c.Stats().EnergyRecv, 10.0)
}

// TestCollectorRTCPRoundTrip: a received report block counts when its LSR is
// an SR this participant sent, about that SR's SSRC.
func TestCollectorRTCPRoundTrip(t *testing.T) {
	ntp := uint64(0x0123456789ABCDEF)
	lsr := uint32(ntp >> 16)
	block := func(ssrc, lsr uint32) []rtcp.ReceptionReport {
		return []rtcp.ReceptionReport{{SSRC: ssrc, LastSenderReport: lsr}}
	}
	for _, tt := range []struct {
		name string
		read rtcp.Packet
		want int
	}{
		{"RR echoes our SR", &rtcp.ReceiverReport{SSRC: 0x2222, Reports: block(0x1111, lsr)}, 1},
		{"SR echoes our SR", &rtcp.SenderReport{SSRC: 0x2222, Reports: block(0x1111, lsr)}, 1},
		{"another SSRC", &rtcp.ReceiverReport{SSRC: 0x2222, Reports: block(0x3333, lsr)}, 0},
		{"no SR received yet", &rtcp.ReceiverReport{SSRC: 0x2222, Reports: block(0x1111, 0)}, 0},
		{"an SR we never sent", &rtcp.ReceiverReport{SSRC: 0x2222, Reports: block(0x1111, lsr+1)}, 0},
		{"no report block", &rtcp.ReceiverReport{SSRC: 0x2222}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := media.New("UAC")
			c.Start()
			c.OnRTCPWrite(&rtcp.SenderReport{SSRC: 0x1111, NTPTime: ntp})
			c.OnRTCPRead(tt.read)
			assert.Equal(t, tt.want, c.Stats().RTCPRoundTrips)
			res := media.EvaluateCheck("rtcp_round_trip", c.Stats())
			assert.Equal(t, tt.want > 0, res.Passed)
		})
	}
}

// TestOnRTPAudio_DecodedByCaller: audio the caller decoded (G.722, PT 9) is
// read as G.711 is: energy, sound and clipping both ways, and the packet
// does not count as an opaque voiced one, nor does a late one with no
// samples. Without the audio a G.722 packet is opaque.
func TestOnRTPAudio_DecodedByCaller(t *testing.T) {
	t.Parallel()
	level := func(v int16) []int16 {
		pcm := make([]int16, 160)
		for i := range pcm {
			pcm[i] = v
		}
		return pcm
	}
	payload := make([]byte, 160)
	for _, tc := range []struct {
		name     string
		pcm      []int16
		clipping bool
		sound    bool
	}{
		{"loud", level(12000), true, true},
		{"tone level", level(6000), false, true},
		{"silence", level(0), false, false},
		{"late, no samples", []int16{}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := media.New("alice")
			c.Start()
			pkt := makeRTPPacket(1, 9, payload)
			c.OnRTPReadAudio(pkt, tc.pcm, time.Now())
			c.OnRTPWriteAudio(pkt, tc.pcm, time.Now())
			stats := c.Stats()
			assert.Equal(t, tc.clipping, stats.Clipping, "Clipping")
			assert.Equal(t, tc.sound, !stats.FirstSoundRecv.IsZero(), "sound received")
			assert.Equal(t, tc.sound, !stats.FirstSoundSent.IsZero(), "sound sent")
			assert.Equal(t, tc.sound, stats.EnergyRecv >= 10, "EnergyRecv %.1f", stats.EnergyRecv)
			assert.Equal(t, tc.sound, stats.EnergySent >= 10, "EnergySent %.1f", stats.EnergySent)
			assert.Zero(t, stats.VoicedRecv, "VoicedRecv")
			assert.Zero(t, stats.VoicedSent, "VoicedSent")
		})
	}
	t.Run("not decoded", func(t *testing.T) {
		t.Parallel()
		c := media.New("alice")
		c.Start()
		c.OnRTPRead(makeRTPPacket(1, 9, payload), time.Now())
		stats := c.Stats()
		assert.Equal(t, 1, stats.VoicedRecv, "opaque and voiced")
		assert.Zero(t, stats.EnergyRecv)
	})
}

// TestCollectorRTCPReportBlocks: rtcp_report_ssrc_known passes when every
// received block names an SSRC this participant sent, rtcp_loss_none when
// every block reports no loss. A report with no block passes
// rtcp_report_ssrc_known and fails rtcp_loss_none; with no report neither
// passes.
func TestCollectorRTCPReportBlocks(t *testing.T) {
	t.Parallel()
	const sent = 0x1111
	rr := func(blocks ...rtcp.ReceptionReport) rtcp.Packet {
		return &rtcp.ReceiverReport{SSRC: 0x2222, Reports: blocks}
	}
	for _, tt := range []struct {
		name            string
		read            []rtcp.Packet
		known, lossNone bool
		lossActual      string
	}{
		{"clean RR", []rtcp.Packet{rr(rtcp.ReceptionReport{SSRC: sent})}, true, true, "blocks=1 lossy=0"},
		{"clean SR", []rtcp.Packet{&rtcp.SenderReport{SSRC: 0x2222, Reports: []rtcp.ReceptionReport{{SSRC: sent}}}}, true, true, "blocks=1 lossy=0"},
		{"no block", []rtcp.Packet{rr()}, true, false, "blocks=0 lossy=0"},
		{"no report", nil, false, false, "blocks=0 lossy=0"},
		{"block for SSRC 0", []rtcp.Packet{rr(rtcp.ReceptionReport{SSRC: sent}), rr(rtcp.ReceptionReport{SSRC: 0})}, false, true, "blocks=2 lossy=0"},
		{"block for an SSRC not sent", []rtcp.Packet{rr(rtcp.ReceptionReport{SSRC: 0x3333})}, false, true, "blocks=1 lossy=0"},
		{"cumulative lost 1", []rtcp.Packet{rr(rtcp.ReceptionReport{SSRC: sent}), rr(rtcp.ReceptionReport{SSRC: sent, TotalLost: 1})}, true, false, "blocks=2 lossy=1 first: ssrc=4369 fraction=0 lost=1"},
		{"fraction lost only", []rtcp.Packet{rr(rtcp.ReceptionReport{SSRC: sent, FractionLost: 255})}, true, false, "blocks=1 lossy=1 first: ssrc=4369 fraction=255 lost=0"},
		{"duplicates: cumulative lost -1", []rtcp.Packet{rr(rtcp.ReceptionReport{SSRC: sent, TotalLost: 0xFFFFFF})}, true, true, "blocks=1 lossy=0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := media.New("UAC")
			c.Start()
			c.OnRTPWrite(&rtp.Packet{Header: rtp.Header{SSRC: sent, PayloadType: 0}, Payload: make([]byte, 160)}, time.Now())
			for _, p := range tt.read {
				c.OnRTCPRead(p)
			}
			assert.Equal(t, tt.known, media.EvaluateCheck("rtcp_report_ssrc_known", c.Stats()).Passed)
			res := media.EvaluateCheck("rtcp_loss_none", c.Stats())
			assert.Equal(t, tt.lossNone, res.Passed)
			assert.Equal(t, tt.lossActual, res.Actual)
		})
	}
}
