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

// --- nil state ---

func TestTLSNilState(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertEquals, Value: "1.3"}
	r := EvaluateTLS(rule, nil)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "no TLS connection state")
}

// --- version subject ---

func TestTLSVersionEquals13(t *testing.T) {
	state := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "example.com")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertEquals, Value: "1.3"}
	r := EvaluateTLS(rule, state)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestTLSVersionEquals12(t *testing.T) {
	state := tlsState(tls.VersionTLS12, tls.TLS_RSA_WITH_AES_128_CBC_SHA, "example.com")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertEquals, Value: "1.2"}
	r := EvaluateTLS(rule, state)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestTLSVersionEqualsFails(t *testing.T) {
	state := tlsState(tls.VersionTLS12, tls.TLS_RSA_WITH_AES_128_CBC_SHA, "example.com")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertEquals, Value: "1.3"}
	r := EvaluateTLS(rule, state)
	assert.False(t, r.Passed)
}

func TestTLSVersionRangeGTE12(t *testing.T) {
	state := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertRange, Value: ">=1.2"}
	r := EvaluateTLS(rule, state)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestTLSVersionRangeGTE13Fails(t *testing.T) {
	state := tlsState(tls.VersionTLS12, tls.TLS_RSA_WITH_AES_128_CBC_SHA, "")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertRange, Value: ">=1.3"}
	r := EvaluateTLS(rule, state)
	assert.False(t, r.Passed)
}

func TestTLSVersionRangeBadFormat(t *testing.T) {
	state := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertRange, Value: "1.3"}
	r := EvaluateTLS(rule, state)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "unsupported range")
}

func TestTLSVersionUnsupportedOperator(t *testing.T) {
	state := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertContains, Value: "1.3"}
	r := EvaluateTLS(rule, state)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "unsupported operator")
}

// --- cipher subject ---

func TestTLSCipherEquals(t *testing.T) {
	state := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "")
	name := tls.CipherSuiteName(tls.TLS_AES_128_GCM_SHA256)
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "cipher", Operator: types.AssertEquals, Value: name}
	r := EvaluateTLS(rule, state)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestTLSCipherContains(t *testing.T) {
	state := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "cipher", Operator: types.AssertContains, Value: "AES_128"}
	r := EvaluateTLS(rule, state)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestTLSCipherUnsupportedOperator(t *testing.T) {
	state := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "cipher", Operator: types.AssertRange, Value: ">=foo"}
	r := EvaluateTLS(rule, state)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "unsupported operator")
}

// --- sni subject ---

func TestTLSSNIEquals(t *testing.T) {
	state := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "sip.example.com")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "sni", Operator: types.AssertEquals, Value: "sip.example.com"}
	r := EvaluateTLS(rule, state)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestTLSSNIContains(t *testing.T) {
	state := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "sip.example.com")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "sni", Operator: types.AssertContains, Value: "example"}
	r := EvaluateTLS(rule, state)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestTLSSNIMatches(t *testing.T) {
	state := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "sip.example.com")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "sni", Operator: types.AssertMatches, Value: `sip\..*\.com`}
	r := EvaluateTLS(rule, state)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestTLSSNIMatchesFails(t *testing.T) {
	state := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "sip.example.com")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "sni", Operator: types.AssertMatches, Value: `^other\.com$`}
	r := EvaluateTLS(rule, state)
	assert.False(t, r.Passed)
}

// --- unknown subject ---

func TestTLSUnknownSubject(t *testing.T) {
	state := tlsState(tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "")
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "foobar", Operator: types.AssertEquals, Value: "x"}
	r := EvaluateTLS(rule, state)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "unknown TLS subject")
}
