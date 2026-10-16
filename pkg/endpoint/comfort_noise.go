package endpoint

import (
	"context"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"

	"github.com/46labs/sipmaid/pkg/sdp"
)

// Cluster 5 #5: comfort-noise generation.
//
// When a scenario sets `%% @media.send_cn true`, controlled endpoints
// emit RFC 3389 Comfort Noise (RTP payload type 13) packets during
// silence windows — any time PlayAudio is not actively pushing audio.
//
// Design:
//
//   - Started by initRTP when d.cfg.SendCN is true.
//   - Stopped by Stop() which cancels d.cancel; CN goroutine selects
//     on ctx.Done. Stop() then waits on d.cnDone before tearing down
//     the RTP session.
//   - Per tick: acquires the call's sendMu, builds an rtp.Packet, and writes
//     directly via d.currentCall.rtpSess.Sess.WriteRTP (the underlying
//     MediaSession). PlayAudio holds the call's sendMu across its entire
//     write loop, so CN is starved during active playback and the
//     first audio frame is delayed by at most one in-flight CN
//     write — never dropped.
//
// Why bypass RTPPacketWriter / RTPSession.WriteRTP for CN: diago's
// (*RTPSession).WriteRTP returns on an unknown payload type without
// releasing s.rtcpMU (v0.32.2 rtp_session.go:406-420), and CN is never in
// diago's codec list (cn=true adds it to the SDP only). Writing through
// (*MediaSession).WriteRTP goes straight to the wire. CN packets keep their
// own SSRC, sequence and timestamp (RFC 3389 allows a distinct stream).
//
// CN is sent only on a call that negotiated it (cn=true, and the peer's
// description carries it), on the peer's payload type for it.
//
// CN tick interval: 100 ms.

const (
	cnPayloadType  = 13 // RFC 3389
	cnInterval     = 100 * time.Millisecond
	cnSilenceLevel = 0x7F // -127 dBov, RFC 3389 §3
)

// startCNLoopLocked spawns the comfort-noise generator goroutine if
// d.cfg.SendCN is true and the goroutine hasn't already been started.
// Caller must hold currentCall.mu.
func (d *Diago) startCNLoopLocked(ctx context.Context) {
	if !d.cfg.SendCN || d.cnDone != nil {
		return
	}
	d.cnDone = make(chan struct{})

	ssrc := rand.Uint32()
	seq := uint32(rand.Intn(0xFFFF))
	base, start := rand.Uint32(), time.Now()
	// The RTP clock runs on wall time (RFC 3550 §5.1), read once a packet
	// holds sendMu: a playback holding it delays the packet, not the clock.
	// 8 kHz, the G.711 clock CN shares here.
	ts := func() uint32 { return base + uint32(time.Since(start).Seconds()*8000) }
	payload := []byte{cnSilenceLevel}

	go func() {
		defer close(d.cnDone)
		ticker := time.NewTicker(cnInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !d.emitCN(ssrc, atomic.AddUint32(&seq, 1), ts, payload) {
					return
				}
			}
		}
	}()
}

// emitCN sends one Comfort Noise packet. Returns false when the
// endpoint's RTP session is gone (post-Stop race) so the caller can
// exit the goroutine.
//
// Observer fan-out goes through buildRTPObserverLocked so any future
// observer slot added there (capture, metrics, etc.) flows here too —
// no manual duplication of the fan-out logic (codex round 7 M2).
func (d *Diago) emitCN(ssrc, seq uint32, ts func() uint32, payload []byte) bool {
	v := d.currentCall.media.load()
	rtpSess := v.rtp
	if v.path != nil && v.path.muted.Load() {
		return true // held by a kept-key exchange; the generator keeps running
	}
	d.currentCall.mu.Lock()
	composite := d.buildRTPObserverLocked()
	d.currentCall.mu.Unlock()
	if rtpSess == nil || rtpSess.Sess == nil {
		return false
	}

	pt := -1
	if !d.currentCall.media.do(func() { pt = negotiatedCN(d.currentCall.media.active, d.currentCall.media.committed) }) {
		return false
	}
	if pt < 0 {
		return true // not negotiated (yet); a re-INVITE may add it
	}

	pkt := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    uint8(pt),
			SequenceNumber: uint16(seq),
			SSRC:           ssrc,
		},
		Payload: payload,
	}

	d.currentCall.sendMu.Lock()
	if v.path != nil && v.path.muted.Load() {
		// Held while this packet waited for the lock.
		d.currentCall.sendMu.Unlock()
		return true
	}
	pkt.Timestamp = ts()
	_ = rtpSess.Sess.WriteRTP(pkt)
	d.currentCall.sendMu.Unlock()

	if composite != nil {
		composite.OnRTPWrite(pkt, time.Now())
	}
	return true
}

// negotiatedCN is the payload type the peer's committed description lists
// for CN when this side's active one carries CN too, -1 otherwise.
func negotiatedCN(active, committed []byte) int {
	if sdpCNPT(active) < 0 || audioRejected(active) || audioRejected(committed) {
		return -1
	}
	return sdpCNPT(committed)
}

// audioRejected reports a first audio section with port 0 (RFC 3264 §6).
func audioRejected(body []byte) bool {
	_, sections := sdp.Split(body)
	audio, ok := sdp.Audio(sections)
	return ok && audio.Port() == "0"
}

// sdpCNPT is the payload type body's first audio section lists for CN at
// 8 kHz: 13, or a dynamic type whose rtpmap names CN/8000 (or CN/8000/1).
// -1 without one.
func sdpCNPT(body []byte) int {
	_, sections := sdp.Split(body)
	audio, ok := sdp.Audio(sections)
	if !ok {
		return -1
	}
	return cnPT(audio)
}

func cnPT(audio sdp.Section) int {
	f := strings.Fields(audio.Line)
	if len(f) < 4 {
		return -1
	}
	formats := f[3:]
	if slices.Contains(formats, strconv.Itoa(cnPayloadType)) {
		return cnPayloadType
	}
	for _, a := range audio.Attrs {
		rest, ok := strings.CutPrefix(a, "a=rtpmap:")
		if !ok {
			continue
		}
		pt, codec, _ := strings.Cut(rest, " ")
		name, rate, _ := strings.Cut(strings.TrimSpace(codec), "/")
		rate, channels, _ := strings.Cut(rate, "/")
		if strings.EqualFold(name, "CN") && rate == "8000" && (channels == "" || channels == "1") && slices.Contains(formats, pt) {
			if n, err := strconv.Atoi(pt); err == nil && n >= 96 && n <= 127 {
				return n
			}
		}
	}
	return -1
}

// withCN adds CN to the first audio section for cn=true: PT 13 in an
// offer, and in an answer the offer's CN type, or none when the offer has
// none (RFC 3264 §6.1). Other descriptions pass unchanged.
func (d *Diago) withCN(body []byte, role SDPRole, offer []byte) []byte {
	if !d.cfg.CN {
		return body
	}
	pt := cnPayloadType
	if role == SDPRoleAnswer {
		pt = sdpCNPT(offer)
	}
	return setCN(body, pt)
}

// setCN makes pt the only CN type of body's first audio section, -1 for
// none: listed after the audio codecs and before telephone-event, with
// its rtpmap. A pt another format holds leaves CN out.
func setCN(body []byte, pt int) []byte {
	session, sections := sdp.Split(body)
	i := slices.IndexFunc(sections, func(s sdp.Section) bool { return s.Media() == "audio" })
	if i < 0 {
		return body
	}
	s := sections[i]
	f := strings.Fields(s.Line)
	old := cnPT(s)
	if len(f) < 4 || old == pt {
		return body
	}
	formats := slices.Clone(f[3:])
	attrs := slices.Clone(s.Attrs)
	if old >= 0 {
		o := strconv.Itoa(old)
		formats = slices.DeleteFunc(formats, func(x string) bool { return x == o })
		attrs = slices.DeleteFunc(attrs, func(a string) bool {
			return strings.HasPrefix(a, "a=rtpmap:"+o+" ") || strings.HasPrefix(a, "a=fmtp:"+o+" ")
		})
	}
	if p := strconv.Itoa(pt); pt >= 0 && slices.Contains(formats, p) {
		// Another format holds the type; no CN rather than a clash.
		pt = -1
	}
	if pt >= 0 {
		p := strconv.Itoa(pt)
		te := ""
		if m := telephoneEventRTPMap.FindStringSubmatch(strings.Join(attrs, "\r\n")); m != nil {
			te = m[1]
		}
		at := len(formats)
		if j := slices.Index(formats, te); te != "" && j >= 0 {
			at = j
		}
		formats = slices.Insert(formats, at, p)
		line := "a=rtpmap:" + p + " CN/8000"
		at = len(attrs)
		if j := slices.IndexFunc(attrs, func(a string) bool { return te != "" && strings.HasPrefix(a, "a=rtpmap:"+te+" ") }); j >= 0 {
			at = j
		} else if j := lastIndexFunc(attrs, func(a string) bool { return strings.HasPrefix(a, "a=rtpmap:") }); j >= 0 {
			at = j + 1
		}
		attrs = slices.Insert(attrs, at, line)
	}
	s.Line = strings.Join(append(f[:3:3], formats...), " ")
	s.Attrs = attrs
	sections[i] = s
	return sdp.Join(session, sections)
}

func lastIndexFunc(s []string, f func(string) bool) int {
	for i := len(s) - 1; i >= 0; i-- {
		if f(s[i]) {
			return i
		}
	}
	return -1
}
