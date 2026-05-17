package endpoint

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeRTPSession struct {
	readPkt  *rtp.Packet
	readN    int
	writeErr error
}

func (f *fakeRTPSession) ReadRTP(buf []byte, pkt *rtp.Packet) (int, error) {
	*pkt = *f.readPkt
	return f.readN, nil
}

func (f *fakeRTPSession) WriteRTP(pkt *rtp.Packet) error {
	return f.writeErr
}

type recordingObserver struct {
	reads  []*rtp.Packet
	writes []*rtp.Packet
}

func (r *recordingObserver) OnRTPRead(pkt *rtp.Packet, ts time.Time) {
	r.reads = append(r.reads, pkt)
}

func (r *recordingObserver) OnRTPWrite(pkt *rtp.Packet, ts time.Time) {
	r.writes = append(r.writes, pkt)
}

func TestObservingRTPSession_ReadRTP(t *testing.T) {
	payload := []byte{0x80, 0x81, 0x82, 0x83}
	inner := &fakeRTPSession{
		readPkt: &rtp.Packet{
			Header:  rtp.Header{SSRC: 12345, SequenceNumber: 1},
			Payload: payload,
		},
		readN: 20,
	}
	obs := &recordingObserver{}
	session := &ObservingRTPSession{inner: inner, observer: obs}

	buf := make([]byte, 1500)
	pkt := &rtp.Packet{}
	n, err := session.ReadRTP(buf, pkt)

	require.NoError(t, err)
	assert.Equal(t, 20, n)
	assert.Equal(t, uint32(12345), pkt.SSRC)

	require.Len(t, obs.reads, 1)
	assert.Equal(t, uint32(12345), obs.reads[0].SSRC)
	assert.Equal(t, payload, obs.reads[0].Payload)

	// Mutating original payload should not affect observer's copy
	payload[0] = 0xFF
	assert.NotEqual(t, payload[0], obs.reads[0].Payload[0])
}

func TestObservingRTPSession_WriteRTP(t *testing.T) {
	inner := &fakeRTPSession{}
	obs := &recordingObserver{}
	session := &ObservingRTPSession{inner: inner, observer: obs}

	pkt := &rtp.Packet{
		Header:  rtp.Header{SSRC: 99999, SequenceNumber: 42},
		Payload: []byte{0x01, 0x02},
	}
	err := session.WriteRTP(pkt)

	require.NoError(t, err)
	require.Len(t, obs.writes, 1)
	assert.Equal(t, uint32(99999), obs.writes[0].SSRC)
	assert.Equal(t, []byte{0x01, 0x02}, obs.writes[0].Payload)
}

func TestObservingRTPSession_NilObserver(t *testing.T) {
	inner := &fakeRTPSession{
		readPkt: &rtp.Packet{Header: rtp.Header{SSRC: 1}},
		readN:   10,
	}
	session := &ObservingRTPSession{inner: inner, observer: nil}

	buf := make([]byte, 1500)
	pkt := &rtp.Packet{}
	n, err := session.ReadRTP(buf, pkt)

	require.NoError(t, err)
	assert.Equal(t, 10, n)
}
