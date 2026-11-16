package endpoint

import (
	"time"

	"github.com/pion/rtp"
)

// RTPReaderWriter abstracts the RTP session's packet-level read/write.
// Satisfied by *media.RTPSession and by ObservingRTPSession.
type RTPReaderWriter interface {
	ReadRTP(buf []byte, pkt *rtp.Packet) (int, error)
	WriteRTP(pkt *rtp.Packet) error
}

// RTPObserver receives notifications for every RTP packet read/written.
// Implementations must be non-blocking and thread-safe.
//
// OnRTPRead fires for packets the RTP session accepted. OnRTPWrite fires
// for every write, failed ones included: diago's "unknown media codec"
// error comes after the packet is on the wire, a UDP write failure before
// it. Counts of written packets are upper bounds.
type RTPObserver interface {
	OnRTPRead(pkt *rtp.Packet, ts time.Time)
	OnRTPWrite(pkt *rtp.Packet, ts time.Time)
}

// ObservingRTPSession wraps an RTPReaderWriter and fires observer callbacks
// after each successful read/write. When observer is nil, it delegates directly.
type ObservingRTPSession struct {
	inner    RTPReaderWriter
	observer RTPObserver
}

// ReadRTP reads an RTP packet and notifies the observer with a deep copy.
// The payload slice is emptied first: diago reuses a payload buffer that
// is large enough without re-slicing it (rtp_parse.go
// rtpUnmarshalPayload), which would give a short packet the length of
// the long one before it.
func (s *ObservingRTPSession) ReadRTP(buf []byte, pkt *rtp.Packet) (int, error) {
	pkt.Payload = pkt.Payload[:0]
	n, err := s.inner.ReadRTP(buf, pkt)
	// diago returns 0 for a packet on a payload type the session does not
	// know (a stale codec after a switch), parsed all the same: observe it.
	if err == nil && (n > 0 || len(pkt.Payload) > 0) && s.observer != nil {
		s.observer.OnRTPRead(pkt.Clone(), time.Now())
	}
	return n, err
}

// WriteRTP writes an RTP packet and notifies the observer with a deep
// copy.
//
// The observer fires whatever the error: diago's RTPSession.WriteRTP sends
// before its "unknown media codec" error (a payload type outside the
// negotiated codecs, such as comfort noise), so suppressing it would lose
// a real emission. The stamp precedes the write: a stall after it would
// put the send after the peer's kernel stamped its arrival (onset).
func (s *ObservingRTPSession) WriteRTP(pkt *rtp.Packet) error {
	return s.writeRTP(pkt, nil)
}

// writeRTP is WriteRTP with the packet's audio, decoded by the call
// (g722Streams), for an AudioRTPObserver.
func (s *ObservingRTPSession) writeRTP(pkt *rtp.Packet, pcm []int16) error {
	at := time.Now()
	err := s.inner.WriteRTP(pkt)
	if s.observer != nil {
		notifyWrite(s.observer, pkt.Clone(), pcm, at)
	}
	return err
}
