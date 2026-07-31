// Capture wiring for the Diago endpoint. Three observation surfaces are
// taps that feed a single per-endpoint capture.Writer:
//
//   - SIP: captureSIPMessage is invoked at every msgLog append site
//     (10 in diago.go) immediately after the message is logged. Each
//     captured frame is synthesized IPv4+UDP. SIP-over-TCP/TLS is NOT
//     captured — when d.cfg.Transport is not udp/empty, the SIP tap
//     short-circuits to avoid writing fake-UDP frames that misrepresent
//     the actual wire transport. (Codex round 4, BLOCKER 1.)
//
//   - RTP/RTCP: a captureRTPObserver is composed into the diago RTP
//     reader/writer chain via buildRTPObserverLocked, and a single
//     rtcpDispatcher owns the rtpSess.OnReadRTCP / OnWriteRTCP slot.
//     When d.cfg.SRTP != "" the RTP/RTCP taps short-circuit: the
//     packets handed to the observer are already DECRYPTED by the
//     SRTP context, so recording them as plaintext would make the
//     pcap misrepresent an encrypted session. (Codex round 4,
//     BLOCKER 2.) cluster-5 #8 (SRTP-encryption verification) is the
//     gate at which encrypted-on-wire capture will be revisited via a
//     hook beneath the SRTP decrypt layer.
//
// Known limitations (documented for cluster-5 codex round 4):
//
//   - When d.cfg.Bind is a wildcard (e.g. "0.0.0.0:5060"), the
//     synthesized SIP frame records source IP as 0.0.0.0 — consistent
//     with the Via stamped on the wire, but not useful for source-side
//     filtering in Wireshark. A real fix needs the actual bound socket
//     addr from sipgo's transport pool; deferred. (Codex round 4, HIGH 1.)
//
//   - RTCP port is recorded as RTP+1, matching diago v0.28.0's default
//     non-mux layout. For rtcp-mux scenarios this is off-by-one;
//     Wireshark still dissects via payload heuristics. Revisited by
//     cluster-5 sub-cycle #7 (rtcp-mux validation), which will plumb
//     the real RTCP port through the collector. (Codex round 4, MEDIUM 1.)
//
//   - SIP capture happens BEFORE transport send, matching the
//     msgLog pattern. Failed sends leave ghost packets in both the
//     log and the pcap. Symmetry with msgLog is the intentional choice
//     — asymmetric audit semantics between log and pcap would be more
//     confusing than the documented optimism. (Codex round 4, LOW 2/3.)
//
//   - sipgo's transaction layer auto-200s matched-INVITE CANCEL
//     without calling a sipmaid handler; the outbound 200 OK to such
//     CANCELs is therefore missing from both msgLog and the pcap.
//     Same gap on both surfaces; not fixable from sipmaid. (Codex
//     round 4, MEDIUM 4.)
package endpoint

import (
	"strings"
	"time"

	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo/sip"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"

	"github.com/46labs/sipmaid/pkg/capture"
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
// SetCapture calls. (Codex round 4, MEDIUM 2.)
//
// The Writer is NOT closed by Stop — the caller (runner) owns the
// lifecycle. This keeps capture scope at the test boundary, not the
// endpoint boundary, and lets a single capture file span multiple
// Start/Stop cycles when a test re-uses an endpoint.
func (d *Diago) SetCapture(w *capture.Writer) {
	d.captureWriter.Store(w)

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.currentCall.rtpSess == nil {
		return
	}
	// Late SetCapture after RTP init — rebuild the reader/writer pair
	// so the captureRTPObserver enters the chain. Mirrors
	// SetRTPObserver's pattern.
	codec := media.CodecAudioFromSession(d.currentCall.mediaSess)
	combined := d.buildRTPObserverLocked()
	if combined != nil {
		wrapper := &ObservingRTPSession{inner: d.currentCall.rtpSess, observer: combined}
		d.currentCall.rtpRW = wrapper
		d.currentCall.rtpReader = media.NewRTPPacketReader(wrapper, codec)
		d.currentCall.rtpWriter = media.NewRTPPacketWriter(wrapper, codec)
	} else {
		d.currentCall.rtpRW = d.currentCall.rtpSess
		d.currentCall.rtpReader = media.NewRTPPacketReaderSession(d.currentCall.rtpSess)
		d.currentCall.rtpWriter = media.NewRTPPacketWriterSession(d.currentCall.rtpSess)
	}
}

// captureSIPMessage writes a SIP request or response as an IPv4+UDP
// frame to the pcap file. No-op when capture is disabled, the message
// is nil, the endpoint transport is not UDP, or addresses can't be
// resolved.
//
// Transport gate (codex round 4 BLOCKER 1): SIP-over-TCP/TLS is NOT
// captured. Recording TLS-wrapped SIP as fake-UDP would misrepresent
// the wire transport in Wireshark.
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
	if !isUDPTransport(d.cfg.Transport) {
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

// isUDPTransport returns true when the transport is empty (default UDP)
// or explicitly "udp" (case-insensitive). Anything else — "tcp", "tls",
// "ws", "wss" — is rejected for SIP capture.
func isUDPTransport(transport string) bool {
	return transport == "" || strings.EqualFold(transport, "udp")
}

// captureRTP serializes pkt and writes it as an IPv4+UDP frame.
//
// SRTP gate (codex round 4 BLOCKER 2): when d.cfg.SRTP is set, the
// packet handed to the observer is already DECRYPTED by the SRTP
// context. Recording it would falsely suggest plaintext on the wire.
// Capture is skipped entirely for SRTP sessions; cluster-5 sub-cycle
// #8 will revisit this with a hook beneath the SRTP decrypt layer.
//
// The IP/port tuple is read from the live media session — when no
// media session is yet established (pre-SDP-exchange), the call is
// dropped since there is no meaningful src/dst to record.
func (d *Diago) captureRTP(direction string, pkt *rtp.Packet, ts time.Time) {
	if d == nil || pkt == nil {
		return
	}
	w := d.captureWriter.Load()
	if w == nil {
		return
	}
	if d.cfg.SRTP != "" {
		return
	}
	d.mu.Lock()
	mSess := d.currentCall.mediaSess
	d.mu.Unlock()
	if mSess == nil || mSess.Laddr.IP == nil || mSess.Raddr.IP == nil {
		return
	}
	data, err := pkt.Marshal()
	if err != nil {
		return
	}
	srcIP, dstIP, srcPort, dstPort := orientUDP(direction, mSess.Laddr.IP, mSess.Raddr.IP, uint16(mSess.Laddr.Port), uint16(mSess.Raddr.Port))
	_ = w.WriteUDP(srcIP, dstIP, srcPort, dstPort, data, ts)
}

// captureRTCP serializes pkt and writes it as an IPv4+UDP frame.
//
// SRTP gate (codex round 4 BLOCKER 2): symmetric with captureRTP —
// skip recording when SRTP is active so the pcap does not show
// plaintext RTCP for an encrypted session.
//
// The RTCP port is derived as RTP port + 1 (matching diago's default
// non-rtcp-mux layout in v0.28.0). For rtcp-mux scenarios this is
// off-by-one; Wireshark dissects RTCP from the payload regardless of
// port. See package doc for the cluster-5 sub-cycle #7 follow-up.
func (d *Diago) captureRTCP(direction string, pkt rtcp.Packet, ts time.Time) {
	if d == nil || pkt == nil {
		return
	}
	w := d.captureWriter.Load()
	if w == nil {
		return
	}
	if d.cfg.SRTP != "" {
		return
	}
	d.mu.Lock()
	mSess := d.currentCall.mediaSess
	d.mu.Unlock()
	if mSess == nil || mSess.Laddr.IP == nil || mSess.Raddr.IP == nil {
		return
	}
	data, err := pkt.Marshal()
	if err != nil {
		return
	}
	srcIP, dstIP, srcPort, dstPort := orientUDP(direction, mSess.Laddr.IP, mSess.Raddr.IP, uint16(mSess.Laddr.Port)+1, uint16(mSess.Raddr.Port)+1)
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
}

func (r *rtcpDispatcher) onRead(pkt rtcp.Packet) {
	r.d.captureRTCP(captureDirectionInbound, pkt, time.Now())
	r.d.mu.Lock()
	fn := r.d.currentCall.externalRTCPRead
	r.d.mu.Unlock()
	if fn != nil {
		fn(pkt)
	}
}

func (r *rtcpDispatcher) onWrite(pkt rtcp.Packet) {
	r.d.captureRTCP(captureDirectionOutbound, pkt, time.Now())
	r.d.mu.Lock()
	fn := r.d.currentCall.externalRTCPWrite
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
	d.mu.Lock()
	d.currentCall.externalRTCPRead = onRead
	d.currentCall.externalRTCPWrite = onWrite
	d.mu.Unlock()
}
