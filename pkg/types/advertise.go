package types

import (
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
		return "", 0, fmt.Errorf("empty host")
	}
	return host, port, nil
}

// ParseAdvertiseMedia parses a Participant.AdvertiseMedia value into the IP to
// advertise in SDP. Either family: the generator derives each line's addrtype
// from the address it is given, and the o= rewrite carries the addrtype with
// the address, so an IPv6 value produces IN IP6 on both lines.
func ParseAdvertiseMedia(v string) (net.IP, error) {
	if err := checkResolved(v); err != nil {
		return nil, err
	}
	ip := net.ParseIP(v)
	if ip == nil {
		return nil, fmt.Errorf("expected a bare IP address")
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
