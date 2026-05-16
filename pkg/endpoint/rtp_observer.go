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
func (s *ObservingRTPSession) ReadRTP(buf []byte, pkt *rtp.Packet) (int, error) {
	n, err := s.inner.ReadRTP(buf, pkt)
	if err == nil && n > 0 && s.observer != nil {
		cp := *pkt
		if pkt.Payload != nil {
			cp.Payload = append([]byte(nil), pkt.Payload...)
		}
		s.observer.OnRTPRead(&cp, time.Now())
	}
	return n, err
}

// WriteRTP writes an RTP packet and notifies the observer with a deep copy.
func (s *ObservingRTPSession) WriteRTP(pkt *rtp.Packet) error {
	err := s.inner.WriteRTP(pkt)
	if err == nil && s.observer != nil {
		cp := *pkt
		if pkt.Payload != nil {
			cp.Payload = append([]byte(nil), pkt.Payload...)
		}
		s.observer.OnRTPWrite(&cp, time.Now())
	}
	return err
}
