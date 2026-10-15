package endpoint

import (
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

// messageHeaders is a message's headers by name, for assertions. Repeated
// rows join in message order under the first spelling seen: a list header's
// with ", " (RFC 3261 §7.3.1), any other's with a newline. Compact names
// expand.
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
