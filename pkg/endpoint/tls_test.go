package endpoint

import (
	"crypto/tls"
	"crypto/x509"
	"net"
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

