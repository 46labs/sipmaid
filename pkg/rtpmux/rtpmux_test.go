package rtpmux

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsRTCP(t *testing.T) {
	tests := []struct {
		name string
		pkt  []byte
		want bool
	}{
		{"sr", []byte{0x80, 200}, true},
		{"rr with count", []byte{0x81, 201}, true},
		{"192 lower bound", []byte{0x80, 192}, true},
		{"223 upper bound", []byte{0x80, 223}, true},
		{"191 rtp marker pt 63", []byte{0x80, 191}, false},
		{"224 rtp marker pt 96", []byte{0x80, 224}, false},
		{"rtp pt 72 marker clear", []byte{0x80, 72}, false},
		{"rtp pt 95 marker clear", []byte{0x80, 95}, false},
		{"pcmu", []byte{0x80, 0}, false},
		{"pcmu marker", []byte{0x80, 0x80}, false},
		{"dtls", []byte{0x16, 0xfe}, false},
		{"version 3", []byte{0xc0, 200}, false},
		{"short", []byte{0x80}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, IsRTCP(tt.pkt))
		})
	}
}

type recordingWriter struct{ rtp, rtcp chan []byte }

func (w recordingWriter) WriteRTP(p []byte, _ net.Addr) (int, error) {
	w.rtp <- p
	return len(p), nil
}

func (w recordingWriter) WriteRTCP(p []byte, _ net.Addr) (int, error) {
	w.rtcp <- p
	return len(p), nil
}

func (recordingWriter) SetWriteDeadline(bool, time.Time) error { return nil }

func newTestPair(t *testing.T) (*Pair, recordingWriter, *int) {
	t.Helper()
	w := recordingWriter{rtp: make(chan []byte, 1), rtcp: make(chan []byte, 1)}
	closes := 0
	p := New(&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40000}, w, func() { closes++ })
	t.Cleanup(func() { _ = p.Close() })
	return p, w, &closes
}

func read(t *testing.T, c net.PacketConn) ([]byte, net.Addr) {
	t.Helper()
	require.NoError(t, c.SetReadDeadline(time.Now().Add(2*time.Second)))
	buf := make([]byte, 64)
	n, from, err := c.ReadFrom(buf)
	require.NoError(t, err)
	return buf[:n], from
}

func TestPairRoutesEachSide(t *testing.T) {
	p, w, _ := newTestPair(t)
	from := &net.UDPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 5000}
	at := time.Unix(100, 5)
	p.DeliverRTP([]byte{1}, from, at)
	p.DeliverRTCP([]byte{2}, from, time.Unix(200, 0))

	assert.True(t, p.LastRTPArrival().IsZero())
	b, got := read(t, p.RTCP())
	assert.Equal(t, []byte{2}, b)
	assert.Equal(t, from, got)
	assert.True(t, p.LastRTPArrival().IsZero(), "RTCP is not RTP")
	b, _ = read(t, p.RTP())
	assert.Equal(t, []byte{1}, b)
	assert.Equal(t, at, p.LastRTPArrival())

	_, err := p.RTP().WriteTo([]byte{3}, from)
	require.NoError(t, err)
	_, err = p.RTCP().WriteTo([]byte{4}, from)
	require.NoError(t, err)
	assert.Equal(t, []byte{3}, <-w.rtp)
	assert.Equal(t, []byte{4}, <-w.rtcp)
	assert.Equal(t, p.RTP().LocalAddr(), p.RTCP().LocalAddr())
}

func TestPairReadDeadline(t *testing.T) {
	p, _, _ := newTestPair(t)
	require.NoError(t, p.RTP().SetReadDeadline(time.Now().Add(20*time.Millisecond)))
	_, _, err := p.RTP().ReadFrom(make([]byte, 8))
	assert.True(t, errors.Is(err, os.ErrDeadlineExceeded), err)
}

// diago stops its RTCP monitor with SetDeadline(now) on the RTCP side
// (RTPSession.MonitorClose); RTP writes on the shared socket go on.
func TestPairWriteDeadlinePerSide(t *testing.T) {
	p, w, _ := newTestPair(t)
	to := &net.UDPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 5000}
	require.NoError(t, p.RTCP().SetDeadline(time.Now()))

	_, err := p.RTCP().WriteTo([]byte{1}, to)
	assert.True(t, errors.Is(err, os.ErrDeadlineExceeded), err)
	_, err = p.RTP().WriteTo([]byte{2}, to)
	require.NoError(t, err)
	assert.Equal(t, []byte{2}, <-w.rtp)

	require.NoError(t, p.RTCP().SetDeadline(time.Time{}))
	_, err = p.RTCP().WriteTo([]byte{3}, to)
	require.NoError(t, err)
	assert.Equal(t, []byte{3}, <-w.rtcp)
}

func TestPairFullQueueDrops(t *testing.T) {
	p, _, _ := newTestPair(t)
	for i := range sideBuffer + 1 {
		p.DeliverRTP([]byte{byte(i)}, nil, time.Time{})
	}
	for i := range sideBuffer {
		b, _ := read(t, p.RTP())
		assert.Equal(t, []byte{byte(i)}, b)
	}
	require.NoError(t, p.RTP().SetReadDeadline(time.Now()))
	_, _, err := p.RTP().ReadFrom(make([]byte, 8))
	assert.True(t, errors.Is(err, os.ErrDeadlineExceeded), err)
}

// TestPairCloseOnce: diago closes both PacketConns; onClose runs once and
// both sides stop.
func TestPairCloseOnce(t *testing.T) {
	p, _, closes := newTestPair(t)
	require.NoError(t, p.RTP().Close())
	require.NoError(t, p.RTCP().Close())
	assert.Equal(t, 1, *closes)
	_, _, err := p.RTCP().ReadFrom(make([]byte, 8))
	assert.ErrorIs(t, err, net.ErrClosed)
	_, err = p.RTP().WriteTo([]byte{1}, nil)
	assert.ErrorIs(t, err, net.ErrClosed)
}
