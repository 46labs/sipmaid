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
	}

	if v := strings.TrimSpace(cfg.AdvertiseMedia); v != "" {
		ip, err := types.ParseAdvertiseMedia(v)
		if err != nil {
			return fmt.Errorf("diago %q: invalid advertise_media %q: %w", d.name, v, err)
		}
		d.advMediaIP = ip
	}

	return nil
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
