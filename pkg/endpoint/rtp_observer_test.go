package endpoint

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
)

// unknownPTReader parses a packet and returns 0, as diago's RTPSession does
// for a payload type the session does not know.
type unknownPTReader struct{}

func (unknownPTReader) ReadRTP(_ []byte, pkt *rtp.Packet) (int, error) {
	pkt.Version, pkt.PayloadType, pkt.Payload = 2, 0, []byte{1, 2, 3}
	return 0, nil
}

func (unknownPTReader) WriteRTP(*rtp.Packet) error { return nil }

type ptLog struct {
	read    []uint8
	written time.Time
}

func (l *ptLog) OnRTPRead(p *rtp.Packet, _ time.Time)   { l.read = append(l.read, p.PayloadType) }
func (l *ptLog) OnRTPWrite(_ *rtp.Packet, at time.Time) { l.written = at }

// stalledWriter puts the packet on the wire, then is held past that
// instant before returning, as a descheduled sender is.
type stalledWriter struct{ wire time.Time }

func (*stalledWriter) ReadRTP([]byte, *rtp.Packet) (int, error) { return 0, nil }
func (w *stalledWriter) WriteRTP(*rtp.Packet) error {
	w.wire = time.Now()
	for !time.Now().After(w.wire) {
	}
	return nil
}

// TestObserverStampsBeforeTheWrite: the send stamp is no later than the
// packet reached the wire, however late the write returns, so a peer's
// arrival never precedes it (onset).
func TestObserverStampsBeforeTheWrite(t *testing.T) {
	t.Parallel()

	log, w := &ptLog{}, &stalledWriter{}
	s := ObservingRTPSession{inner: w, observer: log}
	_ = s.WriteRTP(&rtp.Packet{})
	assert.False(t, log.written.After(w.wire), "stamped %s, on the wire at %s", log.written, w.wire)
}

// TestObserverSeesUnknownPayloadType: a packet diago parses but drops for an
// unknown payload type still reaches the observer.
func TestObserverSeesUnknownPayloadType(t *testing.T) {
	t.Parallel()

	log := &ptLog{}
	s := ObservingRTPSession{inner: unknownPTReader{}, observer: log}
	var pkt rtp.Packet
	_, _ = s.ReadRTP(make([]byte, 1500), &pkt)
	assert.Equal(t, []uint8{0}, log.read)
}
