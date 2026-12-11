package endpoint

import (
	"bytes"
	"errors"
	"net"
	"os"
	"slices"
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
	// pcm is the audio the call decoded for the packet (g722Streams), nil
	// for a codec a consumer decodes on its own.
	pcm []int16
}

// rtpInbox is what the call's receive pump hands its consumers. A real
// endpoint reads its socket all the time; sipmaid's consumers (a step's
// recorder, an echo reader) come and go, and RTP arriving between them
// queued in the socket or rtpmux for the next step to read as its own. The
// pump reads every packet and queues it only when it arrived inside the
// windows open now.
type rtpInbox struct {
	once sync.Once
	q    chan inboxPacket
	// mu orders window changes with enqueues, so a packet delivered under
	// a closing window never lands in the next one.
	mu   sync.Mutex
	open int
	// since is when the open windows began: a packet that arrived before
	// it belongs to no window, however late the pump reads it. A window
	// opened inside another sees what the outer one queued, so only the
	// first opening moves it.
	since time.Time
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
	if b.open == 1 {
		b.since = time.Now()
		b.drain()
	}
	b.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			b.open--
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

// deliver queues a copy of a packet that arrived at at for an open window,
// dropping the oldest when full, and discards it when no window is open or it
// arrived before the windows began. The pump reuses p's buffers.
func (b *rtpInbox) deliver(p inboxPacket, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open == 0 || at.Before(b.since) {
		return
	}
	p = inboxPacket{raw: bytes.Clone(p.raw), pkt: p.pkt.Clone(), pcm: p.pcm}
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

// read returns the next queued packet with the audio the call decoded for
// it, or os.ErrDeadlineExceeded after inboxPoll.
func (b *rtpInbox) read(buf []byte, pkt *rtp.Packet) (int, []int16, error) {
	t := time.NewTimer(inboxPoll)
	defer t.Stop()
	select {
	case p := <-b.queue():
		*pkt = *p.pkt
		return copy(buf, p.raw), p.pcm, nil
	case <-t.C:
		return 0, nil, os.ErrDeadlineExceeded
	}
}

// pump is the call's only RTP reader. It follows the path across session
// swaps, notifies the observer of each packet with its arrival time, and
// ends when the session's sockets close.
func (p *rtpPath) pump() {
	buf := make([]byte, media.RTPBufSize)
	var pkt rtp.Packet
	reported := map[uint8]bool{}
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
		if pt := pkt.PayloadType; n == 0 && !reported[pt] && !hasPT(sess.Sess.Codecs, pt) {
			reported[pt] = true
			if p.unknownPT != nil {
				p.unknownPT(pt)
			}
		}
		at := p.arrival()
		pcm := p.g722.decode(false, &pkt, sess.Sess.Codecs)
		if p.frames != nil {
			p.frames.Packet(&pkt, pcm, at)
		}
		p.mu.RLock()
		obs := p.obs
		p.mu.RUnlock()
		if obs != nil {
			notifyRead(obs, pkt.Clone(), pcm, at)
		}
		p.inbox.deliver(inboxPacket{raw: buf[:n], pkt: &pkt, pcm: pcm}, at)
	}
}

func hasPT(codecs []media.Codec, pt uint8) bool {
	return slices.ContainsFunc(codecs, func(c media.Codec) bool { return c.PayloadType == pt })
}
