package endpoint

import (
	"slices"
	"testing"
	"time"

	"github.com/pion/rtp"
)

// arrivedSince drops RTP that arrived before its observer was installed and
// passes writes through.
func TestArrivedSince(t *testing.T) {
	t.Parallel()

	since := time.Unix(100, 0)
	var got []uint16
	rec := recordingObserver(func(p *rtp.Packet) { got = append(got, p.SequenceNumber) })
	a := arrivedSince{RTPObserver: rec, since: since}
	a.OnRTPRead(&rtp.Packet{Header: rtp.Header{SequenceNumber: 1}}, since.Add(-time.Nanosecond))
	a.OnRTPRead(&rtp.Packet{Header: rtp.Header{SequenceNumber: 2}}, since)
	a.OnRTPRead(&rtp.Packet{Header: rtp.Header{SequenceNumber: 3}}, since.Add(time.Second))
	a.OnRTPWrite(&rtp.Packet{Header: rtp.Header{SequenceNumber: 4}}, since.Add(-time.Second))
	if !slices.Equal(got, []uint16{2, 3, 4}) {
		t.Fatalf("got %v, want [2 3 4]", got)
	}
}

type recordingObserver func(*rtp.Packet)

func (f recordingObserver) OnRTPRead(p *rtp.Packet, _ time.Time)  { f(p) }
func (f recordingObserver) OnRTPWrite(p *rtp.Packet, _ time.Time) { f(p) }
