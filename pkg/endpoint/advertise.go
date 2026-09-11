package endpoint

import (
	"bytes"
	"fmt"
	"net"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

// resolveAdvertised computes the addresses this endpoint puts on the wire from
// the participant's advertise_sip / advertise_media attributes, defaulting to
// the bind address it was given. Called once from Start, before any site reads
// advHost / advPort / advMediaIP.
//
// bindHost and bindPort are the already-split halves of cfg.Bind.
func (d *Diago) resolveAdvertised(cfg types.Participant, bindHost string, bindPort int) error {
	d.advHost = bindHost
	d.advPort = bindPort
	d.advMediaIP = net.ParseIP(bindHost)

	if v := strings.TrimSpace(cfg.AdvertiseSIP); v != "" {
		host, port, err := types.SplitAdvertiseSIP(v, bindPort)
		if err != nil {
			return fmt.Errorf("diago %q: invalid advertise_sip %q: %w", d.name, v, err)
		}
		d.advHost = host
		d.advPort = port
	} else if isUnspecifiedHost(bindHost) {
		// A wildcard bind reaches every interface but names none, so there is
		// nothing to advertise: the peer would be told to reach us at 0.0.0.0.
		// Fail here rather than emit an unroutable Via, Contact and c=.
		return fmt.Errorf("diago %q: bind %q is a wildcard address, which cannot be advertised — set advertise_sip (and advertise_media) to the address peers reach this endpoint on", d.name, cfg.Bind)
	}

	if v := strings.TrimSpace(cfg.AdvertiseMedia); v != "" {
		ip, err := types.ParseAdvertiseMedia(v)
		if err != nil {
			return fmt.Errorf("diago %q: invalid advertise_media %q: %w", d.name, v, err)
		}
		d.advMediaIP = ip
		return nil
	}

	// No advertise_media: the bind host normally serves, but a wildcard is no
	// more usable in an SDP connection line than in a Contact. Fall back to
	// the advertised SIP host when that is an address; a hostname cannot go
	// in c=, so the scenario has to say which IP carries media.
	if d.advMediaIP != nil && !d.advMediaIP.IsUnspecified() {
		return nil
	}
	if ip := net.ParseIP(d.advHost); ip != nil && !ip.IsUnspecified() {
		d.advMediaIP = ip
		return nil
	}
	if isUnspecifiedHost(bindHost) {
		return fmt.Errorf("diago %q: bind %q is a wildcard address and advertise_sip %q is not an IP, so there is no address for the SDP connection line — set advertise_media", d.name, cfg.Bind, d.advHost)
	}
	return nil
}

// isUnspecifiedHost reports whether host names every interface rather than one
// address: "0.0.0.0", "::", or an empty host (":5060").
func isUnspecifiedHost(host string) bool {
	if strings.TrimSpace(host) == "" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsUnspecified()
}

// advertiseSDPOrigin rewrites the SDP o= line to the advertised media IP.
// diago's MediaSession.ExternalIP covers the c= line only, leaving o= with the
// socket's bind address.
//
// The addrtype token is rewritten with the address: diago derives it per line
// from the address it was given (media_session.go sdpIP), so replacing the
// address alone on an IPv6-bound endpoint that advertises IPv4 emits
// "o=... IN IP6 203.0.113.9" — a family that contradicts its own address.
//
// A no-op when the endpoint advertises its bind address (the common case), or
// when the body has no o= line.
func (d *Diago) advertiseSDPOrigin(body []byte) []byte {
	if len(body) == 0 || d.advMediaIP == nil || d.advMediaIP.Equal(d.mediaIP) {
		return body
	}
	adv := d.advMediaIP.String()

	lines := bytes.Split(body, []byte("\n"))
	for i, ln := range lines {
		if !bytes.HasPrefix(ln, []byte("o=")) {
			continue
		}
		// o=<username> <sess-id> <sess-version> <nettype> <addrtype> <addr>
		cr := bytes.HasSuffix(ln, []byte("\r"))
		fields := bytes.Fields(ln)
		if len(fields) != 6 {
			continue
		}
		fields[4] = []byte(sdpAddrType(d.advMediaIP))
		fields[5] = []byte(adv)
		rebuilt := bytes.Join(fields, []byte(" "))
		if cr {
			rebuilt = append(rebuilt, '\r')
		}
		lines[i] = rebuilt
		break
	}
	return bytes.Join(lines, []byte("\n"))
}

// sdpAddrType returns the SDP addrtype token for ip, matching how diago
// derives it (media/media_session.go sdpIP).
func sdpAddrType(ip net.IP) string {
	if ip.To4() == nil {
		return "IP6"
	}
	return "IP4"
}
