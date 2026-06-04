package capture

import (
	"fmt"
	"net"
	"strconv"
)

// ParseHostPort parses a "host:port" string (as returned by sipgo's
// Message.Source / Message.Destination) into an IPv4 address and port.
// Returns ErrIPv6Unsupported when the host is an IPv6 literal; returns
// a wrapped error when the host is a hostname rather than an IP literal
// — capture refuses to resolve hostnames so a misconfigured test
// surfaces as an explicit failure rather than a silent DNS lookup.
func ParseHostPort(s string) (net.IP, uint16, error) {
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return nil, 0, fmt.Errorf("capture: split %q: %w", s, err)
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, 0, fmt.Errorf("capture: port %q: %w", portStr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return nil, 0, fmt.Errorf("capture: host %q is not an IP literal", host)
	}
	if ip.To4() == nil {
		return nil, 0, fmt.Errorf("capture: host %q: %w", host, ErrIPv6Unsupported)
	}
	return ip.To4(), uint16(port), nil
}
