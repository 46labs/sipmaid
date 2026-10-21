package webrtc

import (
	"errors"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func pipeDemux(t *testing.T) (*demux, net.Conn, *atomic.Int32) {
	t.Helper()
	var closes atomic.Int32
	local := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40000}
	d := newDemux(local, func() { closes.Add(1) })
	ours, theirs := net.Pipe()
	d.attach(ours)
	t.Cleanup(func() { _ = theirs.Close(); _ = d.Close() })
	return d, theirs, &closes
}

func readSide(t *testing.T, s net.PacketConn) []byte {
	t.Helper()
	require.NoError(t, s.SetReadDeadline(time.Now().Add(2*time.Second)))
	buf := make([]byte, 1500)
	n, _, err := s.ReadFrom(buf)
	require.NoError(t, err)
	return buf[:n]
}

// TestDemuxRouting pins the RFC 7983 / RFC 5761 split: DTLS and RTP on the
// RTP side, RTCP payload types 64..95 on the RTCP side.
func TestDemuxRouting(t *testing.T) {
	tests := []struct {
		name string
		pkt  []byte
		rtcp bool
	}{
		{"dtls handshake", []byte{0x16, 0xfe, 0xfd, 0, 0}, false},
		{"rtp pcmu", []byte{0x80, 0x00, 0, 1, 0, 0, 0, 0, 0, 0, 0, 1}, false},
		{"rtp marker set pt 101", []byte{0x80, 0x80 | 101, 0, 1}, false},
		{"rtcp sr", []byte{0x80, 200, 0, 6}, true},
		{"rtcp rr", []byte{0x81, 201, 0, 1}, true},
		{"rtcp bye", []byte{0x81, 203, 0, 1}, true},
		{"rtp pt 96", []byte{0x80, 96, 0, 1}, false},
		{"rtp pt 63", []byte{0x80, 63, 0, 1}, false},
	}
	d, peer, _ := pipeDemux(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			go func() { _, _ = peer.Write(tt.pkt) }()
			if tt.rtcp {
				assert.Equal(t, tt.pkt, readSide(t, d.pair.RTCP()))
			} else {
				assert.Equal(t, tt.pkt, readSide(t, d.pair.RTP()))
			}
		})
	}
}

func TestDemuxWriteGoesToConn(t *testing.T) {
	d, peer, _ := pipeDemux(t)
	got := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 100)
		n, _ := peer.Read(buf)
		got <- buf[:n]
	}()
	n, err := d.pair.RTCP().WriteTo([]byte{0x80, 200, 0, 1}, &net.UDPAddr{IP: net.IPv4(9, 9, 9, 9), Port: 1})
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	select {
	case b := <-got:
		assert.Equal(t, []byte{0x80, 200, 0, 1}, b)
	case <-time.After(2 * time.Second):
		t.Fatal("write did not reach the conn")
	}
}

func TestDemuxWriteBeforeAttach(t *testing.T) {
	d := newDemux(&net.UDPAddr{}, nil)
	_, err := d.pair.RTP().WriteTo([]byte{1}, nil)
	assert.ErrorIs(t, err, errNotConnected)
}

func TestDemuxReadDeadline(t *testing.T) {
	d, _, _ := pipeDemux(t)
	require.NoError(t, d.pair.RTP().SetReadDeadline(time.Now().Add(20*time.Millisecond)))
	_, _, err := d.pair.RTP().ReadFrom(make([]byte, 10))
	assert.ErrorIs(t, err, os.ErrDeadlineExceeded)
	var ne net.Error
	require.True(t, errors.As(err, &ne))
	assert.True(t, ne.Timeout())

	// A deadline moved while blocked re-arms the wait.
	require.NoError(t, d.pair.RTP().SetReadDeadline(time.Now().Add(time.Hour)))
	done := make(chan error, 1)
	go func() {
		_, _, err := d.pair.RTP().ReadFrom(make([]byte, 10))
		done <- err
	}()
	// Nothing reports a reader blocked in ReadFrom. The outcome is the same if
	// it has not blocked yet; the pause only makes the re-arm path the likely one.
	time.Sleep(10 * time.Millisecond)
	require.NoError(t, d.pair.RTP().SetReadDeadline(time.Now().Add(10*time.Millisecond)))
	select {
	case err := <-done:
		assert.ErrorIs(t, err, os.ErrDeadlineExceeded)
	case <-time.After(2 * time.Second):
		t.Fatal("moved deadline did not wake the reader")
	}
	// The RTCP side is independent of the RTP deadline.
	require.NoError(t, d.pair.RTCP().SetReadDeadline(time.Now().Add(10*time.Millisecond)))
	_, _, err = d.pair.RTCP().ReadFrom(make([]byte, 10))
	assert.ErrorIs(t, err, os.ErrDeadlineExceeded)
}

func TestDemuxCloseOnce(t *testing.T) {
	d, _, closes := pipeDemux(t)
	blocked := make(chan error, 1)
	go func() {
		_, _, err := d.pair.RTCP().ReadFrom(make([]byte, 10))
		blocked <- err
	}()
	// As above: no signal that the reader is blocked, and Close unblocks it
	// either way.
	time.Sleep(10 * time.Millisecond)
	require.NoError(t, d.pair.RTP().Close())
	require.NoError(t, d.pair.RTCP().Close())
	require.NoError(t, d.Close())
	assert.Equal(t, int32(1), closes.Load(), "onClose runs once across both sides")
	select {
	case err := <-blocked:
		assert.ErrorIs(t, err, net.ErrClosed)
	case <-time.After(2 * time.Second):
		t.Fatal("close did not unblock the reader")
	}
	_, _, err := d.pair.RTP().ReadFrom(make([]byte, 10))
	assert.ErrorIs(t, err, net.ErrClosed)
	_, err = d.pair.RTP().WriteTo([]byte{1}, nil)
	assert.ErrorIs(t, err, net.ErrClosed)
}

func TestDemuxConnErrorCloses(t *testing.T) {
	d, peer, closes := pipeDemux(t)
	_ = peer.Close()
	_, _, err := d.pair.RTP().ReadFrom(make([]byte, 10))
	assert.ErrorIs(t, err, net.ErrClosed)
	assert.Equal(t, int32(1), closes.Load())
}
