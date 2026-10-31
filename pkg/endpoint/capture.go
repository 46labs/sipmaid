// Capture wiring: SIP messages (captureSIPMessage, at each message-log
// append) and RTP/RTCP (captureRTPObserver, rtcpDispatcher) feed one
// per-endpoint capture.Writer as synthesized IPv4+UDP frames.
//
// Not captured: SIP over TCP or TLS, which fake-UDP frames would
// misrepresent; the media of an SDES-SRTP call (`srtp=`), which the
// observers see decrypted (DTLS-SRTP media is recorded as they see it); the
// 200 sipgo sends on its own to a matched CANCEL (the
// message log gets a stand-in entry). A wildcard bind records source
// 0.0.0.0, RTCP is recorded one port above RTP even with rtcp-mux, and a
// send that fails still leaves its frame, as in the message log.
package endpoint

import (
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"

	"github.com/46labs/sipmaid/pkg/capture"
	"github.com/46labs/sipmaid/pkg/types"
)

// Capture direction labels — kept independent of any external SIP
// direction enum so capture wiring stays decoupled from the SDP / FSM
// direction types used elsewhere in the package.
const (
	captureDirectionInbound  = "inbound"
	captureDirectionOutbound = "outbound"
)

// SetCapture installs a pcap writer that records SIP, RTP, and RTCP
// packets observed by this endpoint. Pass nil to disable capture.
//
// Safe to call at any time. When called BEFORE Start, capture is wired
// into the initial RTP reader/writer pair built in initRTP. When called
// AFTER initRTP, the observer chain is rebuilt so capture takes effect
// from the call point forward (matching SetRTPObserver's semantics).
//
// captureWriter access on the hot path (per-packet) is via
// atomic.Pointer — no lock contention, no race even on late-stage
// SetCapture calls.
//
// The Writer is NOT closed by Stop — the caller (runner) owns the
// lifecycle. This keeps capture scope at the test boundary, not the
// endpoint boundary, and lets a single capture file span multiple
// Start/Stop cycles when a test re-uses an endpoint.
func (d *Diago) SetCapture(w *capture.Writer) {
	d.captureWriter.Store(w)

	// Late SetCapture after RTP init: the captureRTPObserver joins the
	// packet path. Mirrors SetRTPObserver.
	d.refreshObserver(d.currentCall)
}

// captureSIPMessage writes a SIP request or response as an IPv4+UDP
// frame to the pcap file. No-op when capture is disabled, the message
// is nil, the endpoint transport is not UDP, or addresses can't be
// resolved.
//
// SIP over TCP or TLS is not captured: a fake-UDP frame would
// misrepresent the wire transport in Wireshark.
//
// Address resolution: sipgo populates msg.Source / msg.Destination on
// inbound paths and on outbound requests built via the client
// transaction layer, but NewResponseFromRequest sets only Destination.
// To keep both directions working, we fall back to d.cfg.Bind for
// whichever side this endpoint owns according to direction:
//
//   - outbound: source = msg.Source() OR d.cfg.Bind ; dest = msg.Destination()
//   - inbound:  source = msg.Source() ; dest = msg.Destination() OR d.cfg.Bind
//
// When d.cfg.Bind is a wildcard ("0.0.0.0:NNNN"), the recorded source
// is 0.0.0.0 — see package doc.
func (d *Diago) captureSIPMessage(direction string, msg sip.Message) {
	if d == nil || msg == nil {
		return
	}
	w := d.captureWriter.Load()
	if w == nil {
		return
	}
	if d.transport() != types.TransportUDP {
		return
	}
	srcStr := msg.Source()
	dstStr := msg.Destination()
	switch direction {
	case captureDirectionOutbound:
		if srcStr == "" {
			srcStr = d.cfg.Bind
		}
	case captureDirectionInbound:
		if dstStr == "" {
			dstStr = d.cfg.Bind
		}
	}
	srcIP, srcPort, err := capture.ParseHostPort(srcStr)
	if err != nil {
		return
	}
	dstIP, dstPort, err := capture.ParseHostPort(dstStr)
	if err != nil {
		return
	}
	_ = w.WriteUDP(srcIP, dstIP, srcPort, dstPort, []byte(msg.String()), time.Now())
}

// captureRTP serializes pkt and writes it as an IPv4+UDP frame on the
// media session's ports.
func (d *Diago) captureRTP(direction string, pkt *rtp.Packet, ts time.Time) {
	if pkt != nil {
		d.captureMedia(direction, pkt, 0, ts)
	}
}

// captureRTCP serializes pkt and writes it as an IPv4+UDP frame on the
// RTCP ports, RTP port + 1 (diago's layout; for rtcp-mux this is off by
// one, and Wireshark dissects RTCP from the payload regardless).
func (d *Diago) captureRTCP(direction string, pkt rtcp.Packet, ts time.Time) {
	if pkt != nil {
		d.captureMedia(direction, pkt, 1, ts)
	}
}

// captureMedia writes one media datagram between the live media session's
// addresses, portOffset above the RTP ports. Nothing is written for an SRTP
// session: the packet handed to the observers is the decrypted one, and a
// pcap of it would suggest plaintext on the wire. Before an SDP exchange
// there is no address pair to record.
func (d *Diago) captureMedia(direction string, pkt interface{ Marshal() ([]byte, error) }, portOffset uint16, ts time.Time) {
	if d == nil {
		return
	}
	w := d.captureWriter.Load()
	if w == nil || d.cfg.SRTP != "" {
		return
	}
	mSess := d.currentCall.mediaSession()
	if mSess == nil || mSess.Laddr.IP == nil || mSess.Raddr.IP == nil {
		return
	}
	data, err := pkt.Marshal()
	if err != nil {
		return
	}
	srcIP, dstIP, srcPort, dstPort := orientUDP(direction, mSess.Laddr.IP, mSess.Raddr.IP, uint16(mSess.Laddr.Port)+portOffset, uint16(mSess.Raddr.Port)+portOffset)
	_ = w.WriteUDP(srcIP, dstIP, srcPort, dstPort, data, ts)
}

// orientUDP returns (src, dst) IPs and ports for direction. For
// "outbound" the local side is the source; for "inbound" it is the
// destination. Used by captureRTP / captureRTCP to label the frame
// from this endpoint's point of view.
func orientUDP(direction string, localIP, remoteIP []byte, localPort, remotePort uint16) (srcIP, dstIP []byte, srcPort, dstPort uint16) {
	if direction == captureDirectionInbound {
		return remoteIP, localIP, remotePort, localPort
	}
	return localIP, remoteIP, localPort, remotePort
}

// captureRTPObserver is the bridge between the RTPObserver interface
// and Diago.captureRTP. It is wired into Diago.initRTP whenever a
// capture writer is set, in parallel with any user-supplied observer
// installed via SetRTPObserver.
type captureRTPObserver struct {
	d *Diago
}

func (c *captureRTPObserver) OnRTPRead(pkt *rtp.Packet, ts time.Time) {
	c.d.captureRTP(captureDirectionInbound, pkt, ts)
}

func (c *captureRTPObserver) OnRTPWrite(pkt *rtp.Packet, ts time.Time) {
	c.d.captureRTP(captureDirectionOutbound, pkt, ts)
}

// arrivedSince passes on only the RTP that arrived at or after since: a
// step's collector installed while the pump still holds earlier packets
// does not count them. Writes pass through.
type arrivedSince struct {
	RTPObserver
	since time.Time
}

func (a arrivedSince) OnRTPRead(pkt *rtp.Packet, ts time.Time) {
	if !ts.Before(a.since) {
		a.RTPObserver.OnRTPRead(pkt, ts)
	}
}

// fanoutRTPObserver dispatches OnRTPRead / OnRTPWrite to every
// observer in the slice. Used by Diago.initRTP to feed both the
// user-supplied observer (today: the runner-managed media.Collector)
// and the internal capture observer from a single ObservingRTPSession
// wrapper. Nil entries are tolerated and skipped.
type fanoutRTPObserver []RTPObserver

func (f fanoutRTPObserver) OnRTPRead(pkt *rtp.Packet, ts time.Time) {
	for _, o := range f {
		if o != nil {
			o.OnRTPRead(pkt, ts)
		}
	}
}

func (f fanoutRTPObserver) OnRTPWrite(pkt *rtp.Packet, ts time.Time) {
	for _, o := range f {
		if o != nil {
			o.OnRTPWrite(pkt, ts)
		}
	}
}

// rtcpDispatcher is the single rtpSess.OnReadRTCP / OnWriteRTCP
// callback set by Diago.initRTP. It calls the capture hook (if a
// writer is set) and then any external hook installed via
// SetRTCPHandlers.
type rtcpDispatcher struct {
	d *Diago
	c *call // the call the RTP session belongs to
}

func (r *rtcpDispatcher) onRead(pkt rtcp.Packet) {
	r.dispatch(captureDirectionInbound, pkt)
}

// onWrite reports a sent RTCP packet; one rtcp=off drops never reaches the
// wire, so it is not reported.
func (r *rtcpDispatcher) onWrite(pkt rtcp.Packet) {
	if r.c.wire.sendsRTCP() {
		r.dispatch(captureDirectionOutbound, pkt)
	}
}

// dispatch captures pkt and hands it to the external hook for direction.
func (r *rtcpDispatcher) dispatch(direction string, pkt rtcp.Packet) {
	r.d.captureRTCP(direction, pkt, time.Now())
	r.d.mu.Lock()
	fn := r.c.externalRTCPRead
	if direction == captureDirectionOutbound {
		fn = r.c.externalRTCPWrite
	}
	r.d.mu.Unlock()
	if fn != nil {
		fn(pkt)
	}
}

// SetRTCPHandlers installs callbacks called for every inbound/outbound
// RTCP packet on this endpoint. Either argument may be nil to clear a
// slot. Replaces the previous handlers — runners that need fan-out
// must compose their callbacks themselves.
//
// Internally, Diago always owns the rtpSess.OnReadRTCP / OnWriteRTCP
// registration so the capture hook fires alongside any handler the
// runner sets.
func (d *Diago) SetRTCPHandlers(onRead, onWrite func(rtcp.Packet)) {
	d.setRTCPHandlers(d.currentCall, onRead, onWrite)
}

// setRTCPHandlers installs c's RTCP handlers, which its dispatcher reads.
func (d *Diago) setRTCPHandlers(c *call, onRead, onWrite func(rtcp.Packet)) {
	d.mu.Lock()
	c.externalRTCPRead = onRead
	c.externalRTCPWrite = onWrite
	d.mu.Unlock()
}
