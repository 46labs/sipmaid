package media_test

import (
	"testing"
	"time"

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

func TestRTCPCounters(t *testing.T) {
	c := media.New("alice")
	c.OnRTCPRead()
	c.OnRTCPRead()
	c.OnRTCPWrite()
	stats := c.Stats()
	assert.Equal(t, 2, stats.RTCPRecv)
	assert.Equal(t, 1, stats.RTCPSent)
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
