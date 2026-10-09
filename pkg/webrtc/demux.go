// Package webrtc gives a Diago endpoint browser-style media: ICE over one UDP
// socket, DTLS-SRTP keyed by diago, RTP and RTCP multiplexed on the pair ICE
// selects. diago keeps its own RTP, SRTP and RTCP code; this package only
// supplies the two PacketConns it expects and the SDP attributes a WebRTC
// peer requires.
package webrtc

import (
	"errors"
	"net"
	"os"
	"sync"
	"time"
)

// demux splits one connected ICE conn into the RTP and RTCP PacketConns
// diago reads and writes. Datagrams are routed by their first byte (RFC 7983
// §7): 20..63 is DTLS and goes with RTP, since diago runs the handshake on
// its RTP conn; 128..191 is RTP or RTCP, told apart by the payload type
// (RFC 5761 §4: 64..95 is RTCP). STUN never arrives, pion/ice consumes it.
type demux struct {
	local net.Addr
	rtp   *side
	rtcp  *side

	mu   sync.Mutex
	conn net.Conn

	closed    chan struct{}
	closeOnce sync.Once
	onClose   func()
}

type packet struct {
	data []byte
	from net.Addr
}

// side is one PacketConn over the demux, with its own read deadline. diago
// sets RTP and RTCP deadlines independently (media_session.go StopRTP,
// rtp_session.go).
type side struct {
	d    *demux
	pkts chan packet

	mu       sync.Mutex
	deadline time.Time
	// changed is closed and replaced whenever the deadline moves, so a
	// blocked ReadFrom re-arms its timer.
	changed chan struct{}
	// writeDeadline is handed to the ICE connection once attached; both
	// sides write through that one connection, so it applies to both.
	writeDeadline time.Time
}

const sideBuffer = 256

func newDemux(local net.Addr, onClose func()) *demux {
	d := &demux{
		local:   local,
		closed:  make(chan struct{}),
		onClose: onClose,
	}
	d.rtp = &side{d: d, pkts: make(chan packet, sideBuffer), changed: make(chan struct{})}
	d.rtcp = &side{d: d, pkts: make(chan packet, sideBuffer), changed: make(chan struct{})}
	return d
}

// attach hands the demux its connected ICE conn and starts routing. It is
// called once; a second call is ignored.
func (d *demux) attach(conn net.Conn) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn != nil {
		return
	}
	d.conn = conn
	for _, s := range []*side{d.rtp, d.rtcp} {
		s.mu.Lock()
		wd := s.writeDeadline
		s.mu.Unlock()
		if !wd.IsZero() {
			_ = conn.SetWriteDeadline(wd)
		}
	}
	go d.readLoop(conn)
}

func (d *demux) readLoop(conn net.Conn) {
	buf := make([]byte, 2048)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			_ = d.Close()
			return
		}
		if n == 0 {
			continue
		}
		data := make([]byte, n)
		copy(data, buf[:n])
		pkt := packet{data: data, from: conn.RemoteAddr()}
		target := d.rtp
		if isRTCP(data) {
			target = d.rtcp
		}
		select {
		case target.pkts <- pkt:
		default:
			// A full buffer drops the datagram, as a socket would.
		}
	}
}

// isRTCP reports an RTP-range datagram whose payload type is in the RTCP
// range (RFC 5761 §4).
func isRTCP(b []byte) bool {
	if len(b) < 2 || b[0] < 128 || b[0] > 191 {
		return false
	}
	pt := b[1] & 0x7f
	return pt >= 64 && pt <= 95
}

// Close stops both sides once: readers get net.ErrClosed, and onClose
// releases the ICE conn, agent and socket. diago closes both PacketConns in
// MediaSession.Close, so the second call must be a no-op.
func (d *demux) Close() error {
	d.closeOnce.Do(func() {
		close(d.closed)
		if d.onClose != nil {
			d.onClose()
		}
	})
	return nil
}

func (d *demux) isClosed() bool {
	select {
	case <-d.closed:
		return true
	default:
		return false
	}
}

// ReadFrom blocks for the next datagram routed to this side, honouring the
// side's read deadline. Before the ICE conn is attached it simply waits.
func (s *side) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		if s.d.isClosed() {
			return 0, nil, net.ErrClosed
		}
		s.mu.Lock()
		deadline, changed := s.deadline, s.changed
		s.mu.Unlock()

		var timer *time.Timer
		var expired <-chan time.Time
		if !deadline.IsZero() {
			wait := time.Until(deadline)
			if wait <= 0 {
				return 0, nil, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(wait)
			expired = timer.C
		}

		select {
		case pkt := <-s.pkts:
			stopTimer(timer)
			n := copy(p, pkt.data)
			return n, pkt.from, nil
		case <-s.d.closed:
			stopTimer(timer)
			return 0, nil, net.ErrClosed
		case <-expired:
			return 0, nil, os.ErrDeadlineExceeded
		case <-changed:
			// Deadline moved: loop and re-arm.
			stopTimer(timer)
		}
	}
}

func stopTimer(t *time.Timer) {
	if t != nil {
		t.Stop()
	}
}

// WriteTo sends on the ICE conn. The address is ignored: ICE fixed the
// pair, and diago addresses RTCP to port+1, which does not exist here.
func (s *side) WriteTo(p []byte, _ net.Addr) (int, error) {
	if s.d.isClosed() {
		return 0, net.ErrClosed
	}
	s.d.mu.Lock()
	conn := s.d.conn
	s.d.mu.Unlock()
	if conn == nil {
		return 0, errNotConnected
	}
	return conn.Write(p)
}

var errNotConnected = errors.New("webrtc: ICE not connected")

func (s *side) Close() error { return s.d.Close() }

func (s *side) LocalAddr() net.Addr { return s.d.local }

func (s *side) SetDeadline(t time.Time) error {
	_ = s.SetWriteDeadline(t)
	return s.SetReadDeadline(t)
}

func (s *side) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	s.deadline = t
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
	return nil
}

// SetWriteDeadline applies to the ICE connection once one is attached;
// until then it is kept and applied at attach.
func (s *side) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	s.writeDeadline = t
	s.mu.Unlock()
	s.d.mu.Lock()
	conn := s.d.conn
	s.d.mu.Unlock()
	if conn == nil {
		return nil
	}
	return conn.SetWriteDeadline(t)
}

var _ net.PacketConn = (*side)(nil)
