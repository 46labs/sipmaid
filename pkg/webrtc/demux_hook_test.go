package webrtc

import (
	"net"
	"testing"
)

// TestDemuxOnRTPWrite: each RTP datagram is shown to the hook before it is
// written, so sipmaid can stamp its own send on a WebRTC or ICE leg.
func TestDemuxOnRTPWrite(t *testing.T) {
	d := newDemux(&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, func() {})
	var seen [][]byte
	f := func(p []byte) { seen = append(seen, p) }
	d.onRTPWrite.Store(&f)
	pkt := []byte{0x80, 0, 0, 1}
	_, _ = d.WriteRTP(pkt, nil)
	_, _ = d.WriteRTCP([]byte{0x80, 200, 0, 1}, nil)
	if len(seen) != 1 || &seen[0][0] != &pkt[0] {
		t.Fatalf("hook saw %d datagrams, want the one RTP write", len(seen))
	}
}
