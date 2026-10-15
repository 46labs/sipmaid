package endpoint

import (
	"net"
	"sync/atomic"
	"time"

	"github.com/emiago/diago/media"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/rtpmux"
)

// rtcpMux is a plain RTP call's transport with rtcp-mux (RFC 5761): RTP on
// port P, RTCP on P+1 as usual, and RTCP also accepted on P. Once the
// committed remote description carries a=rtcp-mux, RTCP goes out on P too.
type rtcpMux struct {
	pair      *rtpmux.Pair
	rtp, rtcp *net.UDPConn
	active    atomic.Bool
	// onRTPPort counts RTCP that arrived on the RTP port.
	onRTPPort atomic.Int64
}

// newRTCPMux binds the RTP and RTCP sockets, P and P+1, on ip.
func newRTCPMux(ip net.IP) (*rtcpMux, error) {
	var rtp, rtcp *net.UDPConn
	var err error
	for range 16 {
		if rtp, err = net.ListenUDP("udp", &net.UDPAddr{IP: ip}); err != nil {
			return nil, err
		}
		port := rtp.LocalAddr().(*net.UDPAddr).Port
		if rtcp, err = net.ListenUDP("udp", &net.UDPAddr{IP: ip, Port: port + 1}); err == nil {
			break
		}
		_ = rtp.Close()
	}
	if err != nil {
		return nil, err
	}
	m := &rtcpMux{rtp: rtp, rtcp: rtcp}
	m.pair = rtpmux.New(rtp.LocalAddr(), m, func() {
		_ = m.rtp.Close()
		_ = m.rtcp.Close()
	})
	go m.read(rtp, true)
	go m.read(rtcp, false)
	return m, nil
}

func (m *rtcpMux) read(conn *net.UDPConn, rtpPort bool) {
	buf := make([]byte, 2048)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			_ = m.pair.Close()
			return
		}
		data := make([]byte, n)
		copy(data, buf[:n])
		switch {
		case !rtpPort:
			m.pair.DeliverRTCP(data, from)
		case rtpmux.IsRTCP(data):
			m.onRTPPort.Add(1)
			m.pair.DeliverRTCP(data, from)
		default:
			m.pair.DeliverRTP(data, from)
		}
	}
}

func (m *rtcpMux) WriteRTP(p []byte, addr net.Addr) (int, error) { return m.rtp.WriteTo(p, addr) }

// WriteRTCP sends on the RTP socket while mux is active. diago addresses
// RTCP to the peer's RTP port+1, so the muxed write goes to port-1.
func (m *rtcpMux) WriteRTCP(p []byte, addr net.Addr) (int, error) {
	if ua, ok := addr.(*net.UDPAddr); ok && m.active.Load() {
		rtpAddr := *ua
		rtpAddr.Port--
		return m.rtp.WriteTo(p, &rtpAddr)
	}
	return m.rtcp.WriteTo(p, addr)
}

func (m *rtcpMux) SetWriteDeadline(t time.Time) error {
	_ = m.rtcp.SetWriteDeadline(t)
	return m.rtp.SetWriteDeadline(t)
}

// follow sets mux from a committed remote description.
func (m *rtcpMux) follow(remote []byte) {
	if m != nil {
		m.active.Store(mediapkg.HasSDPRTCPMux(remote))
	}
}

// newMuxedSession builds a plain media session on an rtcp-mux transport.
func newMuxedSession(ip net.IP) (*media.MediaSession, *rtcpMux, error) {
	m, err := newRTCPMux(ip)
	if err != nil {
		return nil, nil, err
	}
	sess := &media.MediaSession{
		Codecs: []media.Codec{media.CodecAudioUlaw, media.CodecAudioAlaw, media.CodecTelephoneEvent8000},
		Mode:   "sendrecv",
	}
	sess.InitWithListeners(m.pair.RTP(), m.pair.RTCP(), &net.UDPAddr{})
	return sess, m, nil
}

var _ rtpmux.Writer = (*rtcpMux)(nil)
