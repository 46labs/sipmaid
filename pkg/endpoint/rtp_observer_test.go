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

type ptLog struct{ read []uint8 }

func (l *ptLog) OnRTPRead(p *rtp.Packet, _ time.Time) { l.read = append(l.read, p.PayloadType) }
func (l *ptLog) OnRTPWrite(*rtp.Packet, time.Time)    {}

// TestObserverSeesUnknownPayloadType: a packet diago parses but drops for an
// unknown payload type still reaches the observer.
func TestObserverSeesUnknownPayloadType(t *testing.T) {
	log := &ptLog{}
	s := ObservingRTPSession{inner: unknownPTReader{}, observer: log}
	var pkt rtp.Packet
	_, _ = s.ReadRTP(make([]byte, 1500), &pkt)
	assert.Equal(t, []uint8{0}, log.read)
}
