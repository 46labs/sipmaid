// Package rtpmux gives diago the RTP and RTCP PacketConns it expects over
// transports that carry both on one flow: ICE for WebRTC, one UDP socket for
// rtcp-mux (RFC 5761). The owner feeds received datagrams in and supplies
// how each side writes.
package rtpmux

import (
	"net"
	"os"
	"sync"
	"time"
)

// Writer sends a side's datagrams and sets their write deadline.
type Writer interface {
	WriteRTP(p []byte, addr net.Addr) (int, error)
	WriteRTCP(p []byte, addr net.Addr) (int, error)
	SetWriteDeadline(t time.Time) error
}

// Pair is the RTP and RTCP PacketConns over one transport.
type Pair struct {
	local     net.Addr
	w         Writer
	rtp, rtcp *side

	closed    chan struct{}
	closeOnce sync.Once
	onClose   func()
}

type packet struct {
	data []byte
	from net.Addr
}

// side is one PacketConn of the pair, with its own read deadline: diago
// sets RTP and RTCP deadlines independently.
type side struct {
	p    *Pair
	rtcp bool
	pkts chan packet

	mu       sync.Mutex
	deadline time.Time
	// changed is closed and replaced whenever the deadline moves, so a
	// blocked ReadFrom re-arms its timer.
	changed chan struct{}
}

const sideBuffer = 256

// New returns a pair writing through w; onClose runs once on Close.
func New(local net.Addr, w Writer, onClose func()) *Pair {
	p := &Pair{local: local, w: w, closed: make(chan struct{}), onClose: onClose}
	p.rtp = &side{p: p, pkts: make(chan packet, sideBuffer), changed: make(chan struct{})}
	p.rtcp = &side{p: p, rtcp: true, pkts: make(chan packet, sideBuffer), changed: make(chan struct{})}
	return p
}

// RTP is the RTP PacketConn.
func (p *Pair) RTP() net.PacketConn { return p.rtp }

// RTCP is the RTCP PacketConn.
func (p *Pair) RTCP() net.PacketConn { return p.rtcp }

// DeliverRTP queues a received datagram for the RTP side; DeliverRTCP for
// the RTCP side. data is kept, so the caller hands over a copy. A full
// queue drops it, as a socket would.
func (p *Pair) DeliverRTP(data []byte, from net.Addr)  { p.rtp.deliver(data, from) }
func (p *Pair) DeliverRTCP(data []byte, from net.Addr) { p.rtcp.deliver(data, from) }

func (s *side) deliver(data []byte, from net.Addr) {
	select {
	case s.pkts <- packet{data: data, from: from}:
	default:
	}
}

// IsRTCP reports an RTP-range datagram whose second octet, unmasked, is
// 192-223 (RFC 5761 §4): RTCP packet types, never RTP once muxed. The octet
// is clear under SRTCP too.
func IsRTCP(b []byte) bool {
	return len(b) >= 2 && b[0] >= 128 && b[0] <= 191 && b[1] >= 192 && b[1] <= 223
}

// Close stops both sides once, running onClose before readers see
// net.ErrClosed. diago closes both PacketConns, so a second call is a no-op.
func (p *Pair) Close() error {
	p.closeOnce.Do(func() {
		if p.onClose != nil {
			p.onClose()
		}
		close(p.closed)
	})
	return nil
}

// Closed is closed once the pair is.
func (p *Pair) Closed() <-chan struct{} { return p.closed }

func (p *Pair) isClosed() bool {
	select {
	case <-p.closed:
		return true
	default:
		return false
	}
}

// ReadFrom blocks for the next datagram routed to this side, honouring the
// side's read deadline.
func (s *side) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		if s.p.isClosed() {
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
			return copy(b, pkt.data), pkt.from, nil
		case <-s.p.closed:
			stopTimer(timer)
			return 0, nil, net.ErrClosed
		case <-expired:
			return 0, nil, os.ErrDeadlineExceeded
		case <-changed:
			stopTimer(timer)
		}
	}
}

func stopTimer(t *time.Timer) {
	if t != nil {
		t.Stop()
	}
}

func (s *side) WriteTo(b []byte, addr net.Addr) (int, error) {
	if s.p.isClosed() {
		return 0, net.ErrClosed
	}
	if s.rtcp {
		return s.p.w.WriteRTCP(b, addr)
	}
	return s.p.w.WriteRTP(b, addr)
}

func (s *side) Close() error { return s.p.Close() }

func (s *side) LocalAddr() net.Addr { return s.p.local }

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

func (s *side) SetWriteDeadline(t time.Time) error { return s.p.w.SetWriteDeadline(t) }

var _ net.PacketConn = (*side)(nil)
