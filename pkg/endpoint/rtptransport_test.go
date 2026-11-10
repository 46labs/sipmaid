package endpoint

import (
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/pion/rtcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	testRTP  = []byte{0x80, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 1}
	testRTCP = []byte{0x81, 201, 0, 1, 0, 0, 0, 1}
)

func readFrom(t *testing.T, c net.PacketConn) ([]byte, *net.UDPAddr) {
	t.Helper()
	require.NoError(t, c.SetReadDeadline(time.Now().Add(2*time.Second)))
	buf := make([]byte, 64)
	n, from, err := c.ReadFrom(buf)
	require.NoError(t, err)
	return buf[:n], from.(*net.UDPAddr)
}

// TestRTCPMuxTransport: RTCP is read from both ports and counted on the
// RTP port only; it goes out on P+1 until the remote description carries
// a=rtcp-mux, then on P to the peer's RTP port.
func TestRTCPMuxTransport(t *testing.T) {
	t.Parallel()

	m, err := newRTPTransport(net.IPv4(127, 0, 0, 1), transportConfig{mux: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.pair.Close() })
	p := m.rtp.LocalAddr().(*net.UDPAddr).Port
	require.Equal(t, p+1, m.rtcp.LocalAddr().(*net.UDPAddr).Port)

	peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = peer.Close() })
	send := func(b []byte, port int) {
		_, err := peer.WriteTo(b, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		require.NoError(t, err)
	}

	send(testRTP, p)
	b, _ := readFrom(t, m.pair.RTP())
	assert.Equal(t, testRTP, b)

	send(testRTCP, p+1)
	b, _ = readFrom(t, m.pair.RTCP())
	assert.Equal(t, testRTCP, b)
	assert.Zero(t, m.onRTPPort.Load(), "RTCP on P+1 is not muxed")

	send(testRTCP, p)
	b, _ = readFrom(t, m.pair.RTCP())
	assert.Equal(t, testRTCP, b)
	assert.EqualValues(t, 1, m.onRTPPort.Load())

	peerRTP := peer.LocalAddr().(*net.UDPAddr)
	diagoAddr := &net.UDPAddr{IP: peerRTP.IP, Port: peerRTP.Port + 1}

	m.follow([]byte("v=0\r\nm=audio 4000 RTP/AVP 0\r\n"))
	_, err = m.WriteRTCP(testRTCP, peerRTP)
	require.NoError(t, err)
	_, from := readFrom(t, peer)
	assert.Equal(t, p+1, from.Port, "without mux RTCP leaves the RTCP socket")

	m.follow([]byte("v=0\r\nm=audio 4000 RTP/AVP 0\r\na=rtcp-mux\r\n"))
	_, err = m.WriteRTCP(testRTCP, diagoAddr)
	require.NoError(t, err)
	b, from = readFrom(t, peer)
	assert.Equal(t, testRTCP, b)
	assert.Equal(t, p, from.Port, "muxed RTCP leaves the RTP socket for the peer's RTP port")

	var nilMux *rtpTransport
	nilMux.follow(nil)
}

// TestRTPPortWithoutMux: without rtcp-mux every datagram on the RTP port
// is RTP, even one whose marker and payload type (M=1, PT 72) read as an
// RTCP packet type (RFC 5761 §4 scopes that test to muxed sessions).
func TestRTPPortWithoutMux(t *testing.T) {
	t.Parallel()

	m, err := newRTPTransport(net.IPv4(127, 0, 0, 1), transportConfig{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.pair.Close() })
	peer, err := net.DialUDP("udp", nil, m.rtp.LocalAddr().(*net.UDPAddr))
	require.NoError(t, err)
	t.Cleanup(func() { _ = peer.Close() })

	marked := []byte{0x80, 0x80 | 72, 0, 1, 0, 0, 0, 0, 0, 0, 0, 1}
	_, err = peer.Write(marked)
	require.NoError(t, err)
	b, _ := readFrom(t, m.pair.RTP())
	assert.Equal(t, marked, b)
	assert.Zero(t, m.onRTPPort.Load())
}

// TestWithRTCPMux: an rtcp_mux participant offers a=rtcp-mux and answers
// with it only when the offer had it (RFC 5761 §5.1.1); others are untouched.
// Each side's write deadline reaches its own socket, and only its own:
// diago stops RTCP with SetDeadline(now) while RTP keeps flowing, and stops
// RTP writes with StopRTP. Muxed RTCP shares the RTP socket, so there its
// deadline is the pair's check; the RTCP socket takes it for when mux ends.
func TestWriteDeadlinePerSocket(t *testing.T) {
	t.Parallel()

	for _, mux := range []bool{false, true} {
		t.Run(fmt.Sprintf("mux=%v", mux), func(t *testing.T) {
			m, err := newRTPTransport(net.IPv4(127, 0, 0, 1), transportConfig{mux: mux})
			require.NoError(t, err)
			t.Cleanup(func() { _ = m.pair.Close() })
			m.active.Store(mux)
			peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			require.NoError(t, err)
			t.Cleanup(func() { _ = peer.Close() })
			to := peer.LocalAddr()
			past := time.Now().Add(-time.Second)

			require.NoError(t, m.pair.RTCP().SetDeadline(past))
			_, err = m.pair.RTCP().WriteTo([]byte{0x80, 200}, to)
			require.ErrorIs(t, err, os.ErrDeadlineExceeded)
			_, err = m.pair.RTP().WriteTo([]byte{0x80, 0}, to)
			require.NoError(t, err, "RTCP's deadline stopped RTP")
			_, err = m.rtcp.WriteTo([]byte{1}, to)
			require.ErrorIs(t, err, os.ErrDeadlineExceeded, "RTCP socket kept writing")

			require.NoError(t, m.pair.RTP().SetWriteDeadline(past))
			_, err = m.rtp.WriteTo([]byte{1}, to)
			require.ErrorIs(t, err, os.ErrDeadlineExceeded, "RTP socket kept writing")
		})
	}
}

func TestWithRTCPMux(t *testing.T) {
	t.Parallel()

	body := []byte("v=0\r\nm=audio 4000 RTP/AVP 0\r\na=sendrecv\r\n")
	muxed := []byte("v=0\r\nm=audio 5000 RTP/AVP 0\r\na=rtcp-mux\r\n")
	tests := []struct {
		name  string
		on    bool
		role  SDPRole
		offer []byte
		want  bool
	}{
		{"offer", true, SDPRoleOffer, nil, true},
		{"answer to a muxed offer", true, SDPRoleAnswer, muxed, true},
		{"answer to a plain offer", true, SDPRoleAnswer, body, false},
		{"answer with no offer", true, SDPRoleAnswer, nil, false},
		{"answer to mux under video only", true, SDPRoleAnswer, []byte("v=0\r\nm=audio 5000 RTP/AVP 0\r\nm=video 5002 RTP/AVP 96\r\na=rtcp-mux\r\n"), false},
		{"attribute off", false, SDPRoleOffer, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &Diago{name: "UAC"}
			d.cfg.RTCPMux = tt.on
			got := d.withRTCPMux(body, tt.role, tt.offer)
			assert.Equal(t, tt.want, strings.Contains(string(got), "a=rtcp-mux"), string(got))
			assert.Equal(t, 1, strings.Count(string(d.withRTCPMux(muxed, SDPRoleOffer, nil)), "a=rtcp-mux"), "never doubled")
		})
	}
}

// TestFailureAck: the ACK sipgo's transaction sends to a non-2xx, down to
// where it goes, so captures record the real peer.
func TestFailureAck(t *testing.T) {
	t.Parallel()

	invite := sip.NewRequest(sip.INVITE, sip.Uri{User: "bob", Host: "unresolved.example"})
	invite.AppendHeader(sip.NewHeader("Via", "SIP/2.0/UDP 127.0.0.1:5060;branch=z9hG4bK-1"))
	invite.AppendHeader(sip.NewHeader("From", "<sip:alice@a.example>;tag=f"))
	invite.AppendHeader(sip.NewHeader("To", "<sip:bob@unresolved.example>"))
	invite.AppendHeader(sip.NewHeader("Call-ID", "c1"))
	invite.AppendHeader(sip.NewHeader("CSeq", "7 INVITE"))
	invite.AppendHeader(sip.NewHeader("X-Scripted", "1"))
	invite.SetDestination("10.0.0.9:5099")
	invite.SetSource("127.0.0.1:5060")
	final := sip.NewResponseFromRequest(invite, 486, "Busy Here", nil)

	ack := failureAck(invite, final)
	assert.Equal(t, "10.0.0.9:5099", ack.Destination())
	assert.Equal(t, "127.0.0.1:5060", ack.Source())
	assert.Equal(t, "7 ACK", ack.CSeq().Value())
	assert.Equal(t, final.To().Value(), ack.To().Value(), "the final's tagged To")
	assert.Nil(t, ack.GetHeader("X-Scripted"))
}

// TestRTCPOff: an rtcp=off transport writes no RTCP, and its dispatcher
// reports none as sent.
func TestRTCPOff(t *testing.T) {
	t.Parallel()

	m, err := newRTPTransport(net.IPv4(127, 0, 0, 1), transportConfig{silent: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.pair.Close() })
	require.NoError(t, m.rtcp.Close()) // a write that reached the socket would now fail
	n, err := m.WriteRTCP(testRTCP, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9})
	require.NoError(t, err)
	assert.Equal(t, len(testRTCP), n)

	d := NewDiago("UAS")
	var sent int
	silent, sends := &call{wire: m}, &call{}
	for _, c := range []*call{silent, sends} {
		(&Session{d: d, c: c}).SetRTCPHandlers(nil, func(rtcp.Packet) { sent++ })
	}
	(&rtcpDispatcher{d: d, c: silent}).onWrite(&rtcp.ReceiverReport{})
	assert.Zero(t, sent, "silent")
	(&rtcpDispatcher{d: d, c: sends}).onWrite(&rtcp.ReceiverReport{})
	assert.Equal(t, 1, sent, "a call that sends RTCP reports it")
}
