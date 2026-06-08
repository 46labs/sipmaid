package media_test

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/media"
)

// makeDTMFPayload builds a 4-byte RFC 4733 telephone-event payload.
//
// Byte 0:  event code (0-15 = digit; 16 = flash)
// Byte 1:  bit7=E (end-of-event), bit6=R (reserved=0), bits0-5=volume (0-63 dBm0 abs)
// Byte 2-3: duration in RTP timebase, big-endian
func makeDTMFPayload(event uint8, endOfEvent bool, volume uint8, duration uint16) []byte {
	var b1 byte
	if endOfEvent {
		b1 |= 0x80
	}
	b1 |= volume & 0x3F
	return []byte{
		event,
		b1,
		byte(duration >> 8),
		byte(duration & 0xff),
	}
}

// makeDTMFPacket builds an RTP packet carrying a telephone-event payload.
// PT defaults to 101 (de facto industry default) but the caller can pass
// any dynamic PT in 96-127.
func makeDTMFPacket(ssrc uint32, pt uint8, rtpTs uint32, seq uint16, payload []byte) *rtp.Packet {
	return &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			SSRC:           ssrc,
			PayloadType:    pt,
			SequenceNumber: seq,
			Timestamp:      rtpTs,
		},
		Payload: payload,
	}
}

func TestOnRTPRead_DTMF_SingleEventStartPacket(t *testing.T) {
	c := media.New("alice")
	// Digit '5', non-final packet, volume -10 dBm0, duration 160 (20ms@8kHz).
	pkt := makeDTMFPacket(0xDEADBEEF, 101, 9000, 1, makeDTMFPayload(5, false, 10, 160))
	c.OnRTPRead(pkt, time.Now())

	stats := c.Stats()
	require.Len(t, stats.DTMFEvents, 1, "one DTMF event expected")
	ev := stats.DTMFEvents[0]
	assert.Equal(t, uint8(5), ev.Event)
	assert.False(t, ev.EndOfEvent, "non-final packet must not flag EndOfEvent")
	assert.Equal(t, uint16(160), ev.Duration)
	assert.Equal(t, uint8(10), ev.Volume)
	assert.Equal(t, uint32(0xDEADBEEF), ev.SSRC)
	assert.Equal(t, uint32(9000), ev.StartTimestamp)
	assert.Equal(t, uint8(101), ev.PayloadType)
}

func TestOnRTPRead_DTMF_MultiPacketSameDigit_Aggregates(t *testing.T) {
	c := media.New("alice")
	now := time.Now()
	// Three packets for the same digit '7': start, mid, end (E=1).
	// RFC 4733: all packets of one event share the same RTP timestamp;
	// duration increases; the final packet has E=1.
	for i, end := range []bool{false, false, true} {
		dur := uint16(160 * (i + 1)) // 160, 320, 480
		pkt := makeDTMFPacket(0xCAFEBABE, 101, 1000, uint16(i+1), makeDTMFPayload(7, end, 10, dur))
		c.OnRTPRead(pkt, now)
	}

	stats := c.Stats()
	require.Len(t, stats.DTMFEvents, 1, "three packets of one digit must collapse to one event")
	ev := stats.DTMFEvents[0]
	assert.Equal(t, uint8(7), ev.Event)
	assert.True(t, ev.EndOfEvent, "EndOfEvent must latch after final packet")
	assert.Equal(t, uint16(480), ev.Duration, "duration must be the last (largest) reported value")
}

func TestOnRTPRead_DTMF_DifferentTimestamps_AreSeparateEvents(t *testing.T) {
	c := media.New("alice")
	now := time.Now()
	// Two distinct digits: '1' at ts=1000, '2' at ts=2000. Same SSRC.
	c.OnRTPRead(makeDTMFPacket(0xCAFEBABE, 101, 1000, 1, makeDTMFPayload(1, true, 10, 160)), now)
	c.OnRTPRead(makeDTMFPacket(0xCAFEBABE, 101, 2000, 2, makeDTMFPayload(2, true, 10, 160)), now)

	stats := c.Stats()
	require.Len(t, stats.DTMFEvents, 2)
	// Order: insertion order — first by ts=1000, then ts=2000.
	events := stats.DTMFEvents
	gotEvents := make(map[uint8]bool)
	for _, e := range events {
		gotEvents[e.Event] = true
	}
	assert.True(t, gotEvents[1], "event '1' expected")
	assert.True(t, gotEvents[2], "event '2' expected")
}

func TestOnRTPRead_DTMF_DifferentSSRCs_AreSeparateEvents(t *testing.T) {
	c := media.New("alice")
	now := time.Now()
	// Same digit + same RTP timestamp but different SSRCs — must NOT merge.
	c.OnRTPRead(makeDTMFPacket(0x11111111, 101, 1000, 1, makeDTMFPayload(5, true, 10, 160)), now)
	c.OnRTPRead(makeDTMFPacket(0x22222222, 101, 1000, 1, makeDTMFPayload(5, true, 10, 160)), now)

	stats := c.Stats()
	assert.Len(t, stats.DTMFEvents, 2)
}

func TestOnRTPRead_DTMF_AnyDynamicPT_Accepted(t *testing.T) {
	// RFC 4733 dynamic PT range is 96-127. The Collector must accept any PT
	// in that range that carries a valid 4-byte telephone-event payload —
	// not just PT 101.
	for _, pt := range []uint8{96, 97, 100, 110, 127} {
		t.Run("PT "+string(rune('A'+pt-96)), func(t *testing.T) {
			c := media.New("alice")
			pkt := makeDTMFPacket(0xAAAA, pt, 5000, 1, makeDTMFPayload(3, true, 10, 160))
			c.OnRTPRead(pkt, time.Now())
			require.Len(t, c.Stats().DTMFEvents, 1, "PT %d should be accepted", pt)
		})
	}
}

func TestOnRTPRead_DTMF_PTBelowDynamicRange_Rejected(t *testing.T) {
	c := media.New("alice")
	// PT 95 is below the dynamic range. Even with a 4-byte payload that
	// would otherwise look like DTMF, the Collector must not treat it as
	// a telephone-event.
	pkt := makeDTMFPacket(0xAAAA, 95, 5000, 1, makeDTMFPayload(3, true, 10, 160))
	c.OnRTPRead(pkt, time.Now())
	assert.Empty(t, c.Stats().DTMFEvents)
}

func TestOnRTPRead_DTMF_StaticAndOutOfRangePT_Rejected(t *testing.T) {
	// Static PTs (ulaw=0, CN=13) and PTs just below the dynamic range
	// (95) must not be classified as DTMF even if the payload shape
	// matches the telephone-event format.
	for _, pt := range []uint8{0, 13, 95} {
		c := media.New("alice")
		pkt := makeDTMFPacket(0xAAAA, pt, 5000, 1, makeDTMFPayload(3, true, 10, 160))
		c.OnRTPRead(pkt, time.Now())
		assert.Empty(t, c.Stats().DTMFEvents, "PT %d must not produce DTMF event", pt)
	}
}

func TestOnRTPRead_DTMF_PayloadLengthNotMultipleOfFour_Rejected(t *testing.T) {
	// A telephone-event PT carrying a payload whose length is not a
	// positive multiple of 4 is malformed; treat as non-DTMF rather
	// than best-effort parsing (false-positive guard).
	for _, n := range []int{0, 1, 2, 3, 5, 6, 7, 9, 159} {
		c := media.New("alice")
		payload := make([]byte, n)
		pkt := makeDTMFPacket(0xAAAA, 101, 5000, 1, payload)
		c.OnRTPRead(pkt, time.Now())
		assert.Empty(t, c.Stats().DTMFEvents, "payload length %d must not produce DTMF event", n)
	}
}

func TestOnRTPRead_DTMF_PackedRedundancyPayload_Aggregates(t *testing.T) {
	// RFC 4733 §2.5.1 redundancy: three copies of digit '5' with
	// monotonically-increasing duration packed into one RTP packet.
	// They share the containing packet's RTP timestamp; the
	// aggregation key (SSRC, RTP timestamp) folds them into ONE
	// stored DTMFEvent (Duration = max, EndOfEvent latches from the
	// final block).
	c := media.New("alice")
	payload := append(append(
		makeDTMFPayload(5, false, 10, 160),
		makeDTMFPayload(5, false, 10, 320)...),
		makeDTMFPayload(5, true, 10, 480)...,
	)
	require.Len(t, payload, 12)
	pkt := makeDTMFPacket(0xCAFEBABE, 101, 7000, 1, payload)
	c.OnRTPRead(pkt, time.Now())

	stats := c.Stats()
	require.Len(t, stats.DTMFEvents, 1, "packed redundancy of one digit must collapse to one event")
	ev := stats.DTMFEvents[0]
	assert.Equal(t, uint8(5), ev.Event)
	assert.True(t, ev.EndOfEvent)
	assert.Equal(t, uint16(480), ev.Duration)
}

func TestOnRTPRead_DTMF_PackedMultiDigitPayload_CollapsesByDesign(t *testing.T) {
	// Pins the codex round 6 finding #1 decision: a packed payload
	// containing distinct digits collapses to a SINGLE stored event
	// because the (SSRC, RTP timestamp) key is shared by all blocks.
	// This is lossy for the hypothetical multi-distinct-digit case —
	// out of scope for cluster-5 cert per the plan decision record,
	// pinned here so the behavior is intentional, not accidental.
	c := media.New("alice")
	payload := append(append(
		makeDTMFPayload(1, true, 10, 160),
		makeDTMFPayload(2, true, 10, 160)...),
		makeDTMFPayload(3, true, 10, 160)...,
	)
	require.Len(t, payload, 12)
	pkt := makeDTMFPacket(0xCAFEBABE, 101, 7000, 1, payload)
	c.OnRTPRead(pkt, time.Now())

	stats := c.Stats()
	require.Len(t, stats.DTMFEvents, 1,
		"multi-digit packed payload collapses to one stored event by design")
	// Event field is whichever block was last written wins NOTHING —
	// in fact it's whichever block was FIRST since aggregation only
	// updates Duration / EndOfEvent on an existing entry. Pin that.
	assert.Equal(t, uint8(1), stats.DTMFEvents[0].Event,
		"first block's Event is preserved (aggregation does not overwrite Event)")
}

func TestOnRTPRead_DTMF_PackedPayload_MalformedBlock_RejectsAll(t *testing.T) {
	// One malformed block (event code 200) invalidates the entire
	// packet — partial parsing would expose us to false positives on
	// payloads that happen to start with a valid telephone-event block.
	c := media.New("alice")
	good := makeDTMFPayload(5, true, 10, 160)
	bad := makeDTMFPayload(0, false, 0, 0)
	bad[0] = 200 // invalid event code
	pkt := makeDTMFPacket(0xAAAA, 101, 5000, 1, append(good, bad...))
	c.OnRTPRead(pkt, time.Now())
	assert.Empty(t, c.Stats().DTMFEvents)
}

func TestOnRTPRead_DTMF_ReservedBitSet_Rejected(t *testing.T) {
	// RFC 4733 §2.5: the R bit (bit 6 of byte 1) is reserved and MUST be 0.
	// A packet with R=1 in the dynamic PT range is treated as non-DTMF.
	c := media.New("alice")
	payload := makeDTMFPayload(5, false, 10, 160)
	payload[1] |= 0x40 // set R bit
	pkt := makeDTMFPacket(0xAAAA, 101, 5000, 1, payload)
	c.OnRTPRead(pkt, time.Now())
	assert.Empty(t, c.Stats().DTMFEvents)
}

func TestOnRTPRead_DTMF_EventCodeOutOfRange_Rejected(t *testing.T) {
	// Valid event codes are 0-16 (RFC 4733 §3.2 + the flash extension).
	// A code of 17+ is undefined; reject as a false-positive guard.
	c := media.New("alice")
	payload := makeDTMFPayload(0, false, 10, 160)
	payload[0] = 200 // invalid event code
	pkt := makeDTMFPacket(0xAAAA, 101, 5000, 1, payload)
	c.OnRTPRead(pkt, time.Now())
	assert.Empty(t, c.Stats().DTMFEvents)
}

func TestOnRTPRead_DTMF_EventBoundaries(t *testing.T) {
	// Pin event-code boundary partitions. event=16 (flash) is the
	// max accept; event=17 is the first reject. Codex round 6 F3.
	cases := []struct {
		name   string
		event  uint8
		accept bool
	}{
		{"event_0_DTMF_zero", 0, true},
		{"event_15_DTMF_D", 15, true},
		{"event_16_flash_max_valid", 16, true},
		{"event_17_just_above_max", 17, false},
		{"event_127", 127, false},
		{"event_255_max_uint8", 255, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := media.New("alice")
			pkt := makeDTMFPacket(0xAAAA, 101, 5000, 1, makeDTMFPayload(tc.event, true, 10, 160))
			c.OnRTPRead(pkt, time.Now())
			got := len(c.Stats().DTMFEvents)
			if tc.accept && got != 1 {
				t.Errorf("event=%d: want accepted (1 event), got %d", tc.event, got)
			}
			if !tc.accept && got != 0 {
				t.Errorf("event=%d: want rejected (0 events), got %d", tc.event, got)
			}
		})
	}
}

func TestOnRTPRead_DTMF_VolumeAndDurationBoundaries(t *testing.T) {
	// Pin volume + duration boundary partitions. Codex round 6 F3.
	cases := []struct {
		name     string
		volume   uint8
		duration uint16
	}{
		{"volume_0_silence", 0, 160},
		{"volume_63_max", 63, 160},
		{"duration_0_zero", 10, 0},
		{"duration_65535_max", 10, 65535},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := media.New("alice")
			pkt := makeDTMFPacket(0xAAAA, 101, 5000, 1, makeDTMFPayload(5, true, tc.volume, tc.duration))
			c.OnRTPRead(pkt, time.Now())
			stats := c.Stats()
			require.Len(t, stats.DTMFEvents, 1)
			assert.Equal(t, tc.volume, stats.DTMFEvents[0].Volume)
			assert.Equal(t, tc.duration, stats.DTMFEvents[0].Duration)
		})
	}
}

func TestOnRTPRead_DTMF_PacketAfterEndOfEvent_DoesNotUnlatch(t *testing.T) {
	// EndOfEvent must latch true and never revert. UDP reorder: the
	// E=1 packet arrives first, a non-E packet arrives second; after
	// the second, EndOfEvent must still be true. Codex round 6 F4.
	c := media.New("alice")
	now := time.Now()
	// First: final packet (E=1, duration=480).
	c.OnRTPRead(makeDTMFPacket(0xCAFE, 101, 9000, 1, makeDTMFPayload(5, true, 10, 480)), now)
	// Then: a stale non-final packet from the same digit (E=0, duration=160).
	c.OnRTPRead(makeDTMFPacket(0xCAFE, 101, 9000, 2, makeDTMFPayload(5, false, 10, 160)), now)

	stats := c.Stats()
	require.Len(t, stats.DTMFEvents, 1)
	assert.True(t, stats.DTMFEvents[0].EndOfEvent,
		"EndOfEvent must latch and never revert after a later non-E packet")
	assert.Equal(t, uint16(480), stats.DTMFEvents[0].Duration,
		"Duration must keep the larger value seen, not the later/smaller one")
}

func TestOnRTPRead_DTMF_DurationDecrease_MaxWins(t *testing.T) {
	// "Duration = max across packets" claim explicitly pinned: a
	// later packet with a SMALLER duration must not overwrite the
	// previously recorded larger duration. Codex round 6 F4.
	c := media.New("alice")
	now := time.Now()
	c.OnRTPRead(makeDTMFPacket(0xCAFE, 101, 9000, 1, makeDTMFPayload(5, false, 10, 800)), now)
	c.OnRTPRead(makeDTMFPacket(0xCAFE, 101, 9000, 2, makeDTMFPayload(5, true, 10, 320)), now)

	stats := c.Stats()
	require.Len(t, stats.DTMFEvents, 1)
	assert.Equal(t, uint16(800), stats.DTMFEvents[0].Duration,
		"Duration must take max, not last-write-wins")
	assert.True(t, stats.DTMFEvents[0].EndOfEvent,
		"EndOfEvent latches independent of duration ordering")
}

func TestStats_DTMFEventsIsDefensiveCopy(t *testing.T) {
	// Mutating the slice returned by Stats() must not affect a
	// subsequent Stats() call. Mirror the RTCP-source-maps defensive-
	// copy test. Codex round 6 F6.
	c := media.New("alice")
	c.OnRTPRead(makeDTMFPacket(0xCAFE, 101, 9000, 1, makeDTMFPayload(5, true, 10, 160)), time.Now())

	first := c.Stats().DTMFEvents
	require.Len(t, first, 1)
	first[0].Event = 99 // mutate the snapshot

	second := c.Stats().DTMFEvents
	require.Len(t, second, 1)
	assert.Equal(t, uint8(5), second[0].Event,
		"Collector internals must not be reachable through the Stats snapshot")
}

func TestOnRTPRead_DTMF_DoesNotPolluteUlawCounters(t *testing.T) {
	// A DTMF packet must not contribute to the ulaw energy / clipping
	// accumulators. PacketsRecv still bumps (it's a real RTP packet);
	// the energy / clipping path must skip.
	c := media.New("alice")
	c.Start()
	pkt := makeDTMFPacket(0xAAAA, 101, 5000, 1, makeDTMFPayload(5, true, 10, 160))
	c.OnRTPRead(pkt, time.Now())
	stats := c.Stats()
	assert.Equal(t, 1, stats.PacketsRecv, "DTMF packets count as RTP packets")
	assert.Zero(t, stats.EnergyRecv, "DTMF must not contribute to ulaw energy")
	assert.False(t, stats.Clipping, "DTMF must not trigger clipping")
}
