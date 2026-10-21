package types

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// SplitAdvertiseSIP parses a Participant.AdvertiseSIP value into the host and
// port to advertise. Accepted forms: "host", "host:port", "[v6]", "[v6]:port",
// and a bare IPv6 literal (ambiguous with host:port, so it is read as a host).
// fallbackPort is returned when the value carries no port.
//
// Shared by the parser-time validator and the endpoint, so the two cannot
// drift on what the attribute accepts.
func SplitAdvertiseSIP(v string, fallbackPort int) (string, int, error) {
	v = strings.TrimSpace(v)
	if err := checkResolved(v); err != nil {
		return "", 0, err
	}

	host, port := v, fallbackPort
	if strings.Contains(v, ":") && net.ParseIP(v) == nil && !isBracketedIP(v) {
		h, portStr, err := net.SplitHostPort(v)
		if err != nil {
			return "", 0, err
		}
		p, err := strconv.Atoi(portStr)
		if err != nil {
			return "", 0, fmt.Errorf("non-numeric port %q", portStr)
		}
		if p < 1 || p > 65535 {
			return "", 0, fmt.Errorf("port %d out of range", p)
		}
		host, port = h, p
	}

	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if host == "" {
		return "", 0, errors.New("empty host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() {
			return "", 0, fmt.Errorf("wildcard address %q names no host to advertise", host)
		}
		return host, port, nil
	}
	if err := validHostname(host); err != nil {
		return "", 0, err
	}
	return host, port, nil
}

// ParseAdvertiseMedia parses a Participant.AdvertiseMedia value into the IP to
// advertise in SDP. Either family: the generator derives each line's addrtype
// from the address it is given, and the o= rewrite carries the addrtype with
// the address, so an IPv6 value produces IN IP6 on both lines.
func ParseAdvertiseMedia(v string) (net.IP, error) {
	v = strings.TrimSpace(v)
	if err := checkResolved(v); err != nil {
		return nil, err
	}
	ip := net.ParseIP(v)
	if ip == nil {
		return nil, errors.New("expected a bare IP address")
	}
	if ip.IsUnspecified() {
		return nil, fmt.Errorf("wildcard address %q names no host to advertise", v)
	}
	return ip, nil
}

// isBracketedIP reports whether v is a bracketed IPv6 literal with no port,
// which net.SplitHostPort rejects for the missing port.
func isBracketedIP(v string) bool {
	return strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") &&
		net.ParseIP(strings.Trim(v, "[]")) != nil
}

// checkResolved rejects a value that still carries a {var} placeholder.
// Variables.Resolve leaves an unknown key untouched, so a setup hook that
// never published the variable would otherwise put literal braces into Via,
// Contact, or an SDP address line.
func checkResolved(v string) error {
	if strings.ContainsAny(v, "{}") {
		return fmt.Errorf("unresolved variable placeholder %q — no setup variable supplied a value", v)
	}
	return nil
}

// validHostname checks that a non-IP advertised host is a hostname a peer can
// resolve, so a typo cannot reach the wire: the host goes into Via, Contact
// and From verbatim, and sipgo serializes it without inspection, which turns
// "!" into "Via: SIP/2.0/UDP !:5060".
func validHostname(host string) error {
	h := strings.TrimSuffix(host, ".") // a rooted FQDN is legal
	if h == "" || len(h) > 253 {
		return fmt.Errorf("%q is not a valid host", host)
	}
	// RFC 3261's SIP URI grammar has toplabel = ALPHA / ALPHA *( alphanum /
	// "-" ) alphanum: the top label starting with a letter is what separates
	// a hostname from an IPv4address. Without this, an all-numeric host that
	// net.ParseIP rejects — "0.0.0.0." with its trailing dot, or
	// "999.1.1.1" — would pass as a hostname and reach Via and Contact.
	labels := strings.Split(h, ".")
	if top := labels[len(labels)-1]; top == "" || !isAlpha(rune(top[0])) {
		return fmt.Errorf("%q is not a valid host: a hostname's last label must start with a letter, and this is not an IP address", host)
	}
	for _, label := range labels {
		if label == "" || len(label) > 63 {
			return fmt.Errorf("%q is not a valid host: empty or oversized label", host)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("%q is not a valid host: label %q starts or ends with a hyphen", host, label)
		}
		for _, r := range label {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
			default:
				return fmt.Errorf("%q is not a valid host: %q is not allowed in a hostname", host, string(r))
			}
		}
	}
	return nil
}

func isAlpha(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

// WellFormedPlaceholder reports whether v contains a {name} a setup variable
// could actually resolve. Validation runs before resolution and so defers on
// values that carry one; a value with stray braces ("{") resolves to nothing,
// so deferring on it would hand the author a start-time failure for something
// catchable up front.
func WellFormedPlaceholder(v string) bool {
	for {
		open := strings.Index(v, "{")
		if open < 0 {
			return false
		}
		rest := v[open+1:]
		close := strings.Index(rest, "}")
		if close > 0 && !strings.Contains(rest[:close], "{") {
			return true
		}
		v = rest
	}
}
