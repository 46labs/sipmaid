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

func directionAttr(line string) (string, bool) {
	switch line {
	case "a=" + dirSendrecv, "a=" + dirSendonly, "a=" + dirRecvonly, "a=" + dirInactive:
		return line[2:], true
	}
	return "", false
}

// sdpDirection is the audio section's direction, else the session's, else
// sendrecv (RFC 4566 §6).
func sdpDirection(body []byte) string {
	session, sections := sdp.Split(body)
	if audio, ok := sdp.Audio(sections); ok {
		for _, a := range audio.Attrs {
			if d, ok := directionAttr(a); ok {
				return d
			}
		}
	}
	for _, l := range session {
		if d, ok := directionAttr(l); ok {
			return d
		}
	}
	return dirSendrecv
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

var staticCodecNames = map[string]string{
	"0": "pcmu", "3": "gsm", "4": "g723", "8": "pcma", "9": "g722", "13": "cn", "18": "g729",
}

// audioCodecs maps the audio section's payload types to lower-case encoding
// names, in m= order.
func audioCodecs(body []byte) (pts []string, names map[string]string) {
	_, sections := sdp.Split(body)
	audio, ok := sdp.Audio(sections)
	if !ok {
		return nil, nil
	}
	fields := strings.Fields(audio.Line)
	if len(fields) > 3 {
		pts = fields[3:]
	}
	names = make(map[string]string, len(pts))
	for _, pt := range pts {
		if n, ok := staticCodecNames[pt]; ok {
			names[pt] = n
		}
	}
	for _, a := range audio.Attrs {
		rest, ok := strings.CutPrefix(a, "a=rtpmap:")
		if !ok {
			continue
		}
		pt, enc, ok := strings.Cut(rest, " ")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(enc, "/")
		names[pt] = strings.ToLower(name)
	}
	return pts, names
}

func codecNameSet(body []byte) map[string]bool {
	pts, names := audioCodecs(body)
	set := make(map[string]bool, len(pts))
	for _, pt := range pts {
		set[names[pt]] = true
	}
	return set
}

// transport is what has to stay equal for media to continue unchanged,
// besides the crypto descriptor in use: the connection address, audio port
// and profile, and rtcp-mux when this side muxes (rtcp_mux=true), as the
// call's transport follows it (rtptransport.go).
func transport(body []byte, mux bool) string {
	session, sections := sdp.Split(body)
	audio, _ := sdp.Audio(sections)
	conn := ""
	for _, l := range session {
		if strings.HasPrefix(l, "c=") {
			conn = l
		}
	}
	muxed := false
	for _, a := range audio.Attrs {
		switch {
		case strings.HasPrefix(a, "c="):
			conn = a
		case a == "a=rtcp-mux":
			muxed = true
		}
	}
	fields := strings.Fields(audio.Line)
	port, proto := "", ""
	if len(fields) > 2 {
		port, proto = fields[1], fields[2]
	}
	return strings.Join([]string{conn, port, proto, strconv.FormatBool(muxed && mux)}, "|")
}

// cryptoTag is the tag of the first a=crypto line, the one this side uses.
func cryptoTag(body []byte) string {
	for _, l := range strings.Split(string(body), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimRight(l, "\r"), "a=crypto:"); ok {
			tag, _, _ := strings.Cut(rest, " ")
			return tag
		}
	}
	return ""
}

// cryptoWithTag is body's a=crypto descriptor with tag (suite, key,
// lifetime, MKI): of a peer's alternatives, the one in use.
func cryptoWithTag(body []byte, tag string) string {
	for _, l := range strings.Split(string(body), "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.HasPrefix(l, "a=crypto:"+tag+" ") {
			return l
		}
	}
	return ""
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
	line := selectedCrypto(next, active)
	was := strings.Fields(selectedCrypto(committed, active))
	f := strings.Fields(line)
	if len(f) < 3 || len(was) < 3 || f[1] != was[1] || !slices.Equal(f[3:], was[3:]) {
		return false
	}
	suite := f[1]
	if profile, ok := srtpSuites[suite]; !ok || sdesContext([]byte(line), profile) == nil {
		return false
	}
	ours := codecNameSet(active)
	a, b := codecDescriptors(next, ours), codecDescriptors(committed, ours)
	if !answer && len(a) != len(b) {
		return false
	}
	for name, d := range a {
		if b[name] != d {
			return false
		}
	}
	_, kept := a[inUse]
	return kept
}

// sendingCodec is the lower-case name of the codec sess sends. Owner
// goroutine.
func sendingCodec(sess *media.MediaSession) string {
	return strings.ToLower(media.CodecAudioFromSession(sess).Name)
}

// selectedCrypto is body's a=crypto line with the tag active uses.
func selectedCrypto(body, active []byte) string {
	return cryptoWithTag(body, cryptoTag(active))
}

// codecInUse is a description pair's first common audio codec, the one
// diago picks when it renders from active.
func codecInUse(active, committed []byte) string {
	theirs := codecNameSet(committed)
	pts, names := audioCodecs(active)
	for _, pt := range pts {
		if n := names[pt]; theirs[n] && n != "telephone-event" && n != "cn" {
			return n
		}
	}
	return ""
}

// codecDescriptors maps each codec of body this side also has to its
// payload type with its rtpmap and fmtp lines.
func codecDescriptors(body []byte, ours map[string]bool) map[string]string {
	pts, names := audioCodecs(body)
	_, sections := sdp.Split(body)
	audio, _ := sdp.Audio(sections)
	attrs := map[string][]string{}
	for _, a := range audio.Attrs {
		if pt, ok := formatAttrPT(a); ok {
			attrs[pt] = append(attrs[pt], a)
		}
	}
	out := map[string]string{}
	for _, pt := range pts {
		// CN is outside diago's codecs; withCN follows it per exchange.
		if name := names[pt]; ours[name] && name != "cn" {
			d := slices.Clone(attrs[pt])
			slices.Sort(d)
			out[name] = pt + "|" + strings.Join(d, "|")
		}
	}
	return out
}

func hasCrypto(body []byte) bool {
	return strings.Contains(string(body), "\na=crypto:") || strings.HasPrefix(string(body), "a=crypto:")
}

// narrowed is active with only the codecs committed also has, and their
// rtpmap and fmtp: what diago's own next render would negotiate.
func narrowed(active, committed []byte) []byte {
	keep := codecNameSet(committed)
	pts, names := audioCodecs(active)
	session, sections := sdp.Split(active)
	for i, s := range sections {
		if s.Media() != "audio" {
			continue
		}
		fields := strings.Fields(s.Line)
		if len(fields) < 4 {
			break
		}
		drop := map[string]bool{}
		kept := fields[:3]
		for _, pt := range pts {
			if keep[names[pt]] {
				kept = append(kept, pt)
			} else {
				drop[pt] = true
			}
		}
		if len(kept) == 3 {
			break // nothing in common: leave it for the comparison to refuse
		}
		attrs := s.Attrs[:0:0]
		for _, a := range s.Attrs {
			if pt, ok := formatAttrPT(a); ok && drop[pt] {
				continue
			}
			attrs = append(attrs, a)
		}
		sections[i].Line, sections[i].Attrs = strings.Join(kept, " "), attrs
		break
	}
	return sdp.Join(session, sections)
}

func formatAttrPT(a string) (string, bool) {
	for _, p := range []string{"a=rtpmap:", "a=fmtp:"} {
		if rest, ok := strings.CutPrefix(a, p); ok {
			pt, _, _ := strings.Cut(rest, " ")
			return pt, true
		}
	}
	return "", false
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
	session, sections := sdp.Split(body)
	for i, l := range session {
		f := strings.Fields(l)
		if !strings.HasPrefix(l, "o=") || len(f) != 6 {
			continue
		}
		id, err1 := strconv.ParseUint(f[1], 10, 64)
		ver, err2 := strconv.ParseUint(f[2], 10, 64)
		if err1 != nil || err2 != nil {
			return body
		}
		if !o.originSet {
			// An answerer's diago took the offerer's session ID from
			// RemoteSDP; the call needs its own (RFC 4566 §5.2).
			if peer, ok := originID(o.committed); ok && peer == id {
				id = ntpNow()
				if id == peer {
					id++
				}
			}
			o.sessID, o.version, o.originSet = id, ver, true
		} else {
			o.version = max(o.version+1, ver)
		}
		f[1], f[2] = strconv.FormatUint(o.sessID, 10), strconv.FormatUint(o.version, 10)
		session[i] = strings.Join(f, " ")
		return sdp.Join(session, sections)
	}
	return body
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
		c.media.pending = &exchange{dialog: ds, cseq: cseq, dir: dir, kept: true, offeredDir: sdpDirection(wire), offeredCN: sdpCNPT(wire)}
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
	local, ok := settledDirection(offered, sdpDirection(answer))
	if !ok {
		d.recordMediaErr(c, fmt.Errorf("diago %q: re-INVITE CSeq %d answer %s exceeds the offered %s", d.name, cseq, sdpDirection(answer), offered))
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
	if err := remoteSDP(fork, audio); err != nil {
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

// originID is body's o= session ID.
func originID(body []byte) (uint64, bool) {
	session, _ := sdp.Split(body)
	for _, l := range session {
		if f := strings.Fields(l); strings.HasPrefix(l, "o=") && len(f) == 6 {
			id, err := strconv.ParseUint(f[1], 10, 64)
			return id, err == nil
		}
	}
	return 0, false
}

// ntpNow is the current NTP-format seconds, the session ID RFC 4566 §5.2
// suggests.
func ntpNow() uint64 { return uint64(time.Now().Unix()) + 2208988800 }
