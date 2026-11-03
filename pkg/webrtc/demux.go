// Package webrtc gives a Diago endpoint browser-style media: ICE over one UDP
// socket, DTLS-SRTP keyed by diago, RTP and RTCP multiplexed on the pair ICE
// selects. diago keeps its own RTP, SRTP and RTCP code; this package only
// supplies the two PacketConns it expects and the SDP attributes a WebRTC
// peer requires.
package webrtc

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/46labs/sipmaid/pkg/rtpmux"
)

// demux splits one connected ICE conn into the RTP and RTCP PacketConns
// diago reads and writes. Datagrams are routed by their first byte (RFC 7983
// §7): 20..63 is DTLS and goes with RTP, since diago runs the handshake on
// its RTP conn; 128..191 is RTP or RTCP, told apart by the payload type
// (RFC 5761 §4). STUN never arrives, pion/ice consumes it.
type demux struct {
	pair *rtpmux.Pair
	// rtcp counts the RTCP read: all of it shares the RTP port.
	rtcp atomic.Int64

	mu   sync.Mutex
	conn net.Conn
	// writeDeadline is the RTP side's, handed to the ICE conn once
	// attached. RTCP shares that conn, so its deadline stays in rtpmux.
	writeDeadline time.Time
	// onRTPWrite sees each RTP datagram just before it is written.
	onRTPWrite atomic.Pointer[func([]byte)]
}

func newDemux(local net.Addr, onClose func()) *demux {
	d := &demux{}
	d.pair = rtpmux.New(local, d, onClose)
	return d
}

// attach hands the demux its connected ICE conn and starts routing. It is
// called once; a second call is ignored.
func (d *demux) attach(conn net.Conn) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn != nil {
		return
	}
	d.conn = conn
	if !d.writeDeadline.IsZero() {
		_ = conn.SetWriteDeadline(d.writeDeadline)
	}
	go d.readLoop(conn)
}

func (d *demux) readLoop(conn net.Conn) {
	buf := make([]byte, 2048)
	for {
		n, err := conn.Read(buf)
		// pion queues the datagram before this read; its own arrival time
		// is not exposed.
		at := time.Now()
		if err != nil {
			_ = d.Close()
			return
		}
		if n == 0 {
			continue
		}
		data := make([]byte, n)
		copy(data, buf[:n])
		if rtpmux.IsRTCP(data) {
			d.rtcp.Add(1)
			d.pair.DeliverRTCP(data, conn.RemoteAddr(), at)
		} else {
			d.pair.DeliverRTP(data, conn.RemoteAddr(), at)
		}
	}
}

// Close stops both sides once, releasing ICE before readers see
// net.ErrClosed.
func (d *demux) Close() error { return d.pair.Close() }

// WriteRTP and WriteRTCP send on the ICE conn, ignoring diago's address
// (ICE fixed the pair; RTCP's port+1 does not exist).
func (d *demux) WriteRTP(p []byte, _ net.Addr) (int, error) {
	if f := d.onRTPWrite.Load(); f != nil {
		(*f)(p)
	}
	return d.write(p)
}
func (d *demux) WriteRTCP(p []byte, _ net.Addr) (int, error) { return d.write(p) }

func (d *demux) write(p []byte) (int, error) {
	d.mu.Lock()
	conn := d.conn
	d.mu.Unlock()
	if conn == nil {
		return 0, errNotConnected
	}
	return conn.Write(p)
}

// SetWriteDeadline applies the RTP side's deadline to the ICE conn once
// attached; until then it is kept and applied at attach.
func (d *demux) SetWriteDeadline(rtcp bool, t time.Time) error {
	if rtcp {
		return nil
	}
	d.mu.Lock()
	d.writeDeadline = t
	conn := d.conn
	d.mu.Unlock()
	if conn == nil {
		return nil
	}
	return conn.SetWriteDeadline(t)
}

var errNotConnected = errors.New("webrtc: ICE not connected")

var _ rtpmux.Writer = (*demux)(nil)
