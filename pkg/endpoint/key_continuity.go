package endpoint

import (
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/diago/media"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/types"
)

// SDES key continuity (docs/specs/2026-10-15-sdes-key-continuity-design.md).
// diago makes a new local key on every LocalSDP and keeps its key context
// private, so an SDES call keeps its key only while nothing re-renders its
// session or switches it to a fork. With @srtp.rekey off, a re-INVITE that
// changes nothing but direction is answered and offered from the description
// that set the key, and settles without touching media.

const (
	dirSendrecv = "sendrecv"
	dirSendonly = "sendonly"
	dirRecvonly = "recvonly"
	dirInactive = "inactive"
)

// directionIsHeld reports a description whose audio is not sendrecv: on
// hold one way or the other, or inactive.
func directionIsHeld(body []byte) bool {
	return sdp.Direction(body) != dirSendrecv
}

// answerDirection is the direction of an answer to an offer with dir (RFC
// 3264 §6.1). It also turns a peer's answer into this side's direction.
func answerDirection(dir string) string {
	switch dir {
	case dirSendonly:
		return dirRecvonly
	case dirRecvonly:
		return dirSendonly
	case dirInactive:
		return dirInactive
	}
	return dirSendrecv
}

func sends(dir string) bool    { return dir == dirSendrecv || dir == dirSendonly }
func receives(dir string) bool { return dir == dirSendrecv || dir == dirRecvonly }

// meet allows what both a and b allow.
func meet(a, b string) string {
	switch s, r := sends(a) && sends(b), receives(a) && receives(b); {
	case s && r:
		return dirSendrecv
	case s:
		return dirSendonly
	case r:
		return dirRecvonly
	}
	return dirInactive
}

// wishDir is the direction this side asks for absent @sdp.direction.
// Owner goroutine.
func (o *mediaOwner) wishDir() string {
	if o.wish == "" {
		return dirSendrecv
	}
	return o.wish
}

// asked is the direction step asks for: its @sdp.direction, else the wish.
// Owner goroutine.
func (o *mediaOwner) asked(step types.Step) string {
	if step.SDP != nil && step.SDP.Direction != "" {
		return step.SDP.Direction
	}
	return o.wishDir()
}

// noteWish records step's @sdp.direction as the wish once the generated
// body carrying it is on the wire; an author's body that replaced it asked
// for nothing.
func (d *Diago) noteWish(c *call, step types.Step) {
	if step.SDP == nil || step.SDP.Direction == "" {
		return
	}
	c.media.do(func() { c.media.wish = step.SDP.Direction })
}

// replyDir is this side's answer to an offer with dir: the RFC 3264 §6.1
// reply, no wider than its wish. Owner goroutine.
func (o *mediaOwner) replyDir(dir string) string {
	return meet(answerDirection(dir), o.wishDir())
}

// within reports whether dir allows nothing base does not.
func within(dir, base string) bool {
	return (!sends(dir) || sends(base)) && (!receives(dir) || receives(base))
}

// settledDirection is this side's direction once the peer answered answer to
// this side's offered direction; false when the answer allows more than the
// offer did (RFC 3264 §6.1).
func settledDirection(offered, answer string) (string, bool) {
	local := answerDirection(answer)
	if (sends(local) && !sends(offered)) || (receives(local) && !receives(offered)) {
		return local, false
	}
	return local, true
}

// codecName is a format's lower-case encoding name, the key the codec
// comparisons use; "" for a type with no name.
func codecName(f sdp.Format) string { return strings.ToLower(f.Name) }

// codecNameSet is the set of codec names the audio section offers.
func codecNameSet(body []byte) map[string]bool {
	set := map[string]bool{}
	for _, f := range sdp.Formats(body) {
		if n := codecName(f); n != "" {
			set[n] = true
		}
	}
	return set
}

// transport is what has to stay equal for media to continue unchanged,
// besides the crypto descriptor in use: the connection address, audio port
// and profile, and rtcp-mux when this side muxes (rtcp_mux=true), as the
// call's transport follows it (rtptransport.go).
func transport(body []byte, mux bool) string {
	_, sections := sdp.Split(body)
	audio, _ := sdp.Audio(sections)
	conn := ""
	for _, l := range sdp.Scope(body) {
		if strings.HasPrefix(l, "c=") {
			conn = l
		}
	}
	return strings.Join([]string{conn, audio.Port(), audio.Proto(), strconv.FormatBool(mux && audio.Has("a=rtcp-mux"))}, "|")
}

// cryptoTag is the tag of the first a=crypto line, the one this side uses.
func cryptoTag(body []byte) string {
	if cs := sdp.Cryptos(body); len(cs) > 0 {
		return cs[0].Tag
	}
	return ""
}

// cryptoWithTag is body's a=crypto descriptor with tag (suite, key,
// lifetime, MKI): of a peer's alternatives, the one in use. Zero for none.
func cryptoWithTag(body []byte, tag string) sdp.Crypto {
	for _, c := range sdp.Cryptos(body) {
		if c.Tag == tag {
			return c
		}
	}
	return sdp.Crypto{}
}

// sameMedia reports whether next, the peer's new description, continues the
// media committed (the peer's last applied one) negotiated against active
// (this side's): the same transport, the same crypto descriptor for the tag
// in use, and the same codecs in common with this side, each with the same
// payload type, rtpmap and fmtp. o=, direction and unused crypto
// alternatives are not compared.
func sameMedia(next, committed, active []byte, mux bool) bool {
	tag := cryptoTag(active)
	return peerContinues(next, committed, active, codecInUse(active, committed), mux, false) &&
		cryptoWithTag(next, tag) == cryptoWithTag(committed, tag)
}

// peerContinues is sameMedia with the peer free to change its own key, to
// a usable one in the tag, suite and session parameters in use: the
// transport re-encrypts it toward the one diago holds (rtptransport.go). An
// answer may also drop codecs, other than inUse, the one diago sends.
func peerContinues(next, committed, active []byte, inUse string, mux, answer bool) bool {
	if transport(next, mux) != transport(committed, mux) {
		return false
	}
	line, was := selectedCrypto(next, active), selectedCrypto(committed, active)
	if line.Key == "" || was.Key == "" || line.Suite != was.Suite || line.Params != was.Params {
		return false
	}
	if profile := sdp.Suites[line.Suite].Profile; profile == 0 || sdesContextFor(sdesKeyID(line), profile) == nil {
		return false
	}
	ours := codecNameSet(active)
	a, b := codecDescriptors(next, ours), codecDescriptors(committed, ours)
	if !answer && len(a) != len(b) {
		return false
	}
	kept := false
	for key, d := range a {
		if b[key] != d {
			return false
		}
		kept = kept || key.name == inUse
	}
	return kept
}

// sendingCodec is the lower-case name of the codec sess sends. Owner
// goroutine.
func sendingCodec(sess *media.MediaSession) string {
	return strings.ToLower(media.CodecAudioFromSession(sess).Name)
}

// selectedCrypto is body's a=crypto line with the tag active uses.
func selectedCrypto(body, active []byte) sdp.Crypto {
	return cryptoWithTag(body, cryptoTag(active))
}

// codecInUse is a description pair's first common audio codec, the one
// diago picks when it renders from active.
func codecInUse(active, committed []byte) string {
	theirs := codecNameSet(committed)
	for _, f := range sdp.Formats(active) {
		if n := codecName(f); n != "" && theirs[n] && n != "telephone-event" && n != "cn" {
			return n
		}
	}
	return ""
}

// codecKey names a codec in a description: its name and clock rate. One
// name may be offered at two rates, as FreeSWITCH offers telephone-event at
// 8000 and 48000 Hz beside opus, and an answer keeps one.
type codecKey struct {
	name  string
	clock int
}

// codecDescriptors maps each codec of body this side also has to its
// payload type, clock, channels and fmtp.
func codecDescriptors(body []byte, ours map[string]bool) map[codecKey]string {
	out := map[codecKey]string{}
	for _, f := range sdp.Formats(body) {
		// CN is outside diago's codecs; withCN follows it per exchange.
		if name := codecName(f); ours[name] && name != "cn" {
			out[codecKey{name, f.Clock}] = fmt.Sprintf("%d/%d/%d %s", f.PT, f.Clock, f.Channels, f.Fmtp)
		}
	}
	return out
}

func hasCrypto(body []byte) bool {
	return len(sdp.Cryptos(body)) > 0
}

// narrowed is active with only the codecs committed also has, and their
// rtpmap and fmtp: what diago's own next render would negotiate. With
// nothing in common it is active as it was, for the comparison to refuse.
func narrowed(active, committed []byte) []byte {
	keep := codecNameSet(committed)
	kept := func(f sdp.Format) bool { return keep[codecName(f)] }
	if !slices.ContainsFunc(sdp.Formats(active), kept) {
		return active
	}
	return sdp.EditAudio(active, func(s *sdp.Section) { s.Keep(kept) })
}

// keptRender is the description this side sends on a kept-key exchange:
// active narrowed to the negotiated codecs, with dir. Owner goroutine.
func (o *mediaOwner) keptRender(dir string) []byte {
	return applySDP(narrowed(o.active, o.committed), &types.SDPConfig{Direction: dir})
}

// stampOrigin gives body the call's o= session ID and the next version, so
// renders from the kept description, forks and the running session stay one
// monotonic sequence (RFC 3264 §8). Owner goroutine.
func (o *mediaOwner) stampOrigin(body []byte) []byte {
	return sdp.EditOrigin(body, func(org *sdp.Origin) {
		if !o.originSet {
			// An answerer's diago took the offerer's session ID from
			// RemoteSDP; the call needs its own (RFC 4566 §5.2).
			id := org.ID
			if peer, ok := sdp.ParseOrigin(o.committed); ok && peer.ID == id {
				id = ntpNow()
				if id == peer.ID {
					id++
				}
			}
			o.sessID, o.version, o.originSet = id, org.Version, true
		} else {
			o.version = max(o.version+1, org.Version)
		}
		org.ID, org.Version = o.sessID, o.version
	})
}

// sdes reports a participant that offers SDES-SRTP. Its generated bodies
// carry the call's own o=: diago adopts a peer's session ID on RemoteSDP.
func (d *Diago) sdes() bool { return strings.EqualFold(d.cfg.SRTP, "sdes") }

// keepsKey reports a participant whose SDES calls keep their key.
func (d *Diago) keepsKey() bool { return d.sdes() && !d.cfg.SRTPRekey }

// keepingKey reports whether call c renders from its kept description: its
// running session holds an SDES key, RTP is armed and both sides'
// descriptions are known. Owner goroutine.
func (d *Diago) keepingKey(c *call, v *mediaView) bool {
	return d.keepsKey() && v.rtp != nil && v.sess != nil && v.sess.SecureRTP == 1 && c.webrtc == nil &&
		hasCrypto(c.media.active) && hasCrypto(c.media.committed)
}

// keptKey is keepingKey with no exchange open, so a new one can start.
func (d *Diago) keptKey(c *call, v *mediaView) bool {
	return c.media.pending == nil && d.keepingKey(c, v)
}

// keptOffer is a re-INVITE's offer (dir RoleUAC) or a bodyless one's 2xx
// offer (RoleUAS) from the kept description, opening a kept exchange. False
// when the call does not keep its key or the step's edits change media,
// which take the fork path.
func (d *Diago) keptOffer(c *call, step types.Step, ds *dialog.State, cseq uint32, dir dialog.Role) (wire []byte, ok bool) {
	c.media.do(func() {
		if !d.keptKey(c, c.media.load()) {
			return
		}
		offered := c.media.asked(step)
		if !within(offered, c.media.sessionDir()) {
			// diago dropped writes or reads in its own mode; only a fork resets it.
			return
		}
		wire = c.media.keptRender(offered)
	})
	if wire == nil {
		return nil, false
	}
	wire = d.localEdits(wire, SDPRoleOffer, nil)
	if step.SDP != nil {
		edited := applySDP(wire, step.SDP)
		if !sameMedia(edited, wire, wire, d.cfg.RTCPMux) {
			log.Printf("diago %q: re-INVITE CSeq %d changes media; offered from a fork with a new key", d.name, cseq)
			return nil, false
		}
		wire = edited
	}
	c.media.do(func() {
		if c.media.pending != nil {
			return
		}
		c.media.pending = &exchange{dialog: ds, cseq: cseq, dir: dir, kept: true, offeredDir: sdp.Direction(wire), offeredCN: sdpCNPT(wire)}
		wire, ok = c.media.stampOrigin(wire), true
	})
	return wire, ok
}

// settleKept takes the peer's answer to a kept-key offer: the same media
// settles the direction; anything else is recorded on the call, reported
// by the next media step, as media cannot follow it without a new local key.
// Owner goroutine.
func (d *Diago) settleKept(c *call, cseq uint32, offered string, answer []byte) bool {
	if !peerContinues(answer, c.media.committed, c.media.active, sendingCodec(c.media.load().sess), d.cfg.RTCPMux, true) {
		d.recordMediaErr(c, fmt.Errorf("diago %q: re-INVITE CSeq %d answer changes media, which a kept SDES key cannot follow", d.name, cseq))
		return false
	}
	local, ok := settledDirection(offered, sdp.Direction(answer))
	if !ok {
		d.recordMediaErr(c, fmt.Errorf("diago %q: re-INVITE CSeq %d answer %s exceeds the offered %s", d.name, cseq, sdp.Direction(answer), offered))
		return false
	}
	c.media.committed = answer
	c.wire.negotiate(selectedCrypto(answer, c.media.active))
	c.media.load().path.muted.Store(!sends(local))
	return true
}

// sessionDir is the running session's own direction, what diago negotiated
// on its last RemoteSDP; sendrecv until one is known. Owner goroutine.
func (o *mediaOwner) sessionDir() string {
	if o.diagoDir == "" {
		return dirSendrecv
	}
	return o.diagoDir
}

// forkKept moves a kept exchange this side answers onto a fork, when the
// answer's edits change media; dir is the direction the edited answer asks
// for. The answer then carries a new key. Owner goroutine.
func (d *Diago) forkKept(c *call, x *exchange, dir string) bool {
	v := c.media.load()
	if !forkable(c, v) {
		return false
	}
	fork := v.sess.Fork()
	fork.SecureRTP, fork.SRTPAlg = v.sess.SecureRTP, v.sess.SRTPAlg
	// Fork copies the running mode; diago answers from the fork's.
	fork.Mode = dir
	audio, _, _ := sdp.AudioOnly(x.offer)
	if err := answerRemoteSDP(fork, audio); err != nil {
		log.Printf("diago %q: re-INVITE CSeq %d offer not applicable: %v", d.name, x.cseq, err)
		return false
	}
	addPeerTelephoneEvent(fork, audio)
	x.fork, x.kept = fork, false
	log.Printf("diago %q: re-INVITE CSeq %d answer changes media; answered from a fork with a new key", d.name, x.cseq)
	return true
}

// recordMediaErr keeps the first media failure for the next media step.
// Owner goroutine.
func (d *Diago) recordMediaErr(c *call, err error) {
	log.Print(err)
	v := *c.media.load()
	if v.err == nil {
		v.err = err
		c.media.publish(v)
	}
}

// setSessionDir records the running session's negotiated direction after a
// fork switch or the first answer. diago drops recvonly writes itself but
// not inactive ones, so the send gate follows it. Owner goroutine.
func (o *mediaOwner) setSessionDir(dir string) {
	o.diagoDir = dir
	if v := o.load(); v.path != nil {
		v.path.muted.Store(!sends(dir))
	}
}

// ntpNow is the current NTP-format seconds, the session ID RFC 4566 §5.2
// suggests.
func ntpNow() uint64 { return uint64(time.Now().Unix()) + 2208988800 }
