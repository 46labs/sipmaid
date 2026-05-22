package endpoint

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerateSelfSignedCert_IP(t *testing.T) {
	cert, err := generateSelfSignedCert("127.0.0.1")
	require.NoError(t, err)

	require.Len(t, cert.Certificate, 1)
	require.NotNil(t, cert.PrivateKey)

	parsed, err := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, err)

	found := false
	for _, ip := range parsed.IPAddresses {
		if ip.Equal(net.ParseIP("127.0.0.1")) {
			found = true
		}
	}
	assert.True(t, found, "cert should contain 127.0.0.1")
	assert.Empty(t, parsed.DNSNames)
	assert.True(t, parsed.NotAfter.After(time.Now()))
	assert.Contains(t, parsed.ExtKeyUsage, x509.ExtKeyUsageServerAuth)
}

func TestGenerateSelfSignedCert_Hostname(t *testing.T) {
	cert, err := generateSelfSignedCert("sbc.peeredge.test")
	require.NoError(t, err)

	parsed, err := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, err)

	assert.Contains(t, parsed.DNSNames, "sbc.peeredge.test")
	assert.Empty(t, parsed.IPAddresses)
}

func TestGenerateSelfSignedCert_UsableByTLS(t *testing.T) {
	cert, err := generateSelfSignedCert("127.0.0.1")
	require.NoError(t, err)

	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
	}

	ln, err := tls.Listen("tcp", "127.0.0.1:0", tlsCfg)
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()

	go func() {
		c, _ := ln.Accept()
		if c != nil {
			_ = c.(*tls.Conn).Handshake()
			_ = c.Close()
		}
	}()

	clientCfg := &tls.Config{InsecureSkipVerify: true}
	conn, err := tls.Dial("tcp", ln.Addr().String(), clientCfg)
	require.NoError(t, err)
	_ = conn.Close()
}

func TestGenerateSelfSignedCert_CachedPerHost(t *testing.T) {
	// Reset the cache so this test is hermetic regardless of order. Tests
	// in this file are NOT t.Parallel, so direct mutation of the package
	// globals is safe; if parallelism is introduced later, switch to a
	// test-scoped cert layer.
	certCache = sync.Map{}

	t.Run("same host returns same cert", func(t *testing.T) {
		c1, err := generateSelfSignedCert("10.0.0.1")
		require.NoError(t, err)
		c2, err := generateSelfSignedCert("10.0.0.1")
		require.NoError(t, err)
		// Same backing cert DER and same private key — proves the cache hit
		// rather than a fresh RSA gen on every call.
		assert.Equal(t, c1.Certificate[0], c2.Certificate[0], "cached cert should yield identical DER")
		assert.Same(t, c1.PrivateKey, c2.PrivateKey, "cached cert should share the private key")
	})

	t.Run("different hosts get distinct certs with correct SANs", func(t *testing.T) {
		a, err := generateSelfSignedCert("10.0.0.2")
		require.NoError(t, err)
		b, err := generateSelfSignedCert("10.0.0.3")
		require.NoError(t, err)

		parsedA, err := x509.ParseCertificate(a.Certificate[0])
		require.NoError(t, err)
		parsedB, err := x509.ParseCertificate(b.Certificate[0])
		require.NoError(t, err)

		// Parse SANs to make the intent direct rather than relying on DER
		// inequality (which is overwhelmingly likely but not guaranteed).
		ipA := findIP(t, parsedA, "10.0.0.2")
		ipB := findIP(t, parsedB, "10.0.0.3")
		assert.NotNil(t, ipA, "cert A should contain SAN 10.0.0.2")
		assert.NotNil(t, ipB, "cert B should contain SAN 10.0.0.3")
		assert.NotEqual(t, parsedA.SerialNumber, parsedB.SerialNumber, "distinct certs should have distinct serials")
	})

	t.Run("newSelfSignedCert always generates fresh", func(t *testing.T) {
		c1, err := newSelfSignedCert("10.0.0.4")
		require.NoError(t, err)
		c2, err := newSelfSignedCert("10.0.0.4")
		require.NoError(t, err)
		assert.NotEqual(t, c1.Certificate[0], c2.Certificate[0], "uncached factory must always generate fresh")
	})

	t.Run("serial number is randomized and positive", func(t *testing.T) {
		c1, err := newSelfSignedCert("11.0.0.1")
		require.NoError(t, err)
		c2, err := newSelfSignedCert("11.0.0.2")
		require.NoError(t, err)
		parsed1, err := x509.ParseCertificate(c1.Certificate[0])
		require.NoError(t, err)
		parsed2, err := x509.ParseCertificate(c2.Certificate[0])
		require.NoError(t, err)
		assert.NotEqual(t, parsed1.SerialNumber.String(), parsed2.SerialNumber.String(),
			"serials must be randomized per cert per RFC 5280 §4.1.2.2")
		// And it must not be the legacy hardcoded "1".
		assert.NotEqual(t, "1", parsed1.SerialNumber.String(), "serial=1 was the pre-Round-7 hardcoded value")
		// RFC 5280 §4.1.2.2 says serial MUST be positive (Sign() > 0).
		assert.Equal(t, 1, parsed1.SerialNumber.Sign(), "serial must be > 0 per RFC 5280 §4.1.2.2")
		assert.Equal(t, 1, parsed2.SerialNumber.Sign(), "serial must be > 0 per RFC 5280 §4.1.2.2")
	})
}

func findIP(t *testing.T, cert *x509.Certificate, want string) net.IP {
	t.Helper()
	for _, ip := range cert.IPAddresses {
		if ip.String() == want {
			return ip
		}
	}
	return nil
}

