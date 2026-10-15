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
// Delivery semantics:
//   - OnRTPRead fires only for packets that successfully arrived AND
//     were accepted by the underlying RTP session.
//   - OnRTPWrite fires for every WriteRTP attempt, INCLUDING attempts
//     where the underlying writer returned an error (codex round 7 M3).
//     Two paths produce such errors: (a) the "unknown media codec"
//     error from diago v0.28.0 RTPSession.WriteRTP returns AFTER the
//     packet has been put on the wire — the observer fire is
//     correct; (b) a real UDP write failure from MediaSession.WriteRTP
//     returns BEFORE the wire send — the observer fire is a phantom.
//     Implementations counting "emitted" packets should treat their
//     counts as upper bounds rather than delivery proof.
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
		cp := *pkt
		if pkt.Payload != nil {
			cp.Payload = append([]byte(nil), pkt.Payload...)
		}
		s.observer.OnRTPRead(&cp, time.Now())
	}
	return n, err
}

// WriteRTP writes an RTP packet and notifies the observer with a deep
// copy.
//
// Observer fan-out fires regardless of err. diago v0.28.0's
// RTPSession.WriteRTP performs the wire send FIRST and then runs
// post-send stats bookkeeping that returns a "unknown media codec"
// error when the PT is not in the negotiated codec list (e.g.
// PT 13 Comfort Noise during cluster-5 #5). The packet IS on the
// wire by the time the error is returned; observer suppression on
// that path would lose legitimate emissions. Real send failures are
// also reported through err — observers count them as an upper bound
// on emitted packets, which matches the existing capture / Collector
// best-effort semantics.
func (s *ObservingRTPSession) WriteRTP(pkt *rtp.Packet) error {
	err := s.inner.WriteRTP(pkt)
	if s.observer != nil {
		cp := *pkt
		if pkt.Payload != nil {
			cp.Payload = append([]byte(nil), pkt.Payload...)
		}
		s.observer.OnRTPWrite(&cp, time.Now())
	}
	return err
}
