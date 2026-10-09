package media_test

import (
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zaf/g711"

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

func TestOnRTPRead_SSRCTracking_Single(t *testing.T) {
	c := media.New("alice")
	pkt := makeRTPPacket(0xDEADBEEF, 0, ulawSilence(160))
	now := time.Now()
	c.OnRTPRead(pkt, now)
	c.OnRTPRead(pkt, now)
	stats := c.Stats()
	assert.Equal(t, 2, stats.PacketsRecv)
	require.Len(t, stats.SSRCRecv, 1)
	assert.Equal(t, uint32(0xDEADBEEF), stats.SSRCRecv[0])
}

func TestOnRTPRead_SSRCTracking_Multiple(t *testing.T) {
	c := media.New("alice")
	now := time.Now()
	c.OnRTPRead(makeRTPPacket(0x1111, 0, ulawSilence(160)), now)
	c.OnRTPRead(makeRTPPacket(0x2222, 0, ulawSilence(160)), now)
	c.OnRTPRead(makeRTPPacket(0x1111, 0, ulawSilence(160)), now)
	stats := c.Stats()
	assert.Equal(t, 3, stats.PacketsRecv)
	assert.Len(t, stats.SSRCRecv, 2)
}

func TestOnRTPWrite_SSRCTracking(t *testing.T) {
	c := media.New("alice")
	pkt := makeRTPPacket(0xCAFEBABE, 0, ulawSilence(160))
	now := time.Now()
	c.OnRTPWrite(pkt, now)
	c.OnRTPWrite(pkt, now)
	stats := c.Stats()
	assert.Equal(t, 2, stats.PacketsSent)
	require.Len(t, stats.SSRCSent, 1)
	assert.Equal(t, uint32(0xCAFEBABE), stats.SSRCSent[0])
}

func TestOnRTPRead_EnergyAccumulation_Silence(t *testing.T) {
	c := media.New("alice")
	// ulaw 0xFF decodes to near-zero; energy should be very low.
	pkt := makeRTPPacket(1, 0, ulawSilence(160))
	now := time.Now()
	for i := 0; i < 10; i++ {
		c.OnRTPRead(pkt, now)
	}
	stats := c.Stats()
	// Silence should produce very low energy (well below the bidirectional threshold of 10.0).
	assert.Less(t, stats.EnergyRecv, 1.0)
}

func TestOnRTPRead_EnergyAccumulation_Tone(t *testing.T) {
	c := media.New("alice")
	// Mid-tone payload: ulaw 0x3F decodes to -1980 (moderate amplitude).
	midSample := g711.DecodeUlawFrame(0x3F)
	t.Logf("ulaw 0x3F decodes to int16: %d", midSample)

	pkt := makeRTPPacket(1, 0, ulawMidTone(160))
	now := time.Now()
	for i := 0; i < 10; i++ {
		c.OnRTPRead(pkt, now)
	}
	stats := c.Stats()
	// Moderate tone should produce energy well above the bidirectional threshold of 10.0.
	assert.Greater(t, stats.EnergyRecv, 10.0)
}

func TestOnRTPWrite_EnergyAccumulation(t *testing.T) {
	c := media.New("alice")
	pkt := makeRTPPacket(1, 0, ulawMidTone(160))
	now := time.Now()
	for i := 0; i < 10; i++ {
		c.OnRTPWrite(pkt, now)
	}
	stats := c.Stats()
	assert.Greater(t, stats.EnergySent, 10.0)
}

func TestOnRTPRead_CNDetection_PT13(t *testing.T) {
	c := media.New("alice")
	// PT 13 = Comfort Noise
	pkt := makeRTPPacket(1, 13, []byte{0x00})
	c.OnRTPRead(pkt, time.Now())
	stats := c.Stats()
	assert.True(t, stats.CNDetected)
}

func TestOnRTPRead_CNDetection_NotTriggeredByOtherPT(t *testing.T) {
	c := media.New("alice")
	pkt := makeRTPPacket(1, 0, ulawSilence(160))
	c.OnRTPRead(pkt, time.Now())
	stats := c.Stats()
	assert.False(t, stats.CNDetected)
}

func TestClipping_MaxAmplitude_Within200ms(t *testing.T) {
	// Clipping is detected within the first 200ms.
	// At 8kHz, 200ms = 1600 samples = 1600 ulaw bytes at 1 byte/sample.
	// A single packet with max-amplitude payload (0x00) within the first 200ms triggers clipping.
	c := media.New("alice")
	c.Start()
	// Deliver packet immediately (within 200ms window).
	pkt := makeRTPPacket(1, 0, ulawMaxAmplitude(160))
	c.OnRTPRead(pkt, time.Now())
	stats := c.Stats()
	assert.True(t, stats.Clipping, "should detect clipping for max-amplitude ulaw in first 200ms")
}

func TestClipping_MaxAmplitude_After200ms(t *testing.T) {
	// Clipping is only checked within first 200ms — packets after that window should not set it.
	c := media.New("alice")
	// Set start time far in the past so packets arrive after 200ms.
	c.Start()
	// Deliver packet at 300ms past start.
	pkt := makeRTPPacket(1, 0, ulawMaxAmplitude(160))
	c.OnRTPRead(pkt, time.Now().Add(300*time.Millisecond))
	stats := c.Stats()
	assert.False(t, stats.Clipping, "should not detect clipping for packets arriving after 200ms")
}

func TestClipping_NormalTone_NoClipping(t *testing.T) {
	c := media.New("alice")
	c.Start()
	pkt := makeRTPPacket(1, 0, ulawMidTone(160))
	c.OnRTPRead(pkt, time.Now())
	stats := c.Stats()
	assert.False(t, stats.Clipping, "mid-tone should not trigger clipping")
}

func TestClipping_NoStart_NotChecked(t *testing.T) {
	// Without a Start(), the clipping window cannot be computed; no clipping should be set.
	c := media.New("alice")
	pkt := makeRTPPacket(1, 0, ulawMaxAmplitude(160))
	c.OnRTPRead(pkt, time.Now())
	stats := c.Stats()
	assert.False(t, stats.Clipping, "clipping check requires Start() to be called")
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
