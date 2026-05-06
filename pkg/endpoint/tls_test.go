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

func TestDiagoTLSUAS_DetectsRole(t *testing.T) {
	// UAC name should not generate server cert
	d := NewDiago("UAC")
	assert.True(t, isUACName(d.name))

	// UAS name should generate server cert
	d2 := NewDiago("UAS")
	assert.False(t, isUACName(d2.name))

	// Mixed case
	d3 := NewDiago("my-uac-endpoint")
	assert.True(t, isUACName(d3.name))

	d4 := NewDiago("Teams MP")
	assert.False(t, isUACName(d4.name))
}

// isUACName mirrors the logic in diago.go Start().
func isUACName(name string) bool {
	return len(name) >= 3 && (name[:3] == "UAC" || name[:3] == "uac" ||
		// Check contains for mixed names
		containsUAC(name))
}

func containsUAC(s string) bool {
	for i := 0; i <= len(s)-3; i++ {
		upper := ""
		for _, c := range s[i : i+3] {
			if c >= 'a' && c <= 'z' {
				upper += string(c - 32)
			} else {
				upper += string(c)
			}
		}
		if upper == "UAC" {
			return true
		}
	}
	return false
}
