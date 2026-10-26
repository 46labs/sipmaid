package endpoint

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtcp"
)

// TrackRTP runs calls on sipmaid's transport, tracking the RTP they receive
// for rtp_continuous. Set before Start.
func (d *Diago) TrackRTP(on bool) { d.trackRTP.Store(on) }

// initRTP creates the RTPSession, reader, and writer after SDP exchange
// is complete (i.e., after ACK). It is safe to call multiple times; only
// the first call with a valid remote address has effect.
func (d *Diago) initRTP(c *call) {
	c.media.do(func() {
		v := *c.media.load()
		if v.sess == nil || v.sess.Raddr.IP == nil {
			return
		}
		if v.rtp != nil {
			return // already initialized
		}
		// A WebRTC leg arms RTP from its handshake goroutine: reading the RTP
		// conn before the DTLS flights completed would consume them.
		if c.webrtc != nil && !c.webrtc.ready() {
			return
		}
		v.rtp = media.NewRTPSession(v.sess)

		// The reader and writer ride a stable path: an observer installed
		// later swaps into it instead of rebuilding them.
		codec := media.CodecAudioFromSession(v.sess)
		c.mu.Lock()
		obs := d.buildRTPObserverLocked()
		c.mu.Unlock()
		v.path = &rtpPath{rtp: v.rtp, obs: obs, stalePT: -1, inbox: &c.media.inbox, arrival: c.lastRTPArrival, unknownPT: func(pt uint8) { d.reportUnknownPT(c, pt) }}
		v.reader = media.NewRTPPacketReader(v.path, codec)
		v.writer = media.NewRTPPacketWriter(v.path, codec)

		// Diago always owns the rtpSess RTCP callback registration so the
		// internal capture hook fires alongside any external handler
		// installed via SetRTCPHandlers. Registered AFTER NewRTPSession so
		// the pion writer goroutine sees the dispatcher from its first
		// emission.
		disp := &rtcpDispatcher{d: d, c: c}
		v.rtp.OnReadRTCP(func(pkt rtcp.Packet, _ media.RTPReadStats) {
			disp.onRead(pkt)
		})
		v.rtp.OnWriteRTCP(func(pkt rtcp.Packet, _ media.RTPWriteStats) {
			disp.onWrite(pkt)
		})

		_ = v.rtp.MonitorBackground()
		c.media.publish(v)
		go v.path.pump()

		// Start the comfort-noise generator if enabled. It
		// loads the RTP session per emit and takes the call's sendMu, the
		// write-serialization mutex shared with PlayAudio.
		c.mu.Lock()
		d.startCNLoopLocked(d.ctx)
		c.mu.Unlock()
	})
}

// buildRTPObserverLocked returns the composite RTPObserver that
// dispatches to the user-supplied observer slot AND the internal
// capture observer (when a capture writer is set). Returns nil when
// neither slot is populated, signalling initRTP / SetRTPObserver to
// bypass the wrapping path.
//
// Caller must hold c.mu.
func (d *Diago) buildRTPObserverLocked() RTPObserver {
	var observers fanoutRTPObserver
	if d.observer != nil {
		observers = append(observers, arrivedSince{RTPObserver: d.observer, since: d.observerSince})
	}
	if d.captureWriter.Load() != nil {
		observers = append(observers, &captureRTPObserver{d: d})
	}
	switch len(observers) {
	case 0:
		return nil
	case 1:
		return observers[0]
	default:
		return observers
	}
}

// SetRTPObserver installs an observer that is notified for every RTP packet
// read or written. If the RTP session is already initialized, rebuilds the
// reader/writer pair to wrap (or unwrap) the observer. Pass nil to remove.
//
// The capture observer (set via SetCapture) is independent of this slot —
// both fire in parallel when both are configured.
func (d *Diago) SetRTPObserver(obs RTPObserver) {
	// buildRTPObserverLocked and initRTP touch d.observer and the current
	// call's RTP handles under the call lock; match that here so the observer
	// slot and the reader/writer rebuild are consistent with initRTP.
	//
	// FOLLOW-UP (per-call media isolation): d.observer, the CN lifecycle
	// (d.cnDone), and the RTCP handlers are endpoint-singleton slots keyed to
	// currentCall. Under concurrent SAMPLED media they are guarded by
	// per-call locks that differ per OpenCall session, so they can race. The
	// signaling-only benchmark never exercises them (media stripped, SendCN
	// off). The correct fix is moving these slots into the call — deferred to
	// the media-isolation cycle, not patched piecemeal here.
	c := d.currentCall
	c.mu.Lock()
	d.observer = obs
	d.observerSince = time.Now()
	c.mu.Unlock()
	d.refreshObserver(c)
}

// refreshObserver installs the current observer composite on the call's
// packet path, when RTP is armed. Built on the owner, so overlapping
// updates end on the latest slots rather than whichever finished last.
func (d *Diago) refreshObserver(c *call) {
	c.media.do(func() {
		p := c.media.load().path
		if p == nil {
			return
		}
		c.mu.Lock()
		obs := d.buildRTPObserverLocked()
		c.mu.Unlock()
		p.setObserver(obs)
	})
}

// RTPReady returns true if the RTP session has been initialized (post-ACK).
func (d *Diago) RTPReady() bool { return d.currentCall.media.load().writer != nil }

// recordAudio starts recording c's received RTP to file.
func (d *Diago) recordAudio(ctx context.Context, c *call, file string) error {
	v := c.media.load()
	switch {
	case v.err != nil:
		return v.err
	case v.sess == nil:
		return fmt.Errorf("diago %q: %w", d.name, ErrMediaDisabled)
	case v.path == nil:
		return fmt.Errorf("diago %q: %w", d.name, ErrRTPNotInitialized)
	}
	release := v.path.inbox.window()
	cancel, err := startRecordRTP(ctx, file, v.path)
	if err != nil {
		release()
		return err
	}
	stop := cancel
	cancel = func() { stop(); release() }
	c.recordCancel = cancel
	c.recordFile = file
	return nil
}

// reportUnknownPT logs RTP on a payload type outside the session's codecs,
// once per call and type, unless it is the call's negotiated CN, which
// diago leaves out of its codecs (comfort_noise.go).
func (d *Diago) reportUnknownPT(c *call, pt uint8) {
	cn := -1
	c.media.do(func() { cn = negotiatedCN(c.media.active, c.media.committed) })
	if int(pt) != cn {
		log.Printf("diago %q: RTP on payload type %d, outside the session's codecs; diago drops it", d.name, pt)
	}
}
