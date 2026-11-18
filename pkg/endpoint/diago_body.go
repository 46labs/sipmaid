package endpoint

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo/sip"
	"github.com/pion/srtp/v3"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/sipmime"
	"github.com/46labs/sipmaid/pkg/types"
)

// sentOffer is the local SDP, and the INVITE that owned it, before an
// INVITE offered.
type sentOffer struct {
	before      []byte
	beforeOwner inboundReq
}

// sentOfferKey identifies an INVITE's offer: Call-ID, CSeq and the To-tag,
// which tells forked branches (one Call-ID and CSeq counter) apart.
func sentOfferKey(req *sip.Request) inboundReq {
	return inboundReq{callID: msgCallID(req), cseq: cseqNo(req), dialog: tagOf(req.To())}
}

// settleOfferSDP keeps req's offer on a final that completed its
// offer/answer, else rolls the local SDP back if that offer still owns it.
// An unanswered 2xx to an initial INVITE waits: another fork may answer.
func (c *call) settleOfferSDP(req *sip.Request, status int, completed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := sentOfferKey(req)
	o, ok := c.sentOffers[key]
	if !ok {
		return
	}
	success := status >= 200 && status < 300
	if success && !completed && key.dialog == "" {
		return
	}
	delete(c.sentOffers, key)
	if success && completed {
		return
	}
	if c.localOwner == key {
		c.localNegotiatedSDP, c.localOwner = o.before, o.beforeOwner
	}
	// Later offers that would fall back to this one fall back further.
	for k, other := range c.sentOffers {
		if other.beforeOwner == key {
			other.before, other.beforeOwner = o.before, o.beforeOwner
			c.sentOffers[k] = other
		}
	}
}

// hasSDPShape returns true when body starts with an SDP v-line
// (`v=0\r\n` or `v=0\n`). Cheaper than a full parse and sufficient
// for latching the sticky-SDP fields.
func hasSDPShape(body []byte) bool {
	return len(body) >= 4 &&
		body[0] == 'v' && body[1] == '=' && body[2] == '0' &&
		(body[3] == '\r' || body[3] == '\n')
}

// resolveBodyContent returns the body content from a BodyConfig, loading from
// file if Content is empty and File is set.
// bodyParts returns a step's multipart construction, or nil.
func bodyParts(step types.Step) []types.BodyPart {
	if step.StructuredBody == nil {
		return nil
	}
	return step.StructuredBody.Parts
}

// hasGeneratedPart reports whether a multipart construction includes the
// part filled with the endpoint's runtime SDP.
func hasGeneratedPart(parts []types.BodyPart) bool {
	for _, p := range parts {
		if p.Generated {
			return true
		}
	}
	return false
}

// contentTypeValue renders an optional Content-Type header, empty when absent.
func contentTypeValue(h *sip.ContentTypeHeader) string {
	if h == nil {
		return ""
	}
	return h.Value()
}

// sdpFromBody returns the SDP a message body carries, descending into a
// multipart body's single application/sdp part. The shape check still
// applies afterwards, so a bodyless-typed payload cannot be read as an
// offer just because it arrived without a Content-Type.
func sdpFromBody(contentType string, body []byte) []byte {
	part := sipmime.SDPFromBody(contentType, body)
	if !hasSDPShape(part) {
		return nil
	}
	return part
}

// sdpFromMessage is sdpFromBody against a sipgo message's Content-Type.
func sdpFromMessage(ct *sip.ContentTypeHeader, body []byte) []byte {
	return sdpFromBody(contentTypeValue(ct), body)
}

// buildMultipartBody assembles a step's parts, filling the generated
// part from generatedSDP.
func buildMultipartBody(parts []types.BodyPart, generatedSDP []byte) ([]byte, string, error) {
	out := make([]sipmime.Part, 0, len(parts))
	for _, p := range parts {
		mp := sipmime.Part{
			ContentType: p.ContentType,
			CID:         p.CID,
			Disposition: p.Disposition,
		}
		switch {
		case p.Generated:
			if len(generatedSDP) == 0 {
				return nil, "", fmt.Errorf("body part %q is marked generated but no SDP was produced for this step", p.ContentType)
			}
			mp.Content = generatedSDP
		case p.File != "":
			data, err := os.ReadFile(p.File)
			if err != nil {
				return nil, "", fmt.Errorf("read body part file %s: %w", p.File, err)
			}
			mp.Content = data
		default:
			mp.Content = []byte(p.Content)
		}
		out = append(out, mp)
	}
	return sipmime.Assemble(out)
}

func resolveBodyContent(sb *types.BodyConfig) (string, error) {
	if sb == nil {
		return "", nil
	}
	if sb.Content != "" {
		return sb.Content, nil
	}
	if sb.File != "" {
		data, err := os.ReadFile(sb.File)
		if err != nil {
			return "", fmt.Errorf("read body file %s: %w", sb.File, err)
		}
		return string(data), nil
	}
	return "", nil
}

// applyStepPayload applies custom headers and structured body from a step to
// a SIP message. It deduplicates the logic shared between sendRequest and
// sendResponse.
//
// NOTE: SDP overrides (step.SDP) are NOT applied here. They are applied at
// the SDP generation site in sendRequest/sendResponse, where we KNOW the body
// is SDP because we just generated it. This avoids content-sniffing bugs where
// any body starting with "v=" would be incorrectly rewritten.
//
// Content-Type uses replaceHeader (upsert) because diago has already attached
// a default Content-Type for INVITE bodies; appending again produces a
// duplicate header that strict parsers (FreeSWITCH) reject as 400.
func applyStepPayload(step types.Step, generatedSDP []byte, m headerMessage) error {
	replaceHeader := func(name, val string) {
		m.RemoveHeader(name)
		m.AppendHeader(sip.NewHeader(name, val))
	}
	// Apply custom headers (skip pseudo-headers), one row per value. A
	// header the endpoint set is replaced once; another spelling adds rows.
	defaults := map[string]bool{}
	for _, h := range m.Headers() {
		defaults[strings.ToLower(fullHeader(h.Name()))] = true
	}
	for name, value := range step.Headers {
		if types.IsPseudoHeader(name) {
			continue
		}
		rows := strings.Split(value, types.HeaderRowSep)
		if key := strings.ToLower(fullHeader(name)); defaults[key] && replaceDefault(m, fullHeader(name), rows) {
			delete(defaults, key)
			continue
		}
		for _, row := range rows {
			m.AppendHeader(sip.NewHeader(name, row))
		}
	}

	// Multipart construction replaces the whole body, so it takes
	// precedence over the flat forms (validate rejects both together).
	if parts := bodyParts(step); len(parts) > 0 {
		body, contentType, err := buildMultipartBody(parts, generatedSDP)
		if err != nil {
			return err
		}
		m.SetBody(body)
		replaceHeader("Content-Type", contentType)
		return nil
	}

	// Apply plain body from step if present.

	// Apply structured body (file or inline).
	if step.StructuredBody != nil {
		content, err := resolveBodyContent(step.StructuredBody)
		if err != nil {
			return err
		}
		if content != "" {
			m.SetBody([]byte(content))
			if step.StructuredBody.ContentType != "" {
				replaceHeader("Content-Type", step.StructuredBody.ContentType)
			}
		}
	}

	return nil
}

// headerMessage is a request or response a step's headers are written to.
type headerMessage interface {
	sip.Message
	Headers() []sip.Header
	GetHeader(string) sip.Header
	RemoveHeader(string) bool
}

// stateHeaders are the headers the endpoint keeps dialog state from: a
// step's adds a row, so the state matches what the peer reads first.
var stateHeaders = map[string]bool{
	"call-id": true, "cseq": true, "from": true, "to": true, "rseq": true, "rack": true,
}

// fullHeader is a header name with a compact form expanded.
func fullHeader(name string) string {
	if full, ok := compactHeaders[strings.ToLower(name)]; ok {
		return full
	}
	return name
}

// replaceDefault puts the rows of the full header name, typed as sipgo
// reads them, in place of the endpoint's. It does not for a list header
// (RFC 3261 §7.3.1), dialog state, or a row sipgo cannot parse, beside
// which it would add its own default.
func replaceDefault(m headerMessage, name string, rows []string) bool {
	if assertpkg.IsListHeader(name) || stateHeaders[strings.ToLower(name)] {
		return false
	}
	parser := sip.HeadersParser(sip.DefaultHeadersParser())
	typed := make([]sip.Header, 0, len(rows))
	for _, row := range rows {
		hs, err := parser.ParseHeader(nil, []byte(name+": "+row))
		if err != nil || len(hs) != 1 {
			return false
		}
		typed = append(typed, hs[0])
	}
	for h := m.GetHeader(name); h != nil; h = m.GetHeader(name) {
		m.RemoveHeader(h.Name())
	}
	for _, h := range typed {
		m.AppendHeader(h)
	}
	return true
}

// generatedSent reports whether applyStepPayload leaves the generated SDP on
// the message: in a multipart step's generated part, or as the body of a step
// whose own body is absent or empty.
func generatedSent(step types.Step) bool {
	if parts := bodyParts(step); len(parts) > 0 {
		return hasGeneratedPart(parts)
	}
	if step.StructuredBody == nil {
		return true
	}
	content, err := resolveBodyContent(step.StructuredBody)

	return err == nil && content == ""
}

// applySDP applies a step's @sdp edits to the audio section of a rendered
// description: the direction, the suite of its a=crypto lines (key material
// kept; none added without one), a=rtcp-mux, and the codecs kept.
func applySDP(body []byte, cfg *types.SDPConfig) []byte {
	if cfg == nil {
		return body
	}
	return sdp.EditAudio(body, func(s *sdp.Section) {
		if cfg.Direction != "" {
			s.SetDirection(cfg.Direction)
		}
		if cfg.Crypto != "" {
			s.EditCryptos(func(c *sdp.Crypto) { c.Suite = cfg.Crypto })
		}
		if cfg.RTCPMux != nil {
			s.Attrs = slices.DeleteFunc(s.Attrs, func(a string) bool { return a == "a=rtcp-mux" })
			if *cfg.RTCPMux {
				s.Attrs = append(s.Attrs, "a=rtcp-mux")
			}
		}
		if len(cfg.Codecs) > 0 {
			s.Keep(func(f sdp.Format) bool { return slices.ContainsFunc(cfg.Codecs, f.Is) })
		}
		if cfg.Ptime > 0 {
			s.SetPtime(cfg.Ptime)
		}
	})
}

// sdesProfile is the protection profile of the participant's SDES suite
// (srtp_crypto), AES_CM_128_HMAC_SHA1_80 without one pion can run.
func (d *Diago) sdesProfile() srtp.ProtectionProfile {
	if s := sdp.Suites[d.cfg.SRTPCrypto]; s.Profile != 0 {
		return s.Profile
	}
	return srtp.ProtectionProfileAes128CmHmacSha1_80
}

// remoteSDP applies a remote audio description to sess. diago maps only
// static types 0 and 8 and matches names by case, so static G.722 gets its
// a=rtpmap in diago's spelling, once: diago takes every mapping as a codec.
func remoteSDP(sess *media.MediaSession, audio []byte) error {
	for _, f := range sdp.Formats(audio) {
		if f.PT == codecAudioG722.PayloadType && f.Is(codecAudioG722.Name) {
			session, sections := sdp.Split(audio)
			session = slices.DeleteFunc(session, func(l string) bool { return strings.HasPrefix(l, "a=rtpmap:9 ") })
			f.Name = codecAudioG722.Name
			audio = sdp.EditAudio(sdp.Join(session, sections), func(s *sdp.Section) { s.SetFormat(f) })
		}
	}
	return sess.RemoteSDP(sdesKeysForDiago(audio))
}

// noCommonCodec says which codecs an offer's first audio section carries
// when none is one of sess's, "" when one is: the same name, clock rate and
// channels, on the same type or both dynamic. telephone-event and CN carry
// no audio, so alone they answer nothing (RFC 3264 §6.1).
func noCommonCodec(sess *media.MediaSession, offer []byte) string {
	if sess == nil {
		return ""
	}
	audio := func(name string) bool {
		n := strings.ToLower(name)
		return n != "" && n != "telephone-event" && n != "cn"
	}
	var ours []media.Codec
	var names []string
	for _, c := range sess.Codecs {
		if audio(c.Name) && !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, c.Name) }) {
			names = append(names, c.Name)
		}
		if audio(c.Name) {
			ours = append(ours, c)
		}
	}
	var offered []string
	for _, f := range sdp.Formats(offer) {
		// Matched as the session will take it, the offer's dynamic types
		// adopted (adoptOfferPayloadTypes).
		if slices.ContainsFunc(ours, func(c media.Codec) bool { return formatIs(f, c) }) {
			return ""
		}
		if codecName(f) != "" {
			offered = append(offered, f.Name)
		}
	}
	if len(offered) == 0 {
		return "" // no audio to judge
	}
	return fmt.Sprintf("the offer carries %s, none of this participant's codecs (%s)",
		strings.Join(offered, ", "), strings.Join(names, ", "))
}

// withRTCPMux adds a=rtcp-mux for rtcp_mux=true to an offer, or to an answer
// whose offer's audio section carries it (RFC 5761 §5.1.1).
func (d *Diago) withRTCPMux(body []byte, role SDPRole, offer []byte) []byte {
	if !d.cfg.RTCPMux {
		return body
	}
	if role == SDPRoleAnswer && !sdp.Has(offer, "a=rtcp-mux") {
		return body
	}
	return applySDP(body, &types.SDPConfig{RTCPMux: new(true)})
}

// localEdits is what sipmaid adds to diago's render of a description: the
// advertised origin, rtcp-mux and CN. offer is the offer an answer replies to.
func (d *Diago) localEdits(body []byte, role SDPRole, offer []byte) []byte {
	return d.withCN(d.withRTCPMux(d.advertiseSDPOrigin(body), role, offer), role, offer)
}

// buildLocalSDP renders the call's description for the wire: diago's local
// SDP with the advertised origin, the step's `@sdp` edits, the WebRTC
// attributes and video section of a WebRTC leg, and in an answer the
// offer's other sections declined.
func (d *Diago) buildLocalSDP(c *call, step types.Step, role SDPRole, ds *dialog.State) ([]byte, error) {
	body, _, err := d.buildLocalSDPFor(c, step, role, ds, nil, 0, dialog.RoleUAS)
	return body, err
}

// buildLocalSDPFor is buildLocalSDP whose answer comes from the exchange
// (xds, xcseq, xdir) when open; fromFork reports that. Edits other than a
// codec narrowing drop the exchange and answer from the running session.
func (d *Diago) buildLocalSDPFor(c *call, step types.Step, role SDPRole, ds, xds *dialog.State, xcseq uint32, xdir dialog.Role) (body []byte, fromFork bool, err error) {
	var mid string
	var offer []byte
	var extra []sdp.Section
	var kept bool
	var rendered uint64
	var asked string
	if step.SDP != nil {
		asked = step.SDP.Direction
	}
	local := func(b []byte) []byte { return d.localEdits(b, role, offer) }
	// A fork branch with no offer of its own answers its INVITE's, not
	// what a sibling branch received since (RFC 3261 §12, RFC 3264 §8).
	var parent *dialog.State
	if ds != nil && ds.ForkParent != "" && ds.ForkParent != ds.Name {
		parent = c.dialogs.Get(ds.ForkParent)
	}
	generate := func(useFork bool) bool {
		return c.media.do(func() {
			fromFork = false
			if role == SDPRoleAnswer {
				var ok bool
				if offer, ok = c.media.inbound[ds]; !ok {
					if offer, ok = c.media.invited[parent]; parent == nil || !ok {
						offer = c.media.inbound[nil]
					}
				}
				_, mid, extra = sdp.AudioOnly(offer)
			}
			if useFork && role == SDPRoleAnswer && xds != nil {
				body, fromFork = answerExchange(c, xds, xcseq, xdir, asked)
				kept = fromFork && c.media.pending.kept
			}
			if !fromFork {
				v := c.media.load()
				if d.keepingKey(c, v) {
					// LocalSDP would re-key the running session.
					dir := c.media.wishDir(ds)
					if role == SDPRoleAnswer {
						audio, _, _ := sdp.AudioOnly(offer)
						dir = c.media.replyDir(ds, sdp.Direction(audio))
					}
					body = c.media.keptRender(dir)
				} else {
					body = renderSDP(v.sess)
					c.media.renders++
					rendered = c.media.renders
					// An offer that reached no media (an early UPDATE's) is
					// still answered within it (RFC 3264 §6.1).
					if role == SDPRoleAnswer {
						audio, _, _ := sdp.AudioOnly(offer)
						if allowed := answerDirection(sdp.Direction(audio)); !within(sdp.Direction(body), allowed) {
							body = applySDP(body, &types.SDPConfig{Direction: meet(sdp.Direction(body), allowed)})
						}
					}
				}
			}
		})
	}
	if !generate(true) {
		return nil, false, fmt.Errorf("diago %q: %w", d.name, errMediaStopped)
	}
	body = local(body)
	if step.SDP != nil {
		edited := applySDP(body, step.SDP)
		// A kept exchange settles direction, unless it would widen the
		// running session's, which only a fork resets; other edits change
		// media.
		changed := !sameAudio(body, edited)
		if kept {
			var base string
			c.media.do(func() { base = c.media.sessionDir() })
			changed = !sameMedia(edited, body, body, d.cfg.RTCPMux) || !within(sdp.Direction(edited), base)
		}
		if fromFork && changed {
			// A codec narrowing re-negotiates the fork; any other edit
			// leaves the answer signaling only, from the running session.
			if d.narrowExchange(c, xds, xcseq, xdir, edited) && generate(true) && fromFork {
				body = local(body)
				edited = applySDP(body, step.SDP)
			}
			if !fromFork || !sameAudio(body, edited) {
				d.dropExchange(c, xds, xcseq, xdir)
				if !generate(false) {
					return nil, false, fmt.Errorf("diago %q: %w", d.name, errMediaStopped)
				}
				edited = applySDP(local(body), step.SDP)
			}
		}
		body = edited
	}
	body, err = d.decorateWebRTC(c, body, role == SDPRoleOffer, mid)
	if err != nil {
		return nil, false, err
	}
	c.media.do(func() {
		// The description as sent, edits included, is what the call holds:
		// a kept key renders from it, and a commit settles its direction.
		if rendered != 0 && rendered == c.media.renders {
			c.media.active = body
		}
		if x := c.media.pending; fromFork && x.answering(xds, xcseq, xdir) {
			if x.kept {
				x.answerDir, x.answerCN = sdp.Direction(body), sdpCNPT(body)
			} else {
				x.forkRender = body
			}
		}
	})
	// An offer whose audio is declined is answered with port 0 (RFC 3264 §6).
	if offered, ok := sdp.DeclinedAudio(offer); ok && role == SDPRoleAnswer {
		body = sdp.DeclineAudio(body, offered)
	}
	return sdp.Merge(body, sdp.Declined(extra)), fromFork, nil
}

// noteInboundSDP records a received description for the next answer on its
// dialog, so a re-INVITE or UPDATE answer declines what that offer carried;
// invite marks an initial INVITE's, which the dialog's fork branches answer.
func (d *Diago) noteInboundSDP(c *call, ds *dialog.State, body []byte, invite bool) {
	if len(body) == 0 {
		return
	}
	c.media.do(func() {
		if c.media.inbound == nil {
			c.media.inbound, c.media.invited = make(map[*dialog.State][]byte), make(map[*dialog.State][]byte)
		}
		c.media.inbound[ds] = body
		c.media.inbound[nil] = body
		if invite {
			c.media.invited[ds] = body
		}
	})
}

// applyRemoteSDP hands the audio section of the peer's SDP to the call's
// media session (see package sdp). On success the peer's telephone-event
// type goes in before anything can start RTP and, when startLeg is set and
// the call has a WebRTC leg, connectivity checks begin (controlling when
// this endpoint offered). On failure a WebRTC leg is failed; the media
// session is left as diago set it, which the callers explain.
func (d *Diago) applyRemoteSDP(c *call, body []byte, startLeg, controlling bool) error {
	audio, _, _ := sdp.AudioOnly(body)
	var err error
	if !c.media.do(func() {
		sess := c.media.load().sess
		apply := remoteSDP
		if !controlling {
			// This side answers: on the offer's payload types.
			apply = answerRemoteSDP
		}
		if err = apply(sess, audio); err == nil {
			addPeerTelephoneEvent(sess, audio)
			c.wire.follow(audio)
			c.media.committed = audio
			c.media.setSessionDir(answerDirection(sdp.Direction(audio)))
		}
	}) {
		err = errMediaStopped
	}
	if err != nil {
		if c.webrtc != nil {
			c.webrtc.fail(err)
		}
		return err
	}
	if startLeg {
		d.startWebRTC(c, body, controlling)
	}
	return nil
}
