package endpoint

import (
	"fmt"
	"strings"

	"github.com/emiago/sipgo/sip"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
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

// LogHeaders keeps each inbound message's headers and Request-URI in the
// message log, for @assert.every.
func (d *Diago) LogHeaders(on bool) { d.logHeaders.Store(on) }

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
