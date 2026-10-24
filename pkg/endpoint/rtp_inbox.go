package endpoint

import (
	"bytes"
	"errors"
	"net"
	"os"
	"sync"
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
	once sync.Once
	q    chan inboxPacket
	// mu orders window changes with enqueues, so a packet delivered under
	// a closing window never lands in the next one.
	mu   sync.Mutex
	open int
	// gen counts window changes; a packet read under one generation is not
	// queued under another.
	gen uint64
}

func (b *rtpInbox) queue() chan inboxPacket {
	b.once.Do(func() { b.q = make(chan inboxPacket, inboxDepth) })
	return b.q
}

// window opens a receive window: reads see RTP that arrived after it.
// release closes it; RTP then arriving is discarded.
func (b *rtpInbox) window() (release func()) {
	b.mu.Lock()
	b.open++
	b.gen++
	if b.open == 1 {
		b.drain()
	}
	b.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			b.open--
			b.gen++
			if b.open == 0 {
				b.drain()
			}
			b.mu.Unlock()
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

// generation is the window state a packet read now belongs to.
func (b *rtpInbox) generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gen
}

// deliver queues a packet read under generation gen for an open window,
// dropping the oldest when full. It discards the packet when no window is
// open or the windows changed since it was read.
func (b *rtpInbox) deliver(p inboxPacket, gen uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open == 0 || b.gen != gen {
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
		gen := p.inbox.generation()
		p.mu.RLock()
		obs := p.obs
		p.mu.RUnlock()
		if obs != nil {
			obs.OnRTPRead(pkt.Clone(), time.Now())
		}
		p.inbox.deliver(inboxPacket{raw: bytes.Clone(buf[:n]), pkt: pkt.Clone()}, gen)
	}
}
