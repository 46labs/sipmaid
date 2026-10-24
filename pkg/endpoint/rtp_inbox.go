package endpoint

import (
	"bytes"
	"errors"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
)

// inboxDepth bounds the RTP queued for an open window: five seconds at a
// 20 ms ptime. A consumer that falls behind loses the oldest packets.
const inboxDepth = 256

// inboxPoll is how long a window read waits before reporting a timeout,
// so a consumer looping on ReadRTP sees its context end.
const inboxPoll = 100 * time.Millisecond

type inboxPacket struct {
	raw []byte
	pkt *rtp.Packet
}

// rtpInbox is what the call's receive pump hands its consumers. A real
// endpoint reads its socket all the time; sipmaid's consumers (a step's
// recorder, an echo reader) come and go, and RTP arriving between them
// queued in the socket or rtpmux for the next step to read as its own. The
// pump reads every packet and queues it only while a window is open.
type rtpInbox struct {
	open atomic.Int32
	once sync.Once
	q    chan inboxPacket
}

func (b *rtpInbox) queue() chan inboxPacket {
	b.once.Do(func() { b.q = make(chan inboxPacket, inboxDepth) })
	return b.q
}

// window opens a receive window: reads see RTP that arrived after it.
// release closes it; RTP then arriving is discarded.
func (b *rtpInbox) window() (release func()) {
	if b.open.Add(1) == 1 {
		b.drain()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if b.open.Add(-1) == 0 {
				b.drain()
			}
		})
	}
}

func (b *rtpInbox) drain() {
	q := b.queue()
	for {
		select {
		case <-q:
		default:
			return
		}
	}
}

// deliver queues a packet for an open window, dropping the oldest when
// full, or discards it when none is open.
func (b *rtpInbox) deliver(p inboxPacket) {
	if b.open.Load() == 0 {
		b.drain()
		return
	}
	q := b.queue()
	for {
		select {
		case q <- p:
			return
		default:
		}
		select {
		case <-q:
		default:
		}
	}
}

// read returns the next queued packet, or os.ErrDeadlineExceeded after
// inboxPoll.
func (b *rtpInbox) read(buf []byte, pkt *rtp.Packet) (int, error) {
	t := time.NewTimer(inboxPoll)
	defer t.Stop()
	select {
	case p := <-b.queue():
		*pkt = *p.pkt
		return copy(buf, p.raw), nil
	case <-t.C:
		return 0, os.ErrDeadlineExceeded
	}
}

// pump is the call's only RTP reader. It follows the path across session
// swaps, notifies the observer as each packet arrives, and ends when the
// session's sockets close.
func (p *rtpPath) pump() {
	buf := make([]byte, media.RTPBufSize)
	var pkt rtp.Packet
	for {
		_, sess := p.current()
		// diago reuses a payload slice that is large enough without
		// re-slicing it (rtp_parse.go rtpUnmarshalPayload).
		pkt.Payload = pkt.Payload[:0]
		n, err := sess.ReadRTP(buf, &pkt)
		if err != nil {
			// A malformed or unauthenticated packet, a timeout or a swap
			// leaves the socket usable; only its close ends the pump.
			if _, now := p.current(); now == sess && errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		// diago returns 0 for a packet on a payload type the session does
		// not know (a stale codec after a switch), parsed all the same.
		if n == 0 && len(pkt.Payload) == 0 {
			continue
		}
		p.mu.RLock()
		obs := p.obs
		p.mu.RUnlock()
		if obs != nil {
			obs.OnRTPRead(pkt.Clone(), time.Now())
		}
		p.inbox.deliver(inboxPacket{raw: bytes.Clone(buf[:n]), pkt: pkt.Clone()})
	}
}
