package capture_test

import (
	"errors"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/capture"
)

func TestParseHostPort_IPv4(t *testing.T) {
	t.Parallel()
	ip, port, err := capture.ParseHostPort("10.77.77.227:5060")
	require.NoError(t, err)
	assert.True(t, ip.Equal(net.IPv4(10, 77, 77, 227)), "ip mismatch: got %s", ip)
	assert.Equal(t, uint16(5060), port)
}

func TestParseHostPort_Wildcard(t *testing.T) {
	t.Parallel()
	// sipgo binds to 0.0.0.0 for the listener. Capture must not reject
	// the wildcard — it's the actual local address in many test runs.
	ip, port, err := capture.ParseHostPort("0.0.0.0:5061")
	require.NoError(t, err)
	assert.True(t, ip.Equal(net.IPv4(0, 0, 0, 0)))
	assert.Equal(t, uint16(5061), port)
}

func TestParseHostPort_IPv6_Errors(t *testing.T) {
	t.Parallel()
	_, _, err := capture.ParseHostPort("[::1]:5060")
	require.Error(t, err)
	assert.True(t, errors.Is(err, capture.ErrIPv6Unsupported))
}

func TestParseHostPort_Empty_Errors(t *testing.T) {
	t.Parallel()
	_, _, err := capture.ParseHostPort("")
	require.Error(t, err)
}

func TestParseHostPort_BadPort_Errors(t *testing.T) {
	t.Parallel()
	_, _, err := capture.ParseHostPort("10.0.0.1:notaport")
	require.Error(t, err)
}

func TestParseHostPort_HostnameNotIP_Errors(t *testing.T) {
	t.Parallel()
	// pkg/capture refuses to resolve hostnames — callers must pass
	// IP:port. The Diago wiring uses sipgo's Source()/Destination()
	// which is always ip:port; protect against accidental hostname
	// regressions.
	_, _, err := capture.ParseHostPort("example.com:5060")
	require.Error(t, err)
}
