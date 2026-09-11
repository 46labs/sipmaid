package types

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSplitAdvertiseSIP(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		wantHost string
		wantPort int
		wantErr  string
	}{
		{name: "host only keeps the fallback port", in: "52.1.2.3", wantHost: "52.1.2.3", wantPort: 5060},
		{name: "host and port", in: "52.1.2.3:5061", wantHost: "52.1.2.3", wantPort: 5061},
		{name: "hostname and port", in: "sbc.example.com:5061", wantHost: "sbc.example.com", wantPort: 5061},
		{name: "bare IPv6 is a host", in: "2001:db8::1", wantHost: "2001:db8::1", wantPort: 5060},
		{name: "bracketed IPv6 without a port", in: "[2001:db8::1]", wantHost: "2001:db8::1", wantPort: 5060},
		{name: "bracketed IPv6 with a port", in: "[2001:db8::1]:5061", wantHost: "2001:db8::1", wantPort: 5061},
		{name: "non-numeric port", in: "52.1.2.3:sip", wantErr: "non-numeric port"},
		{name: "port out of range", in: "52.1.2.3:70000", wantErr: "out of range"},
		{name: "empty host", in: ":5061", wantErr: "empty host"},
		{name: "unresolved placeholder", in: "{public_ip}", wantErr: "unresolved variable placeholder"},
		{name: "unresolved placeholder with port", in: "{public_ip}:5060", wantErr: "unresolved variable placeholder"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host, port, err := SplitAdvertiseSIP(tt.in, 5060)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantHost, host)
			assert.Equal(t, tt.wantPort, port)
		})
	}
}

func TestParseAdvertiseMedia(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantIP  string
		wantErr string
	}{
		{name: "IPv4", in: "52.1.2.4", wantIP: "52.1.2.4"},
		{name: "IPv4-mapped IPv6 literal", in: "::ffff:52.1.2.4", wantIP: "52.1.2.4"},
		{name: "hostname", in: "media.example.com", wantErr: "bare IP address"},
		{name: "with a port", in: "52.1.2.4:16000", wantErr: "bare IP address"},
		{name: "IPv6", in: "2001:db8::1", wantIP: "2001:db8::1"},
		{name: "unresolved placeholder", in: "{public_ip}", wantErr: "unresolved variable placeholder"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip, err := ParseAdvertiseMedia(tt.in)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantIP, ip.String())
		})
	}
}
