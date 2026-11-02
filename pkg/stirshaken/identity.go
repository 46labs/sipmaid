package stirshaken

import (
	"errors"
	"fmt"
	"strings"
)

// IdentityHeader is the RFC 8224 §4 Identity SIP header value, broken
// into its compact-JWT token and the info/alg/ppt URI parameters.
type IdentityHeader struct {
	Token string // compact-JWT (header.payload.signature)
	Info  string // cert URL — `info=<URL>` parameter (RFC 8224 §4.1)
	Alg   string // signature algorithm, always "ES256" for STIR/SHAKEN
	Ppt   string // PASSporT extension, "shaken" for ATIS-1000074 profile
}

// EncodeIdentityHeader formats the Identity header per RFC 8224 §4.1.
// Wire form: <token>;info=<URL>;alg=ES256[;ppt=shaken]
//
// Note: the URL is enclosed in <angle brackets> per the RFC's ABNF.
func EncodeIdentityHeader(h IdentityHeader) (string, error) {
	if h.Token == "" {
		return "", errors.New("empty Identity token")
	}
	if h.Info == "" {
		return "", errors.New("missing info= parameter (cert URL required)")
	}
	alg := h.Alg
	if alg == "" {
		alg = "ES256"
	}
	out := fmt.Sprintf("%s;info=<%s>;alg=%s", h.Token, h.Info, alg)
	if h.Ppt != "" {
		out += ";ppt=" + h.Ppt
	}
	return out, nil
}

// DecodeIdentityHeader parses an Identity header value into its parts
// and validates the parameter contract:
//   - info= MUST be present and non-empty (RFC 8224 §4.1: cert URL is
//     mandatory; verifiers without it cannot fetch the signing cert)
//   - alg= MUST be ES256 if present (RFC 8224 §5.3.1; sipmaid does not
//     accept other algorithms even in tolerant decode mode)
//   - ppt= if present MUST be "shaken" (ATIS-1000074); any other value
//     indicates a PASSporT extension we do not implement and the
//     header is rejected rather than silently passed through.
//
// Whitespace and <angle bracket> wrapping on info= are tolerated.
func DecodeIdentityHeader(raw string) (IdentityHeader, error) {
	var h IdentityHeader
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return h, errors.New("empty Identity header")
	}

	// Split on the first semicolon — everything before is the token,
	// everything after is parameter list.
	semi := strings.IndexByte(raw, ';')
	if semi < 0 {
		return h, errors.New("identity header missing info= parameter (RFC 8224 §4.1)")
	}
	h.Token = strings.TrimSpace(raw[:semi])
	if h.Token == "" {
		return h, errors.New("identity header has empty JWT token")
	}

	for p := range strings.SplitSeq(raw[semi+1:], ";") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		eq := strings.IndexByte(p, '=')
		if eq < 0 {
			return h, fmt.Errorf("malformed Identity parameter %q (expected key=value)", p)
		}
		key := strings.ToLower(strings.TrimSpace(p[:eq]))
		val := strings.TrimSpace(p[eq+1:])
		// Strip <angle brackets> on info= URL per RFC 8224 §4.1.
		val = strings.TrimPrefix(strings.TrimSuffix(val, ">"), "<")
		switch key {
		case "info":
			h.Info = val
		case "alg":
			h.Alg = val
		case "ppt":
			h.Ppt = val
		}
	}

	if h.Info == "" {
		return h, errors.New("identity header missing info= parameter (RFC 8224 §4.1)")
	}
	if h.Alg != "" && h.Alg != "ES256" {
		return h, fmt.Errorf("identity alg=%q unsupported (RFC 8224 §5.3.1 mandates ES256)", h.Alg)
	}
	if h.Ppt != "" && h.Ppt != "shaken" {
		return h, fmt.Errorf("identity ppt=%q unsupported (only ATIS-1000074 \"shaken\" recognized)", h.Ppt)
	}
	return h, nil
}
