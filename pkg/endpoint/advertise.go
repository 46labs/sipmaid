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

	if v := cfg.AdvertiseSIP; v != "" {
		host, port, err := types.SplitAdvertiseSIP(v, bindPort)
		if err != nil {
			return fmt.Errorf("diago %q: invalid advertise_sip %q: %w", d.name, v, err)
		}
		d.advHost = host
		d.advPort = port
	}

	// The SIP half first, and unconditionally: a wildcard bind reaches every
	// interface but names none, so with nothing advertised the peer would be
	// told to reach this endpoint at 0.0.0.0 (or at an empty host, for a bind
	// written ":5060"). Refuse regardless of what media advertises.
	if isUnspecifiedHost(d.advHost) {
		return fmt.Errorf("diago %q: bind %q is a wildcard address, which cannot be advertised — set advertise_sip (and advertise_media) to the address peers reach this endpoint on", d.name, cfg.Bind)
	}

	// Then the media half.
	if v := cfg.AdvertiseMedia; v != "" {
		ip, err := types.ParseAdvertiseMedia(v)
		if err != nil {
			return fmt.Errorf("diago %q: invalid advertise_media %q: %w", d.name, v, err)
		}
		d.advMediaIP = ip
		return nil
	}

	// No advertise_media: media follows the advertised SIP address. An
	// endpoint that says peers reach its signaling at a public address is
	// behind NAT for media too, and defaulting c= to the bind address there
	// puts a private address in the SDP while Contact says public — RTP goes
	// nowhere and the run reads as a DUT media fault. advertise_media splits
	// them on purpose.
	if ip := net.ParseIP(d.advHost); ip != nil {
		d.advMediaIP = ip
		return nil
	}

	// advertise_sip is a hostname, so there is no advertised address for
	// media to follow. Leaving it on the bind host is the same silent failure
	// the rule above exists to prevent — signaling at the name, media at the
	// private address — so say so instead. A name that does resolve to the
	// bind address is expressible as advertise_media=<bind ip>.
	if cfg.AdvertiseSIP != "" {
		return fmt.Errorf("diago %q: advertise_sip %q is a hostname, so media would stay on the bind address while signaling advertises the name — set advertise_media to the address peers send RTP to", d.name, d.advHost)
	}

	// Nothing was advertised and the bind host is a name, so there is no
	// address to put in c= either. Left as it always was: the media session
	// reports it when Start builds it.
	d.advMediaIP = net.ParseIP(bindHost)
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

// bindMediaIP returns the IP the RTP socket binds for a given bind host. An
// empty host is the wildcard, the same as "0.0.0.0": diago rejects a nil local
// address, so the two spellings must resolve to the same thing. A hostname
// yields nil, as before.
func bindMediaIP(host string) net.IP {
	if ip := net.ParseIP(host); ip != nil {
		return ip
	}
	if strings.TrimSpace(host) == "" {
		return net.IPv4zero
	}
	return nil
}
