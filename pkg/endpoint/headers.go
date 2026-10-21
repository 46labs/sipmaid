package endpoint

import (
	"fmt"
	"slices"
	"strings"

	"github.com/emiago/sipgo/sip"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// compactHeaders maps every compact header name in the IANA SIP header
// registry to its full name.
var compactHeaders = map[string]string{
	"a": "Accept-Contact", "b": "Referred-By", "c": "Content-Type", "d": "Request-Disposition",
	"e": "Content-Encoding", "f": "From", "i": "Call-ID", "j": "Reject-Contact",
	"k": "Supported", "l": "Content-Length", "m": "Contact", "n": "Identity-Info",
	"o": "Event", "r": "Refer-To", "s": "Subject", "t": "To", "u": "Allow-Events",
	"v": "Via", "x": "Session-Expires", "y": "Identity",
}

// messageHeaders maps headers by full name. Repeated rows join under the
// first spelling: ", " for a list header (RFC 3261 §7.3.1), else a newline.
func messageHeaders(hs []sip.Header) map[string]string {
	out := make(map[string]string, len(hs))
	keys := make(map[string]string, len(hs))
	for _, h := range hs {
		name := h.Name()
		if full, ok := compactHeaders[strings.ToLower(name)]; ok {
			name = full
		}
		lower := strings.ToLower(name)
		if key, ok := keys[lower]; ok {
			out[key] += assertpkg.HeaderSeparator(key) + h.Value()
			continue
		}
		keys[lower] = name
		out[name] = h.Value()
	}
	return out
}

// headersAndBody is the headers and body of whichever of req and res is
// set, req first: an empty map and no body for neither.
func headersAndBody(req *sip.Request, res *sip.Response) (map[string]string, []byte) {
	switch {
	case req != nil:
		return messageHeaders(req.Headers()), req.Body()
	case res != nil:
		return messageHeaders(res.Headers()), res.Body()
	}
	return map[string]string{}, nil
}

// tagOf is the tag parameter of a From or To header, "" without one or
// without the header.
func tagOf(h sip.Header) string {
	var params sip.HeaderParams
	switch h := h.(type) {
	case *sip.FromHeader:
		if h == nil {
			return ""
		}
		params = h.Params
	case *sip.ToHeader:
		if h == nil {
			return ""
		}
		params = h.Params
	default:
		return ""
	}
	tag, _ := params.Get("tag")
	return tag
}

// peerIdentity reads the dialog identifiers a message carries: its tags,
// its Contact as the remote target, and its Record-Route set in header
// order (RFC 3261 §12.1.1; a UAC reverses it, §12.1.2).
func peerIdentity(m interface {
	From() *sip.FromHeader
	To() *sip.ToHeader
	Contact() *sip.ContactHeader
	GetHeaders(string) []sip.Header
}) (fromTag, toTag, remoteURI string, routeSet []string) {
	fromTag, toTag = tagOf(m.From()), tagOf(m.To())
	if contact := m.Contact(); contact != nil {
		remoteURI = contact.Address.String()
	}
	for _, h := range m.GetHeaders("Record-Route") {
		if rr, ok := h.(*sip.RecordRouteHeader); ok {
			routeSet = append(routeSet, rr.Address.String())
		}
	}
	return fromTag, toTag, remoteURI, routeSet
}

// headerParams splits a header value into its first token and its
// ;-parameters, each trimmed; false for an empty token.
func headerParams(value string) (string, map[string]string, bool) {
	first, rest, _ := strings.Cut(value, ";")
	first = strings.TrimSpace(first)
	if first == "" {
		return "", nil, false
	}
	params := map[string]string{}
	for p := range strings.SplitSeq(rest, ";") {
		if k, v, ok := strings.Cut(strings.TrimSpace(p), "="); ok {
			params[k] = strings.TrimSpace(v)
		}
	}
	return first, params, true
}

// trySend sends v on ch without blocking; false when the buffer is full.
func trySend[T any](ch chan<- T, v T) bool {
	select {
	case ch <- v:
		return true
	default:
		return false
	}
}

// LogHeaders keeps each inbound message's headers and Request-URI in the
// message log, for @assert.every.
func (d *Diago) LogHeaders(on bool) { d.logHeaders.Store(on) }

// outboundLog is a sent message's log entry.
func outboundLog(m sip.Message) LoggedMessage {
	e := LoggedMessage{Direction: "outbound"}
	switch m := m.(type) {
	case *sip.Request:
		e.Method = string(m.Method)
	case *sip.Response:
		e.Status = m.StatusCode
	}
	return e
}

// inboundLog is a received message's log entry.
func (d *Diago) inboundLog(m sip.Message) LoggedMessage {
	e := LoggedMessage{Direction: "inbound"}
	if cseq := m.CSeq(); cseq != nil {
		e.CSeq = fmt.Sprintf("%d %s", cseq.SeqNo, cseq.MethodName)
	}
	keep := d.logHeaders.Load()
	switch m := m.(type) {
	case *sip.Request:
		e.Method = string(m.Method)
		if keep {
			e.RequestURI, e.Headers = m.Recipient.String(), messageHeaders(m.Headers())
		}
	case *sip.Response:
		e.Status = m.StatusCode
		if keep {
			e.Headers = messageHeaders(m.Headers())
		}
	}
	return e
}

// msgCallID returns the Call-ID of a SIP request or response, or "".
func msgCallID(m interface{ CallID() *sip.CallIDHeader }) string {
	if c := m.CallID(); c != nil {
		return c.Value()
	}
	return ""
}

// partyURI parses a dialog party's recorded URI.
func partyURI(p dialog.FromIdentity) (sip.Uri, error) {
	var u sip.Uri
	err := sip.ParseUri(p.URI, &u)
	return u, err
}

// cseqNo returns a message's CSeq number, 0 without one.
func cseqNo(m interface{ CSeq() *sip.CSeqHeader }) uint32 {
	if h := m.CSeq(); h != nil {
		return h.SeqNo
	}
	return 0
}

// defaultAdvertiseMethods is the Allow header value when
// Participant.AdvertiseMethods is unset.
var defaultAdvertiseMethods = []string{
	"INVITE", "ACK", "BYE", "CANCEL", "OPTIONS",
	"REFER", "NOTIFY",
	"PRACK", "UPDATE",
}

// allowHeaderValue renders the Allow header value (RFC 3261 §20.5)
// from a participant's configured AdvertiseMethods. Empty config
// falls back to defaultAdvertiseMethods so endpoints announce the
// full method set without per-participant boilerplate.
func allowHeaderValue(methods []string) string {
	if len(methods) == 0 {
		methods = defaultAdvertiseMethods
	}
	return strings.Join(methods, ", ")
}

// supportedHeaderValue renders the Supported header value (RFC 3261
// §20.37) from a participant's configured SupportedOptionTags plus
// implicit tags from other Participant fields (100rel when
// Reliable100rel=true). Returns "" — header omitted
// entirely — when no tags are advertised, so non-transfer /
// non-rel1xx scenarios remain wire-clean.
func supportedHeaderValue(p *types.Participant) string {
	if p == nil {
		return ""
	}
	tags := append([]string(nil), p.SupportedOptionTags...)
	if p.Reliable100rel {
		// Avoid double-add if the caller already listed it.
		if !slices.Contains(tags, "100rel") {
			tags = append(tags, "100rel")
		}
	}
	if len(tags) == 0 {
		return ""
	}
	return strings.Join(tags, ", ")
}

// contactURIParams returns the URI parameters for this endpoint's Contact.
// RFC 7118 §5.2 puts transport=ws in the Contact for both ws and wss.
func (d *Diago) contactURIParams() sip.HeaderParams {
	if !d.isWebSocket() {
		return nil
	}
	params := sip.NewParams()
	params.Add("transport", "ws")
	return params
}

// contact is this endpoint's Contact header: its name at its advertised
// address.
func (d *Diago) contact() *sip.ContactHeader {
	return &sip.ContactHeader{Address: sip.Uri{
		Scheme:    "sip",
		User:      strings.ToLower(d.name),
		Host:      d.advHost,
		Port:      d.advPort,
		UriParams: d.contactURIParams(),
	}}
}

// capabilityHeaders advertises on m the methods this UA accepts (Allow, RFC
// 3261 §20.5) and its option tags (Supported, §20.37), per participant
// through advertise_methods and supported_option_tags.
func (d *Diago) capabilityHeaders(m sip.Message) {
	if hv := allowHeaderValue(d.cfg.AdvertiseMethods); hv != "" {
		m.AppendHeader(sip.NewHeader("Allow", hv))
	}
	if hv := supportedHeaderValue(&d.cfg); hv != "" {
		m.AppendHeader(sip.NewHeader("Supported", hv))
	}
}
