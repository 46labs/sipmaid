package endpoint

import (
	"encoding/base64"
	"net"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
	"github.com/pion/srtp/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/rtpmux"
)

// continuityPeer sends RTP into a tracked transport's RTP port and waits
// until the transport has delivered each packet, which it does after
// tracking it.
type continuityPeer struct {
	t    *testing.T
	m    *rtpTransport
	conn *net.UDPConn
	enc  *srtp.Context // encrypts when set
	pt   uint8
}

func newContinuityPeer(t *testing.T, cfg transportConfig) *continuityPeer {
	cfg.track = true
	m, err := newRTPTransport(net.IPv4(127, 0, 0, 1), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.pair.Close() })
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return &continuityPeer{t: t, m: m, conn: conn}
}

// send writes n 20 ms packets at 8 kHz of ssrc from seq/ts, plaintext when
// plain even with a key set.
func (p *continuityPeer) send(ssrc uint32, seq uint16, ts uint32, n int, plain bool) {
	p.t.Helper()
	for i := range n {
		raw, err := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: p.pt, SSRC: ssrc, SequenceNumber: seq + uint16(i), Timestamp: ts + uint32(i)*160}, Payload: make([]byte, 160)}).Marshal()
		require.NoError(p.t, err)
		if p.enc != nil && !plain {
			raw, err = p.enc.EncryptRTP(nil, raw, nil)
			require.NoError(p.t, err)
		}
		p.write(raw)
	}
}

func (p *continuityPeer) write(b []byte) {
	p.t.Helper()
	_, err := p.conn.WriteTo(b, p.m.rtp.LocalAddr())
	require.NoError(p.t, err)
	if rtpmux.IsRTCP(b) {
		readFrom(p.t, p.m.pair.RTCP())
	} else {
		readFrom(p.t, p.m.pair.RTP())
	}
}

func (p *continuityPeer) take() mediapkg.ContinuityWindow {
	w, ok := p.m.takeContinuity()
	require.True(p.t, ok)
	return w
}

// Back-to-back sends arrive about 20 ms early per packet, so a continuous
// stream stays well under this; a splice is far over it.
const continuousMax = 100 * time.Millisecond

// TestTransportContinuity: the transport tracks what arrives between takes,
// so a splice sent between two takes (during signaling) lands in the next.
func TestTransportContinuity(t *testing.T) {
	t.Parallel()

	p := newContinuityPeer(t, transportConfig{mux: true})
	p.pt = 96 // no static clock: its clock comes from the rtpmap follow reads
	p.m.follow([]byte("v=0\r\nm=audio 4000 RTP/AVP 96\r\na=rtpmap:96 G726-32/8000\r\n"))

	p.send(1, 100, 5000, 10, false)
	w := p.take()
	assert.Equal(t, 8, w.Pairs)
	assert.Less(t, w.Transit, continuousMax, w.Worst)

	p.send(1, 110, 1_000_006_600, 5, false) // same SSRC, sequence on, timestamp +1e9
	w = p.take()
	assert.Greater(t, w.Transit, time.Hour, w.Worst)

	p.send(2, 7, 42, 10, false) // a new SSRC is compliant
	p.write(testRTCP)           // RTCP on the RTP port is not tracked
	w = p.take()
	assert.Equal(t, 8, w.Pairs)
	assert.Less(t, w.Transit, continuousMax, w.Worst)

	untracked, err := newRTPTransport(net.IPv4(127, 0, 0, 1), transportConfig{mux: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = untracked.pair.Close() })
	_, ok := untracked.takeContinuity()
	assert.False(t, ok)
}

// TestTransportContinuitySDES: only authenticated SRTP is tracked, so a
// spoofed plaintext packet with a jumped timestamp is not a splice.
func TestTransportContinuitySDES(t *testing.T) {
	t.Parallel()

	p80 := srtp.ProtectionProfileAes128CmHmacSha1_80
	p := newContinuityPeer(t, transportConfig{profile: p80})
	p.send(9, 1, 0, 3, true) // before a key: nothing to authenticate against
	p.m.follow(sdesAudio(base64.StdEncoding.EncodeToString(testKey)))
	enc, err := srtp.CreateContext(testKey[:16], testKey[16:30], p80)
	require.NoError(t, err)
	p.enc = enc

	p.send(1, 100, 5000, 10, false)
	p.send(1, 110, 1_000_006_600, 3, true)
	p.send(1, 113, 5000+13*160, 5, false)
	w := p.take()
	assert.Equal(t, 13, w.Pairs, "the spoofed packets are neither timed nor sequenced")
	// The spoofed jump is 1e9 ticks, about 35 hours. The pair around the
	// spoofed sends spans their delivery, which on a loaded runner exceeds
	// continuousMax.
	assert.Less(t, w.Transit, time.Hour, w.Worst)
}

// rtpCapture keeps the timestamps written through it.
type rtpCapture struct{ ts []uint32 }

func (r *rtpCapture) WriteRTP(p *rtp.Packet) error { r.ts = append(r.ts, p.Timestamp); return nil }

// TestResumeClock: a send after a pause starts that much later on the RTP
// clock (RFC 3550 §5.1), plus the frame every send waits before its first
// packet; the first send has no pause to make up.
func TestResumeClock(t *testing.T) {
	t.Parallel()

	out := &rtpCapture{}
	w := media.NewRTPPacketWriter(out, media.CodecAudioUlaw)
	c := &call{}
	send := func() {
		c.resumeClock(w, 8000, time.Now())
		_, err := w.WriteSamples(make([]byte, 160), 160, false, 0)
		require.NoError(t, err)
		c.sentAt = time.Now()
	}
	send()
	send()
	c.sentAt = c.sentAt.Add(-time.Second)
	send()
	require.Len(t, out.ts, 3)
	assert.InDelta(t, 160+160, out.ts[1]-out.ts[0], 8, "no pause between the first sends, but the start frame")
	assert.InDelta(t, 160+8000+160, out.ts[2]-out.ts[1], 80, "a 1s pause advances 8000 ticks")
}
