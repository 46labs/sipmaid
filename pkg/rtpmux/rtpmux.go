// Package rtpmux gives diago the RTP and RTCP PacketConns it expects over
// transports that carry both on one flow: ICE for WebRTC, one UDP socket for
// rtcp-mux (RFC 5761). The owner feeds received datagrams in and supplies
// how each side writes.
package rtpmux

import (
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Writer sends a side's datagrams. SetWriteDeadline interrupts the writes
// of one side where that side writes on a socket of its own, and is a
// no-op where it shares one: a deadline there would stop the other side's
// writes too.
type Writer interface {
	WriteRTP(p []byte, addr net.Addr) (int, error)
	WriteRTCP(p []byte, addr net.Addr) (int, error)
	SetWriteDeadline(rtcp bool, t time.Time) error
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
	at   time.Time
}

// side is one PacketConn of the pair, with its own read and write
// deadlines: diago sets RTP and RTCP deadlines independently, and both
// sides may share one socket. WriteTo checks the write deadline, and the
// Writer interrupts a write in progress where it can.
type side struct {
	p    *Pair
	rtcp bool
	pkts chan packet

	// last is when the datagram ReadFrom last returned arrived.
	last atomic.Pointer[time.Time]

	mu       sync.Mutex
	deadline time.Time
	// writeBy is the write deadline, checked before each write.
	writeBy time.Time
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

// DeliverRTP and DeliverRTCP queue a datagram the caller no longer owns,
// which arrived at at. A full queue drops it, as a socket would.
func (p *Pair) DeliverRTP(data []byte, from net.Addr, at time.Time)  { p.rtp.deliver(data, from, at) }
func (p *Pair) DeliverRTCP(data []byte, from net.Addr, at time.Time) { p.rtcp.deliver(data, from, at) }

// LastRTPArrival is when the datagram the RTP side last returned arrived;
// zero before the first. Only the RTP side's sole reader may call it.
func (p *Pair) LastRTPArrival() time.Time {
	if t := p.rtp.last.Load(); t != nil {
		return *t
	}
	return time.Time{}
}

func (s *side) deliver(data []byte, from net.Addr, at time.Time) {
	select {
	case s.pkts <- packet{data: data, from: from, at: at}:
	default:
	}
}

// IsRTCP reports an RTP-range datagram whose unmasked second octet is an
// RTCP packet type, 192-223 (RFC 5761 §4); SRTCP leaves it clear.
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

		var expired <-chan time.Time
		if !deadline.IsZero() {
			wait := time.Until(deadline)
			if wait <= 0 {
				return 0, nil, os.ErrDeadlineExceeded
			}
			expired = time.After(wait)
		}

		select {
		case pkt := <-s.pkts:
			s.last.Store(&pkt.at)
			return copy(b, pkt.data), pkt.from, nil
		case <-s.p.closed:
			return 0, nil, net.ErrClosed
		case <-expired:
			return 0, nil, os.ErrDeadlineExceeded
		case <-changed:
		}
	}
}

func (s *side) WriteTo(b []byte, addr net.Addr) (int, error) {
	if s.p.isClosed() {
		return 0, net.ErrClosed
	}
	s.mu.Lock()
	by := s.writeBy
	s.mu.Unlock()
	if !by.IsZero() && !time.Now().Before(by) {
		return 0, os.ErrDeadlineExceeded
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

func (s *side) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	s.writeBy = t
	s.mu.Unlock()
	return s.p.w.SetWriteDeadline(s.rtcp, t)
}

var _ net.PacketConn = (*side)(nil)
