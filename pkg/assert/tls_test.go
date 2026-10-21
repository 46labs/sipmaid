package assert

import (
	"crypto/tls"
	"testing"

	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
)

func tlsState(version uint16, cipher uint16, sni string) *tls.ConnectionState {
	return &tls.ConnectionState{
		Version:           version,
		CipherSuite:       cipher,
		ServerName:        sni,
		HandshakeComplete: true,
	}
}

func TestEvaluateTLS(t *testing.T) {
	tls13 := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "")
	tls12 := tlsState(tls.VersionTLS12, tls.TLS_RSA_WITH_AES_128_CBC_SHA, "")
	sni := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "sip.example.com")
	for _, tc := range []struct {
		name    string
		state   *tls.ConnectionState
		subject string
		op      types.AssertOp
		value   string
		pass    bool
		errHas  string // for a failing case, a substring of the error
	}{
		{"nil state", nil, "version", types.AssertEquals, "1.3", false, "no TLS connection state"},

		{"version equals 1.3", tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "example.com"), "version", types.AssertEquals, "1.3", true, ""},
		{"version equals 1.2", tlsState(tls.VersionTLS12, tls.TLS_RSA_WITH_AES_128_CBC_SHA, "example.com"), "version", types.AssertEquals, "1.2", true, ""},
		{"version equals fails", tlsState(tls.VersionTLS12, tls.TLS_RSA_WITH_AES_128_CBC_SHA, "example.com"), "version", types.AssertEquals, "1.3", false, ""},
		{"version range >=1.2", tls13, "version", types.AssertRange, ">=1.2", true, ""},
		{"version range >=1.3 fails", tls12, "version", types.AssertRange, ">=1.3", false, ""},
		{"version range bad format", tls13, "version", types.AssertRange, "1.3", false, "unsupported range"},
		{"version unsupported operator", tls13, "version", types.AssertContains, "1.3", false, "unsupported operator"},

		{"cipher equals", tls13, "cipher", types.AssertEquals, tls.CipherSuiteName(tls.TLS_AES_128_GCM_SHA256), true, ""},
		{"cipher contains", tls13, "cipher", types.AssertContains, "AES_128", true, ""},
		{"cipher unsupported operator", tls13, "cipher", types.AssertRange, ">=foo", false, "unsupported operator"},

		{"sni equals", sni, "sni", types.AssertEquals, "sip.example.com", true, ""},
		{"sni contains", sni, "sni", types.AssertContains, "example", true, ""},
		{"sni matches", sni, "sni", types.AssertMatches, `sip\..*\.com`, true, ""},
		{"sni matches fails", sni, "sni", types.AssertMatches, `^other\.com$`, false, ""},

		{"unknown subject", tls13, "foobar", types.AssertEquals, "x", false, "unknown TLS subject"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := EvaluateTLS(types.AssertRule{Domain: types.AssertTLS, Subject: tc.subject, Operator: tc.op, Value: tc.value}, tc.state)
			if tc.pass {
				assert.True(t, r.Passed, "error: %s", r.Error)
				return
			}
			assert.False(t, r.Passed)
			assert.Contains(t, r.Error, tc.errHas)
		})
	}
}
