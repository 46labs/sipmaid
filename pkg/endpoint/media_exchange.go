package endpoint

import (
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/emiago/diago/media"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/types"
)

// exchange is the one re-INVITE negotiated on a fork of the running media
// session. The fork takes the remote description; at the commit point (RFC
// 3264 §§5-6) the owner switches RTP to it. Until then media is unchanged.
type exchange struct {
	dialog *dialog.State
	cseq   uint32
	// dir is RoleUAC when this endpoint sent the re-INVITE.
	dir  dialog.Role
	fork *media.MediaSession
	// capabilities is the configured codec list, restored after an
	// offer narrowed it, so the next re-INVITE can offer the rest.
	capabilities []media.Codec
	// offer is the peer's offer, re-applied when the answer narrows it.
	offer []byte
	// remoteOffer: the peer offered and this side answers from the fork.
	remoteOffer bool
	// kept: no fork; the exchange keeps the running session and its key and
	// settles direction only (key_continuity.go). offeredDir is the
	// direction this side offered, answerDir the one it answered; offeredCN
	// and answerCN the CN type of each, -1 for none.
	kept                  bool
	offeredDir, answerDir string
	offeredCN, answerCN   int
	// forkRender is the fork's last LocalSDP, the key it encrypts with, which
	// becomes the call's active description when media switches to it.
	forkRender []byte
	// newDialog: the exchange opens a dialog on a call with media. The
	// direction this side asked for on its other dialog does not apply; at
	// the commit the call's wish becomes wish, what this one asked for.
	newDialog bool
	wish      string
}

func (x *exchange) is(ds *dialog.State, cseq uint32, dir dialog.Role) bool {
	return x != nil && x.dialog == ds && x.cseq == cseq && x.dir == dir
}

// answering reports an exchange for (ds, cseq, dir) this side answers.
// CSeq numbers are per direction, so dir is part of the key.
func (x *exchange) answering(ds *dialog.State, cseq uint32, dir dialog.Role) bool {
	return x.is(ds, cseq, dir) && x.remoteOffer
}

// forkable reports whether a re-INVITE can reach this call's media: RTP is
// armed, and no DTLS state that Fork would drop. A plain ICE leg forks: the
// fork keeps the session's conns, so RTP stays on the selected pair. Owner
// goroutine.
func forkable(c *call, v *mediaView) bool {
	return v.rtp != nil && v.sess != nil && v.sess.SecureRTP != 2 && (c.webrtc == nil || c.webrtc.plain)
}

// startFork forks the running session for re-INVITE cseq, or returns nil
// when media cannot take it. Owner goroutine.
func (d *Diago) startFork(c *call, cseq uint32) *media.MediaSession {
	v := c.media.load()
	if !forkable(c, v) {
		return nil
	}
	if c.media.pending != nil {
		log.Printf("diago %q: re-INVITE CSeq %d while CSeq %d is open; not applied to media", d.name, cseq, c.media.pending.cseq)
		return nil
	}
	// Fork drops SDES; the fork keys itself from the exchange's offer or answer.
	fork := v.sess.Fork()
	fork.SecureRTP, fork.SRTPAlg = v.sess.SecureRTP, v.sess.SRTPAlg
	return fork
}

// closeExchange clears the pending exchange. An offer this side sent went
// out one o= version ahead; rendering once keeps the next offer newer (RFC
// 3264 §8). A call that keeps its key owns its o= instead, and rendering
// would re-key it. Owner goroutine.
func (d *Diago) closeExchange(c *call) {
	x := c.media.pending
	c.media.pending = nil
	if x != nil && !x.remoteOffer && !d.keepsKey() {
		_ = c.media.load().sess.LocalSDP()
		c.media.renders++
	}
}

// buildForkOffer renders an offer from a fork and opens its exchange, for a
// re-INVITE (dir RoleUAC), the 2xx to a bodyless one (RoleUAS), or a new
// dialog's INVITE (newDialog). Otherwise the offer comes from the running
// session and opened is false.
func (d *Diago) buildForkOffer(c *call, step types.Step, ds *dialog.State, cseq uint32, dir dialog.Role, newDialog bool) (body []byte, opened bool, err error) {
	if !newDialog {
		if wire, ok := d.keptOffer(c, step, ds, cseq, dir); ok {
			return wire, true, nil
		}
	}
	if err := d.awaitICE(c); err != nil {
		return nil, false, err
	}
	var fork *media.MediaSession
	var capabilities []media.Codec
	if !c.media.do(func() {
		if fork = d.startFork(c, cseq); fork != nil {
			// The fork renders the direction asked for (a hold), or the one
			// last asked for, so its render can be the wire. A new dialog
			// starts from sendrecv: the fork copies the running session's
			// mode, which is the other dialog's.
			switch {
			case step.SDP != nil && step.SDP.Direction != "":
				fork.Mode = step.SDP.Direction
			case newDialog:
				fork.Mode = dirSendrecv
			case c.media.wish != "":
				fork.Mode = c.media.wish
			}
			capabilities = slices.Clone(fork.Codecs)
			body = renderSDP(fork)
		}
	}) {
		return nil, false, fmt.Errorf("diago %q: %w", d.name, errMediaStopped)
	}
	if fork != nil {
		edit := func(b []byte) []byte {
			b = d.localEdits(b, SDPRoleOffer, nil)
			if step.SDP != nil {
				b = applySDP(b, step.SDP)
			}
			return b
		}
		wire := edit(body)
		fork.Codecs = offeredCodecs(fork.Codecs, wire)
		// The step's codec filter may have dropped CN from the wire.
		again := setCN(d.localEdits(renderSDP(fork), SDPRoleOffer, nil), sdpCNPT(wire))
		if fork.SecureRTP != 0 {
			// Each render keys anew: the last one is what the fork encrypts
			// with, so it is the one sent.
			wire = edit(again)
		}
		if len(fork.Codecs) > 0 && sameAudio(withoutCrypto(wire), withoutCrypto(again)) {
			c.media.do(func() {
				if c.media.pending == nil {
					c.media.pending = &exchange{dialog: ds, cseq: cseq, dir: dir, fork: fork, capabilities: capabilities, forkRender: wire, newDialog: newDialog}
					if newDialog && step.SDP != nil {
						c.media.pending.wish = step.SDP.Direction
					}
					opened = true
					if d.sdes() {
						wire = c.media.stampOrigin(wire)
					}
				}
			})
			if opened {
				// A plain ICE leg repeats its credentials on the re-offer.
				wire, err = d.decorateWebRTC(c, wire, true, "")
				return wire, err == nil, err
			}
		}
	}
	body, err = d.buildLocalSDP(c, step, SDPRoleOffer, ds)
	return body, false, err
}

// openAnswerExchange starts an exchange on the peer's offer, which the fork
// takes: a received re-INVITE's (dir RoleUAS), the 2xx to a bodyless one
// this side sent (RoleUAC), or a new dialog's INVITE (newDialog), which
// always forks and answers without the wish another dialog left.
func (d *Diago) openAnswerExchange(c *call, ds *dialog.State, cseq uint32, dir dialog.Role, offer []byte, newDialog bool) {
	if d.awaitICE(c) != nil {
		return // the leg failed; its error fails the scenario
	}
	c.media.do(func() {
		audio, _, _ := sdp.AudioOnly(offer)
		if !newDialog && d.keptKey(c, c.media.load()) && peerContinues(audio, c.media.committed, c.media.active, sendingCodec(c.media.load().sess), d.cfg.RTCPMux, false) &&
			within(c.media.replyDir(sdp.Direction(audio)), c.media.sessionDir()) {
			c.media.pending = &exchange{dialog: ds, cseq: cseq, dir: dir, offer: offer, remoteOffer: true, kept: true, answerCN: sdpCNPT(c.media.active)}
			return
		}
		fork := d.startFork(c, cseq)
		if fork == nil {
			return
		}
		// diago answers from the fork's mode: a hold this side asked for holds.
		// A new dialog's answer starts from sendrecv, not the running
		// session's mode, which the fork copies.
		switch {
		case newDialog:
			fork.Mode = dirSendrecv
		case c.media.wish != "":
			fork.Mode = c.media.wish
		}
		if err := answerRemoteSDP(fork, audio); err != nil {
			log.Printf("diago %q: re-INVITE CSeq %d offer not applicable: %v", d.name, cseq, err)
			return
		}
		addPeerTelephoneEvent(fork, audio)
		c.media.pending = &exchange{dialog: ds, cseq: cseq, dir: dir, fork: fork, offer: offer, remoteOffer: true, newDialog: newDialog}
	})
}

// narrowExchange re-applies the peer's offer to the fork with only the
// codecs the edited answer keeps, so `@sdp.codec` on the answer picks the
// codec. False, with the exchange dropped, when none is left.
func (d *Diago) narrowExchange(c *call, ds *dialog.State, cseq uint32, dir dialog.Role, wire []byte) bool {
	ok := false
	c.media.do(func() {
		x := c.media.pending
		if !x.answering(ds, cseq, dir) {
			return
		}
		if x.kept && !d.forkKept(c, x, sdp.Direction(wire)) {
			d.closeExchange(c)
			return
		}
		capabilities := slices.Clone(x.fork.Codecs)
		x.fork.Codecs = offeredCodecs(x.fork.Codecs, wire)
		audio, _, _ := sdp.AudioOnly(x.offer)
		if len(x.fork.Codecs) == 0 || remoteSDP(x.fork, audio) != nil {
			d.closeExchange(c)
			return
		}
		addPeerTelephoneEvent(x.fork, audio)
		x.fork.Codecs = mergeCodecs(capabilities, x.fork.Codecs)
		ok = true
	})
	return ok
}

// answerExchange is the exchange's answer for (ds, cseq, dir), if that
// exchange is open: from the kept description, or the fork's render. A new
// dialog's fork answers the direction asked for, the answer step's
// @sdp.direction. Owner goroutine.
func answerExchange(c *call, ds *dialog.State, cseq uint32, dir dialog.Role, asked string) ([]byte, bool) {
	x := c.media.pending
	if !x.answering(ds, cseq, dir) {
		return nil, false
	}
	audio, _, _ := sdp.AudioOnly(x.offer)
	if x.kept {
		return c.media.keptRender(c.media.replyDir(sdp.Direction(audio))), true
	}
	if x.newDialog && asked != "" && x.fork.Mode != asked {
		// diago settles the answer's direction when it takes the offer.
		x.fork.Mode = asked
		if remoteSDP(x.fork, audio) != nil {
			return nil, false
		}
		x.wish = asked
	}
	x.forkRender = renderSDP(x.fork)
	return x.forkRender, true
}

// dropExchange abandons the exchange for (ds, cseq, dir), if open; media
// continues as it was.
func (d *Diago) dropExchange(c *call, ds *dialog.State, cseq uint32, dir dialog.Role) {
	c.media.do(func() {
		if c.media.pending.is(ds, cseq, dir) {
			d.closeExchange(c)
		}
	})
}

// dropOwnOffer drops this side's offer for its re-INVITE (ds, cseq),
// leaving an exchange that waits on this side's ACK answer.
func (d *Diago) dropOwnOffer(c *call, ds *dialog.State, cseq uint32) {
	c.media.do(func() {
		if x := c.media.pending; x.is(ds, cseq, dialog.RoleUAC) && !x.remoteOffer {
			d.closeExchange(c)
		}
	})
}

// commitOnAnswer settles the exchange this side offered from for
// (ds, cseq, dir) with the peer's answer: applied, media switches; empty or
// refused, the exchange is dropped. open reports such an exchange.
func (d *Diago) commitOnAnswer(c *call, ds *dialog.State, cseq uint32, dir dialog.Role, answer []byte) (open, committed bool) {
	c.media.do(func() {
		x := c.media.pending
		if !x.is(ds, cseq, dir) || x.remoteOffer {
			return
		}
		open = true
		audio, _, _ := sdp.AudioOnly(answer)
		if len(answer) == 0 {
			d.closeExchange(c)
			return
		}
		if x.kept {
			c.media.pending = nil
			if committed = d.settleKept(c, cseq, x.offeredDir, audio); committed {
				c.media.active = setCN(c.media.active, x.offeredCN)
			}
			return
		}
		if err := remoteSDP(x.fork, audio); err != nil {
			log.Printf("diago %q: re-INVITE CSeq %d answer not applicable, media unchanged: %v", d.name, cseq, err)
			d.closeExchange(c)
			return
		}
		c.media.pending = nil
		addPeerTelephoneEvent(x.fork, audio)
		x.fork.Codecs = mergeCodecs(x.capabilities, x.fork.Codecs)
		d.switchMedia(c, x.fork)
		c.wire.follow(audio)
		c.media.active, c.media.committed = x.forkRender, audio
		local, _ := settledDirection(sdp.Direction(x.forkRender), sdp.Direction(audio))
		c.media.setSessionDir(local)
		if x.newDialog {
			c.media.wish = x.wish
		}
		committed = true
	})
	return open, committed
}

// commitAnswerSent switches to the fork once this side's answer from it is
// on the wire: in the 2xx (dir RoleUAS) or the ACK (RoleUAC).
func (d *Diago) commitAnswerSent(c *call, ds *dialog.State, cseq uint32, dir dialog.Role) {
	c.media.do(func() {
		if x := c.media.pending; x.answering(ds, cseq, dir) {
			c.media.pending = nil
			audio, _, _ := sdp.AudioOnly(x.offer)
			if x.kept {
				c.media.active = setCN(c.media.active, x.answerCN)
				c.media.committed = audio
				c.wire.negotiate(selectedCrypto(audio, c.media.active))
				c.media.load().path.muted.Store(!sends(x.answerDir))
				return
			}
			d.switchMedia(c, x.fork)
			c.wire.follow(audio)
			c.media.active, c.media.committed = x.forkRender, audio
			c.media.setSessionDir(sdp.Direction(x.forkRender))
			if x.newDialog {
				c.media.wish = x.wish
			}
		}
	})
}

// mergeCodecs is base plus any of extra not in it (a peer's
// telephone-event type added on the answer).
func mergeCodecs(base, extra []media.Codec) []media.Codec {
	out := slices.Clone(base)
	for _, c := range extra {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// switchMedia moves RTP to fork as diago's own update does, and repoints
// the packet path. A codec change publishes a new writer; a monitor error
// is reported by the next media step. Owner goroutine.
func (d *Diago) switchMedia(c *call, fork *media.MediaSession) {
	v := *c.media.load()
	oldCodec := media.CodecAudioFromSession(v.sess)
	newCodec := media.CodecAudioFromSession(fork)

	var errs []string
	if err := v.rtp.MonitorClose(); err != nil {
		errs = append(errs, "stop RTCP monitor: "+err.Error())
	}
	rtpSess := v.rtp.Fork(fork)
	if err := rtpSess.MonitorBackground(); err != nil {
		errs = append(errs, "start RTCP monitor: "+err.Error())
	}
	stalePT := -1
	if oldCodec.PayloadType != newCodec.PayloadType {
		stalePT = int(oldCodec.PayloadType)
	}
	v.path.setRTP(rtpSess, stalePT)
	v.sess, v.rtp = fork, rtpSess
	if oldCodec.PayloadType != newCodec.PayloadType || oldCodec.SampleRate != newCodec.SampleRate {
		v.writer = media.NewRTPPacketWriter(v.path, newCodec)
	}
	if len(errs) > 0 && v.err == nil {
		v.err = fmt.Errorf("diago %q: re-INVITE media update: %s", d.name, strings.Join(errs, "; "))
	}
	c.media.publish(v)
}

// offeredCodecs keeps the codecs whose payload type wire's audio section
// offers, in the wire's order.
func offeredCodecs(codecs []media.Codec, wire []byte) []media.Codec {
	var out []media.Codec
	for _, f := range sdp.Formats(wire) {
		if i := slices.IndexFunc(codecs, func(c media.Codec) bool { return c.PayloadType == f.PT }); i >= 0 {
			out = append(out, codecs[i])
		}
	}
	return out
}

// withoutCrypto drops the SDES key material, which every render makes
// anew; the tag and suite still compare.
func withoutCrypto(b []byte) []byte {
	return sdp.EditCryptos(b, func(c *sdp.Crypto) { c.Key, c.Lifetime, c.MKI = "", "", "" })
}

// sameAudio reports whether a and b describe the same audio stream: equal
// session lines apart from o= (a fork's version runs ahead), and equal first
// audio sections.
func sameAudio(a, b []byte) bool {
	sa, ma := sdp.Split(a)
	sb, mb := sdp.Split(b)
	origin := func(l string) bool { return strings.HasPrefix(l, "o=") }
	if !slices.Equal(slices.DeleteFunc(sa, origin), slices.DeleteFunc(sb, origin)) {
		return false
	}
	xa, oka := sdp.Audio(ma)
	xb, okb := sdp.Audio(mb)
	// Attribute order carries no meaning; applySDP appends what it edits.
	return oka && okb && xa.Line == xb.Line && slices.Equal(slices.Sorted(slices.Values(xa.Attrs)), slices.Sorted(slices.Values(xb.Attrs)))
}
