package endpoint

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

func TestResolveAdvertised(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		cfg        types.Participant
		bindHost   string
		bindPort   int
		wantHost   string
		wantPort   int
		wantMedia  string
		wantErrLog string
	}{
		{
			name:      "no attributes advertises the bind address",
			cfg:       types.Participant{},
			bindHost:  "10.0.1.7",
			bindPort:  15060,
			wantHost:  "10.0.1.7",
			wantPort:  15060,
			wantMedia: "10.0.1.7",
		},
		{
			name:      "advertise_sip host only keeps the bind port",
			cfg:       types.Participant{AdvertiseSIP: "52.1.2.3"},
			bindHost:  "10.0.1.7",
			bindPort:  15060,
			wantHost:  "52.1.2.3",
			wantPort:  15060,
			wantMedia: "52.1.2.3", // media follows the advertised host
		},
		{
			name:      "advertise_sip host:port overrides both",
			cfg:       types.Participant{AdvertiseSIP: "sbc.example.com:5061", AdvertiseMedia: "10.0.1.7"},
			bindHost:  "10.0.1.7",
			bindPort:  15060,
			wantHost:  "sbc.example.com",
			wantPort:  5061,
			wantMedia: "10.0.1.7",
		},
		{
			// The canonical 1:1 NAT shape: the host CAN bind its private
			// address. Media must follow the advertised address, or the SDP
			// hands the peer a private c= while Contact says public.
			name:      "media follows the advertised SIP host when none is given",
			cfg:       types.Participant{Bind: "192.168.1.5:15060", AdvertiseSIP: "203.0.113.9:15060"},
			bindHost:  "192.168.1.5",
			bindPort:  15060,
			wantHost:  "203.0.113.9",
			wantPort:  15060,
			wantMedia: "203.0.113.9",
		},
		{
			// Leaving media on the bind host here is the same silent failure
			// the media-follows-signaling rule prevents, so it is refused.
			name:       "a hostname advertise_sip needs advertise_media",
			cfg:        types.Participant{Bind: "192.168.1.5:15060", AdvertiseSIP: "sbc.example.com"},
			bindHost:   "192.168.1.5",
			bindPort:   15060,
			wantErrLog: "is a hostname, so media would stay on the bind address",
		},
		{
			name:      "a hostname advertise_sip with advertise_media is fine",
			cfg:       types.Participant{Bind: "192.168.1.5:15060", AdvertiseSIP: "sbc.example.com", AdvertiseMedia: "203.0.113.9"},
			bindHost:  "192.168.1.5",
			bindPort:  15060,
			wantHost:  "sbc.example.com",
			wantPort:  15060,
			wantMedia: "203.0.113.9",
		},
		{
			name:       "a wildcard bind is refused even when media is advertised",
			cfg:        types.Participant{Bind: ":15060", AdvertiseMedia: "52.1.2.4"},
			bindHost:   "",
			bindPort:   15060,
			wantErrLog: "wildcard address, which cannot be advertised",
		},
		{
			name:      "advertise_media is independent of advertise_sip",
			cfg:       types.Participant{AdvertiseSIP: "52.1.2.3", AdvertiseMedia: "52.1.2.4"},
			bindHost:  "10.0.1.7",
			bindPort:  15060,
			wantHost:  "52.1.2.3",
			wantPort:  15060,
			wantMedia: "52.1.2.4",
		},
		{
			name:      "bare IPv6 advertise_sip is a host, not host:port",
			cfg:       types.Participant{AdvertiseSIP: "2001:db8::1"},
			bindHost:  "::1",
			bindPort:  5060,
			wantHost:  "2001:db8::1",
			wantPort:  5060,
			wantMedia: "2001:db8::1",
		},
		{
			name:      "bracketed IPv6 advertise_sip with port",
			cfg:       types.Participant{AdvertiseSIP: "[2001:db8::1]:5061"},
			bindHost:  "::1",
			bindPort:  5060,
			wantHost:  "2001:db8::1",
			wantPort:  5061,
			wantMedia: "2001:db8::1",
		},
		{
			name:      "a wildcard bind advertises the advertise_sip host",
			cfg:       types.Participant{Bind: "0.0.0.0:15060", AdvertiseSIP: "52.1.2.3"},
			bindHost:  "0.0.0.0",
			bindPort:  15060,
			wantHost:  "52.1.2.3",
			wantPort:  15060,
			wantMedia: "52.1.2.3", // falls back to the advertised SIP host, never 0.0.0.0
		},
		{
			name:      "advertise_media still overrides on a wildcard bind",
			cfg:       types.Participant{Bind: "0.0.0.0:15060", AdvertiseSIP: "52.1.2.3", AdvertiseMedia: "52.1.2.4"},
			bindHost:  "0.0.0.0",
			bindPort:  15060,
			wantHost:  "52.1.2.3",
			wantPort:  15060,
			wantMedia: "52.1.2.4",
		},
		{
			name:       "a wildcard bind with no advertise_sip is refused",
			cfg:        types.Participant{Bind: "0.0.0.0:15060"},
			bindHost:   "0.0.0.0",
			bindPort:   15060,
			wantErrLog: "wildcard address, which cannot be advertised",
		},
		{
			name:       "an empty bind host is a wildcard too",
			cfg:        types.Participant{Bind: ":15060"},
			bindHost:   "",
			bindPort:   15060,
			wantErrLog: "wildcard address, which cannot be advertised",
		},
		{
			name:       "an IPv6 wildcard bind is refused",
			cfg:        types.Participant{Bind: "[::]:15060"},
			bindHost:   "::",
			bindPort:   15060,
			wantErrLog: "wildcard address, which cannot be advertised",
		},
		{
			name:       "a wildcard bind advertising a hostname needs advertise_media",
			cfg:        types.Participant{Bind: "0.0.0.0:15060", AdvertiseSIP: "sbc.example.com"},
			bindHost:   "0.0.0.0",
			bindPort:   15060,
			wantErrLog: "is a hostname, so media would stay on the bind address",
		},
		{
			name:       "non-numeric advertise_sip port is rejected",
			cfg:        types.Participant{AdvertiseSIP: "52.1.2.3:sip"},
			bindHost:   "10.0.1.7",
			bindPort:   15060,
			wantErrLog: "invalid advertise_sip",
		},
		{
			name:       "out-of-range advertise_sip port is rejected",
			cfg:        types.Participant{AdvertiseSIP: "52.1.2.3:70000"},
			bindHost:   "10.0.1.7",
			bindPort:   15060,
			wantErrLog: "invalid advertise_sip",
		},
		{
			name:       "advertise_media must be a bare IP",
			cfg:        types.Participant{AdvertiseMedia: "media.example.com"},
			bindHost:   "10.0.1.7",
			bindPort:   15060,
			wantErrLog: "invalid advertise_media",
		},
		{
			name:       "advertise_media rejects a port",
			cfg:        types.Participant{AdvertiseMedia: "52.1.2.4:16000"},
			bindHost:   "10.0.1.7",
			bindPort:   15060,
			wantErrLog: "invalid advertise_media",
		},
		{
			name:       "an unresolved advertise_sip placeholder fails the start",
			cfg:        types.Participant{AdvertiseSIP: "{public_ip}"},
			bindHost:   "10.0.1.7",
			bindPort:   15060,
			wantErrLog: "unresolved variable placeholder",
		},
		{
			name:       "an unresolved advertise_media placeholder fails the start",
			cfg:        types.Participant{AdvertiseMedia: "{public_ip}"},
			bindHost:   "10.0.1.7",
			bindPort:   15060,
			wantErrLog: "unresolved variable placeholder",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &Diago{name: "UAC"}
			err := d.resolveAdvertised(tt.cfg, tt.bindHost, tt.bindPort)
			if tt.wantErrLog != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErrLog)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantHost, d.advHost)
			assert.Equal(t, tt.wantPort, d.advPort)
			require.NotNil(t, d.advMediaIP)
			assert.True(t, net.ParseIP(tt.wantMedia).Equal(d.advMediaIP),
				"advMediaIP = %v, want %s", d.advMediaIP, tt.wantMedia)
		})
	}
}

// TestResolveAdvertised_NonIPBindHost covers a bind host that is a name: there
// is no media IP to fall back to, so advMediaIP stays nil unless the scenario
// sets advertise_media.
func TestResolveAdvertised_NonIPBindHost(t *testing.T) {
	t.Parallel()

	d := &Diago{name: "UAC"}
	require.NoError(t, d.resolveAdvertised(types.Participant{}, "uac.local", 5060))
	assert.Nil(t, d.advMediaIP)

	d = &Diago{name: "UAC"}
	require.NoError(t, d.resolveAdvertised(types.Participant{AdvertiseMedia: "52.1.2.4"}, "uac.local", 5060))
	assert.Equal(t, "52.1.2.4", d.advMediaIP.String())
}

func TestAdvertiseSDPOrigin(t *testing.T) {
	t.Parallel()

	const body = "v=0\r\n" +
		"o=- 3905350750 3905350750 IN IP4 10.0.1.7\r\n" +
		"s=Sip Go Media\r\n" +
		"c=IN IP4 52.1.2.4\r\n" +
		"t=0 0\r\n" +
		"m=audio 16000 RTP/AVP 0\r\n"

	tests := []struct {
		name     string
		bindIP   string
		advIP    string
		in       string
		wantLine string
	}{
		{
			name:     "rewrites the origin address, preserving CRLF",
			bindIP:   "10.0.1.7",
			advIP:    "52.1.2.4",
			in:       body,
			wantLine: "o=- 3905350750 3905350750 IN IP4 52.1.2.4\r",
		},
		{
			name:     "no-op when the advertised IP is the bind IP",
			bindIP:   "10.0.1.7",
			advIP:    "10.0.1.7",
			in:       body,
			wantLine: "o=- 3905350750 3905350750 IN IP4 10.0.1.7\r",
		},
		{
			name:     "rewrites an LF-only body",
			bindIP:   "10.0.1.7",
			advIP:    "52.1.2.4",
			in:       "v=0\no=- 1 1 IN IP4 10.0.1.7\nc=IN IP4 52.1.2.4\n",
			wantLine: "o=- 1 1 IN IP4 52.1.2.4",
		},
		{
			// diago derives the addrtype from the address it was given, so an
			// IPv6-bound endpoint advertising IPv4 starts from "IN IP6 ::1".
			// Replacing the address alone would emit IP6 with an IPv4 address.
			name:     "rewrites the addrtype down to IPv4",
			bindIP:   "::1",
			advIP:    "203.0.113.9",
			in:       "v=0\r\no=- 1 1 IN IP6 ::1\r\nc=IN IP4 52.1.2.4\r\n",
			wantLine: "o=- 1 1 IN IP4 203.0.113.9\r",
		},
		{
			name:     "rewrites the addrtype up to IPv6",
			bindIP:   "10.0.1.7",
			advIP:    "2001:db8::1",
			in:       "v=0\r\no=- 1 1 IN IP4 10.0.1.7\r\nc=IN IP4 52.1.2.4\r\n",
			wantLine: "o=- 1 1 IN IP6 2001:db8::1\r",
		},
		{
			name:     "leaves a malformed origin line alone",
			bindIP:   "10.0.1.7",
			advIP:    "52.1.2.4",
			in:       "v=0\r\no=- 1 1 IN IP4\r\nc=IN IP4 52.1.2.4\r\n",
			wantLine: "o=- 1 1 IN IP4\r",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &Diago{
				name:       "UAC",
				mediaIP:    net.ParseIP(tt.bindIP),
				advMediaIP: net.ParseIP(tt.advIP),
			}
			got := string(d.advertiseSDPOrigin([]byte(tt.in)))
			assert.Contains(t, got, tt.wantLine)
			// The c= line is diago's (ExternalIP) and must survive untouched.
			assert.Contains(t, got, "c=IN IP4 52.1.2.4")
		})
	}
}

// TestAdvertiseSDPOrigin_NoBody guards the two degenerate inputs: an empty
// body (a bodyless message) and a body with no o= line at all.
func TestAdvertiseSDPOrigin_NoBody(t *testing.T) {
	t.Parallel()

	d := &Diago{
		name:       "UAC",
		mediaIP:    net.ParseIP("10.0.1.7"),
		advMediaIP: net.ParseIP("52.1.2.4"),
	}
	assert.Empty(t, d.advertiseSDPOrigin(nil))
	assert.Equal(t, "v=0\r\nc=IN IP4 52.1.2.4\r\n",
		string(d.advertiseSDPOrigin([]byte("v=0\r\nc=IN IP4 52.1.2.4\r\n"))))
}

// TestAdvertiseSDPOrigin_NoAdvertisedMedia covers an endpoint whose bind host
// is not an IP and which set no advertise_media: nothing to advertise, body
// passes through.
func TestAdvertiseSDPOrigin_NoAdvertisedMedia(t *testing.T) {
	t.Parallel()

	d := &Diago{name: "UAC"}
	in := "v=0\r\no=- 1 1 IN IP4 10.0.1.7\r\n"
	assert.Equal(t, in, string(d.advertiseSDPOrigin([]byte(in))))
}
