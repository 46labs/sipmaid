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

// Comfort noise: with `%% @media.send_cn true`, a controlled endpoint sends
// RFC 3389 CN every 100 ms while PlayAudio is not sending. It starts with
// RTP (initRTP) and stops with the endpoint (Stop waits on cnDone). Each
// emit takes the call's sendMu, which PlayAudio holds across its loop, so CN
// never interleaves with audio.
//
// CN bypasses RTPSession.WriteRTP: diago returns on an unknown payload type
// without releasing s.rtcpMU (rtp_session.go), and CN is never in its codec
// list. MediaSession.WriteRTP goes straight to the wire; CN keeps its own
// SSRC, sequence and timestamp (RFC 3389 allows a distinct stream). It goes
// out only on a call that negotiated it, on the peer's payload type.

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
	payload := []byte{cnSilenceLevel}

	// Each packet is due cnInterval after the one before was due, and its
	// timestamp is its due time on the 8 kHz G.711 clock CN shares here
	// (RFC 3550 §5.1). A stall, or a playback holding sendMu, delays the
	// packets due in it rather than dropping them (send_lateness.go).
	go func() {
		defer close(d.cnDone)
		next := start.Add(cnInterval)
		timer := time.NewTimer(cnInterval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			for ; !next.After(time.Now()) && ctx.Err() == nil; next = next.Add(cnInterval) {
				ts := base + uint32(next.Sub(start).Seconds()*8000)
				if !d.emitCN(ssrc, &seq, ts, next, payload) {
					return
				}
			}
			timer.Reset(time.Until(next))
		}
	}()
}

// emitCN sends one Comfort Noise packet. Returns false when the
// endpoint's RTP session is gone (post-Stop race) so the caller can
// exit the goroutine.
//
// Observer fan-out goes through buildRTPObserverLocked so any future
// observer slot added there (capture, metrics, etc.) flows here too,
// without a second copy of the fan-out.
func (d *Diago) emitCN(ssrc uint32, seq *uint32, ts uint32, due time.Time, payload []byte) bool {
	v := d.currentCall.media.load()
	rtpSess := v.rtp
	if v.path != nil && v.path.muted.Load() {
		return true // held by a kept-key exchange; the generator keeps running
	}
	d.currentCall.mu.Lock()
	composite := d.buildRTPObserverLocked(d.currentCall)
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
			Version:     2,
			PayloadType: uint8(pt),
			SSRC:        ssrc,
			Timestamp:   ts,
		},
		Payload: payload,
	}

	d.currentCall.sendMu.Lock()
	// Held while this packet waited for the lock, or due before a send's
	// audio was due to end: that audio covered the time, so CN for it is
	// not owed, and takes no sequence number.
	if v.path != nil && v.path.muted.Load() || due.Before(d.currentCall.sentAt) {
		d.currentCall.sendMu.Unlock()
		return true
	}
	pkt.SequenceNumber = uint16(atomic.AddUint32(seq, 1))
	done := declare(ssrc, due)
	_ = rtpSess.Sess.WriteRTP(pkt)
	done()
	d.currentCall.sendMu.Unlock()

	if composite != nil {
		composite.OnRTPWrite(pkt, time.Now())
	}
	return true
}

// negotiatedCN is the payload type the peer's committed description lists
// for CN when this side's active one carries CN too, -1 otherwise.
func negotiatedCN(active, committed []byte) int {
	if sdpCNPT(active) < 0 {
		return -1
	}
	return sdpCNPT(committed)
}

// sdpCNPT is the payload type body's audio section lists for CN at 8 kHz:
// 13, or a dynamic type whose rtpmap names CN/8000 (or CN/8000/1). -1
// without one, a declined audio section included.
func sdpCNPT(body []byte) int {
	return cnPT(sdp.Formats(body))
}

func cnPT(formats []sdp.Format) int {
	for _, f := range formats {
		if f.Is("CN") && f.Clock == 8000 && f.Channels <= 1 && (f.PT == cnPayloadType || f.PT >= 96) {
			return int(f.PT)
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
	if role != SDPRoleAnswer {
		return setCN(body, cnPayloadType)
	}
	pt := sdpCNPT(offer)
	return placeCN(body, pt, cnFollowers(offer, pt)...)
}

// cnFollowers are the formats after CN type pt in offer's first audio
// section, in order: an answer lists CN where the offer did, so a peer
// that adopts the answer's order re-offers what it offered.
func cnFollowers(offer []byte, pt int) []string {
	formats := sdp.Formats(offer)
	i := slices.IndexFunc(formats, func(f sdp.Format) bool { return int(f.PT) == pt })
	if i < 0 {
		return nil
	}
	var out []string
	for _, f := range formats[i+1:] {
		out = append(out, strconv.Itoa(int(f.PT)))
	}
	return out
}

// setCN makes pt the only CN type of body's first audio section, -1 for
// none: listed after the audio codecs and before telephone-event, with
// its rtpmap. A pt another format holds leaves CN out.
func setCN(body []byte, pt int) []byte {
	var te []string // the telephone-event type CN goes before
	formats := sdp.Formats(body)
	if i := slices.IndexFunc(formats, func(f sdp.Format) bool { return f.Is("telephone-event") && f.Clock == 8000 }); i >= 0 {
		te = []string{strconv.Itoa(int(formats[i].PT))}
	}
	return placeCN(body, pt, te...)
}

// placeCN makes pt the only CN type of body's first audio section, -1 for
// none, listed and given its rtpmap before the first of before that body
// has, or after the other formats. A pt another format holds leaves CN out.
func placeCN(body []byte, pt int, before ...string) []byte {
	formats := sdp.Formats(body)
	old := cnPT(formats)
	if len(formats) == 0 || old == pt {
		return body
	}
	return sdp.EditAudio(body, func(s *sdp.Section) {
		if old >= 0 {
			s.Keep(func(f sdp.Format) bool { return int(f.PT) != old })
		}
		p := strconv.Itoa(pt)
		if pt < 0 || slices.Contains(s.PTs(), p) {
			// Another format holds the type; no CN rather than a clash.
			return
		}
		pts := s.PTs()
		at, next := len(pts), ""
		for _, b := range before {
			if j := slices.Index(pts, b); j >= 0 {
				at, next = j, b
				break
			}
		}
		s.SetPTs(slices.Insert(pts, at, p))
		line := sdp.Format{PT: uint8(pt), Name: "CN", Clock: 8000}.Rtpmap()
		at = len(s.Attrs)
		if j := slices.IndexFunc(s.Attrs, func(a string) bool { return next != "" && strings.HasPrefix(a, "a=rtpmap:"+next+" ") }); j >= 0 {
			at = j
		} else if j := lastIndexFunc(s.Attrs, func(a string) bool { return strings.HasPrefix(a, "a=rtpmap:") }); j >= 0 {
			at = j + 1
		}
		s.Attrs = slices.Insert(s.Attrs, at, line)
	})
}

func lastIndexFunc(s []string, f func(string) bool) int {
	for i, v := range slices.Backward(s) {
		if f(v) {
			return i
		}
	}
	return -1
}
