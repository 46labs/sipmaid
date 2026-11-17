package assert

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

func testCert(t *testing.T, cn string, dns []string, ips []net.IP) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn}, DNSNames: dns, IPAddresses: ips,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert
}

func TestTLSCertChecks(t *testing.T) {
	san := testCert(t, "cn.example.com", []string{"sbc.example.com", "*.pool.example.com"}, []net.IP{net.IPv4(10, 0, 0, 1)})
	cnOnly := testCert(t, "sbc.example.com", nil, nil)
	state := func(c *x509.Certificate) *tls.ConnectionState {
		if c == nil {
			return &tls.ConnectionState{}
		}
		return &tls.ConnectionState{PeerCertificates: []*x509.Certificate{c}}
	}
	for _, tt := range []struct {
		name    string
		cert    *x509.Certificate
		subject string
		op      types.AssertOp
		value   string
		pass    bool
	}{
		{"exact SAN", san, "cert_valid_for", types.AssertEquals, "sbc.example.com", true},
		{"one-label wildcard", san, "cert_valid_for", types.AssertEquals, "a.pool.example.com", true},
		{"wildcard spans one label", san, "cert_valid_for", types.AssertEquals, "a.b.pool.example.com", false},
		{"CN beside SANs", san, "cert_valid_for", types.AssertEquals, "cn.example.com", true},
		{"CN-only certificate", cnOnly, "cert_valid_for", types.AssertEquals, "sbc.example.com", true},
		{"another name", san, "cert_valid_for", types.AssertEquals, "other.example.com", false},
		{"an IP even in the SANs", san, "cert_valid_for", types.AssertEquals, "10.0.0.1", false},
		{"a scoped IPv6 literal", san, "cert_valid_for", types.AssertEquals, "fe80::1%eth0", false},
		{"no peer certificate", nil, "cert_valid_for", types.AssertEquals, "sbc.example.com", false},
		{"names include the CN", san, "cert_names", types.AssertContains, "cn.example.com", true},
		{"names include a SAN", san, "cert_names", types.AssertContains, "SBC.example.com", true},
		{"names exclude others", san, "cert_names", types.AssertContains, "other.example.com", false},
		{"excludes another name", san, "cert_names", types.AssertExcludes, "other.example.com", true},
		{"excludes fails on a SAN", san, "cert_names", types.AssertExcludes, "sbc.example.com", false},
		{"excludes fails on the CN", san, "cert_names", types.AssertExcludes, "CN.example.com", false},
		{"excludes needs a certificate", nil, "cert_names", types.AssertExcludes, "other.example.com", false},
		{"cert_names takes no equals", san, "cert_names", types.AssertEquals, "cn.example.com", false},
	} {
		res := EvaluateTLS(types.AssertRule{Domain: types.AssertTLS, Subject: tt.subject, Operator: tt.op, Value: tt.value}, state(tt.cert))
		assert.Equal(t, tt.pass, res.Passed, "%s: %s", tt.name, res.Error)
	}
	for _, ip := range []string{"10.0.0.1", "[::1]", "fe80::1%eth0"} {
		res := EvaluateTLS(types.AssertRule{Domain: types.AssertTLS, Subject: "cert_valid_for", Operator: types.AssertEquals, Value: ip}, state(san))
		assert.Contains(t, res.Error, "is an IP address", ip)
	}
}
