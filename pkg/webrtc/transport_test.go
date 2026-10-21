package webrtc

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTransportLoopbackPair runs ICE between two Transports on loopback
// and proves the demux delivers RTP and RTCP shaped datagrams to the right
// side of the peer, with STUN never surfacing.
func TestTransportLoopbackPair(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	lo := net.IPv4(127, 0, 0, 1)

	a, err := New(lo, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Close() })
	b, err := New(lo, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })

	for _, tr := range []*Transport{a, b} {
		l := tr.Local()
		assert.NotEmpty(t, l.Ufrag)
		assert.NotEmpty(t, l.Pwd)
		require.NotEmpty(t, l.Candidates)
		assert.Contains(t, l.Candidates[0], "127.0.0.1 "+strconv.Itoa(tr.Port())+" typ host", "candidate carries the socket port")
		assert.Equal(t, tr.Port(), tr.RTP().LocalAddr().(*net.UDPAddr).Port)
		assert.False(t, tr.Connected())
	}

	remoteOf := func(tr *Transport) Remote {
		l := tr.Local()
		return Remote{Ufrag: l.Ufrag, Pwd: l.Pwd, Candidates: l.Candidates, Fingerprint: "x", Setup: "actpass", RTCPMux: true}
	}
	require.NoError(t, b.Connect(remoteOf(a), false))
	require.NoError(t, a.Connect(remoteOf(b), true))
	require.NoError(t, a.AwaitConnect(ctx))
	require.NoError(t, b.AwaitConnect(ctx))
	assert.True(t, a.Connected())
	assert.True(t, b.Connected())
	assert.Contains(t, []string{"Connected", "Completed"}, a.State())

	rtp := []byte{0x80, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0, 0, 1, 0xff}
	rtcp := []byte{0x81, 201, 0, 1, 0, 0, 0, 2}
	_, err = a.RTP().WriteTo(rtp, nil)
	require.NoError(t, err)
	_, err = a.RTCP().WriteTo(rtcp, nil)
	require.NoError(t, err)

	buf := make([]byte, 1500)
	require.NoError(t, b.RTP().SetReadDeadline(time.Now().Add(3*time.Second)))
	n, from, err := b.RTP().ReadFrom(buf)
	require.NoError(t, err)
	assert.Equal(t, rtp, buf[:n])
	assert.Equal(t, a.Port(), from.(*net.UDPAddr).Port, "datagram arrives from the peer's socket")

	require.NoError(t, b.RTCP().SetReadDeadline(time.Now().Add(3*time.Second)))
	n, _, err = b.RTCP().ReadFrom(buf)
	require.NoError(t, err)
	assert.Equal(t, rtcp, buf[:n])

	// The reverse direction works too, and nothing else (STUN keepalives)
	// leaks into the RTP side within the window.
	_, err = b.RTP().WriteTo(rtp, nil)
	require.NoError(t, err)
	require.NoError(t, a.RTP().SetReadDeadline(time.Now().Add(3*time.Second)))
	n, _, err = a.RTP().ReadFrom(buf)
	require.NoError(t, err)
	assert.Equal(t, rtp, buf[:n])
	require.NoError(t, a.RTP().SetReadDeadline(time.Now().Add(200*time.Millisecond)))
	_, _, err = a.RTP().ReadFrom(buf)
	require.Error(t, err, "only the datagrams we sent surface")

	require.NoError(t, a.Close())
	require.NoError(t, a.Close(), "close is idempotent")
	_, _, err = a.RTP().ReadFrom(buf)
	assert.ErrorIs(t, err, net.ErrClosed)
}

func TestTransportConnectRejectsNoUDP4(t *testing.T) {
	tr, err := New(net.IPv4(127, 0, 0, 1), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	err = tr.Connect(Remote{Ufrag: "u", Pwd: "p", Candidates: []string{"1 1 tcp 1 127.0.0.1 9 typ host tcptype passive"}}, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no UDP IPv4 candidate")
	err = tr.Connect(Remote{Ufrag: "u", Pwd: "p", Candidates: []string{"garbage"}}, true)
	require.Error(t, err)
}

// TestTransportAdvertise: a rewrite rule puts the advertised address in the
// candidate while the socket stays on the bind address.
func TestTransportAdvertise(t *testing.T) {
	tr, err := New(net.IPv4(127, 0, 0, 1), net.IPv4(203, 0, 113, 7))
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	joined := strings.Join(tr.Local().Candidates, "\n")
	assert.Contains(t, joined, "203.0.113.7 "+strconv.Itoa(tr.Port())+" typ host")
	assert.NotContains(t, joined, "127.0.0.1 ")
}

// TestTransportAdvertiseWildcard: a wildcard bind enumerates every
// interface; with advertise_media every candidate collapses to the one
// external address and duplicates are dropped.
func TestTransportAdvertiseWildcard(t *testing.T) {
	tr, err := New(nil, net.IPv4(203, 0, 113, 9))
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	cands := tr.Local().Candidates
	require.NotEmpty(t, cands)
	for _, c := range cands {
		assert.Contains(t, c, "203.0.113.9 "+strconv.Itoa(tr.Port())+" typ host", c)
	}
	assert.Len(t, cands, 1, "one candidate after dedupe")
}
