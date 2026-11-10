package endpoint

import (
	"net"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/validate"
)

// TestAdvertiseValidateStartAgreement pins the property the two checks exist
// to uphold together: whatever validate rejects, Start rejects, and whatever
// validate accepts, Start accepts. A scenario must never pass validation and
// then die at bind time, and validation must never reject a scenario that
// would have run.
//
// Deliberate exceptions are marked and asserted in that asymmetric shape
// (validate may defer to Start, never the reverse) — see the deferred check
// below for which inputs and why.
//
// The property is over RESOLVED values: both sides see the same participant.
// A setup hook that resolves {public_ip} to "" (or to something else) is
// outside it by construction — validation ran before resolution and cannot
// know the answer, so Start is the backstop there. That is the deferral, not
// a hole in the property.
//
// This models Start's gate rather than calling Start: binding 200-odd sockets
// per run is not worth it, and the model mirrors diago.go's order (split the
// bind, then resolveAdvertised). TestStartRefusesWildcardBind exercises the
// real Start for the refusal that matters most.
func TestAdvertiseValidateStartAgreement(t *testing.T) {
	t.Parallel()

	binds := []string{
		"10.0.1.7:15060",  // concrete
		"0.0.0.0:15060",   // IPv4 wildcard
		"[::]:15060",      // IPv6 wildcard
		":15060",          // empty host
		"127.0.0.1:0",     // ephemeral port
		"{bind_addr}",     // unresolved
		"",                // no bind at all
		"10.0.1.7",        // malformed: no port
		"10.0.1.7:sip",    // malformed: non-numeric port
		"127.0.0.1:65536", // port out of range
		"uac.local:15060", // hostname bind: no IP for the media socket
	}
	sips := []string{
		"", "52.1.2.3", "52.1.2.3:5061", "sbc.example.com", "[2001:db8::1]",
		"0.0.0.0", "0.0.0.0:5060", "::", "{public_ip}", "52.1.2.3:sip",
		" 52.1.2.3 ", "   ", "!", "-bad.example.com",
	}
	medias := []string{"", "52.1.2.4", "media.example.com", "0.0.0.0", "::", "{public_ip}", " 52.1.2.4 ", "   "}

	t.Logf("%d combinations (%d binds x %d advertise_sip x %d advertise_media)",
		len(binds)*len(sips)*len(medias), len(binds), len(sips), len(medias))

	for _, bind := range binds {
		for _, sip := range sips {
			for _, media := range medias {
				p := types.Participant{Name: "UAC", Bind: bind, AdvertiseSIP: sip, AdvertiseMedia: media}
				name := "bind=" + bind + " sip=" + sip + " media=" + media

				// validate's verdict, restricted to the advertise rules.
				td := &types.TestDefinition{
					Participants: []types.Participant{p},
					Steps:        []types.Step{{Index: 1, From: "UAC", To: "UAC", Method: "INVITE", Type: types.StepTypeSend}},
				}
				validateRejects := false
				for _, e := range validate.Validate(td) {
					switch e.Rule {
					case "advertise_sip", "advertise_media", "advertise_required":
						validateRejects = true
					}
				}

				// Start's verdict, in the order Start reaches it: the bind is
				// split first ("invalid bind address", then "invalid port"),
				// and only then does resolveAdvertised run on the halves.
				bindRefused := false
				var startRejects bool
				host, portStr, err := net.SplitHostPort(bind)
				var port int
				var cerr error
				switch {
				case err != nil:
					bindRefused = true
				default:
					if port, cerr = strconv.Atoi(portStr); cerr != nil {
						bindRefused = true
					} else if port < 0 || port > 65535 {
						bindRefused = true
					} else if bindMediaIP(host) == nil {
						// A hostname bind has no IP for the RTP socket, which
						// diago refuses (media_session.go "local addr must be
						// set"). Start reaches that after resolveAdvertised.
						bindRefused = true
					}
				}
				if bindRefused {
					startRejects = true
				} else {
					d := &Diago{name: "UAC"}
					startRejects = d.resolveAdvertised(p, host, port) != nil
				}

				// validate defers on three inputs, and Start is the backstop
				// for each: an unresolved {var}, because setup has not
				// published it yet; an absent bind, because requiring one is
				// not this rule's business; and a bind Start refuses on its
				// own terms — unparseable, out of range, or a hostname with no
				// IP for the media socket — which the bind handling reports
				// rather than the advertise rules. The asymmetry is only ever allowed in that direction
				// — a configuration validate rejects must always be one Start
				// rejects too.
				deferred := bind == "" || bindRefused ||
					hasPlaceholder(bind) || hasPlaceholder(sip) || hasPlaceholder(media)
				if deferred {
					assert.False(t, validateRejects && !startRejects,
						"%s: validate rejected a deferred value Start accepts", name)
					continue
				}
				assert.Equal(t, startRejects, validateRejects,
					"%s: validate rejects=%v but Start rejects=%v", name, validateRejects, startRejects)
			}
		}
	}
}

func hasPlaceholder(v string) bool {
	for _, r := range v {
		if r == '{' || r == '}' {
			return true
		}
	}
	return false
}
