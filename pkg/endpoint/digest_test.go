package endpoint

import (
	"crypto/md5" //nolint:gosec // RFC 2617 digest is MD5 by definition
	"encoding/hex"
	"testing"

	"github.com/icholy/digest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDigestHeaderValueRFC2617 pins the computation to the worked example
// in RFC 2617 §3.5, with the cnonce fixed so the response is deterministic.
func TestDigestHeaderValueRFC2617(t *testing.T) {
	t.Parallel()

	challenge := `Digest realm="testrealm@host.com", qop="auth,auth-int", ` +
		`nonce="dcd98b7102dd2f0e8b11d0f600bfb0c093", opaque="5ccc069c403ebaf9f0171e9517f40e41"`

	nonce, value, err := digestHeaderValue(challenge, "GET", "/dir/index.html", "Mufasa", "Circle Of Life", "0a4f113b", nil)
	require.NoError(t, err)
	assert.Equal(t, "dcd98b7102dd2f0e8b11d0f600bfb0c093", nonce)

	cred, err := digest.ParseCredentials(value)
	require.NoError(t, err)
	assert.Equal(t, "6629fae49393a05397450978507c4ef1", cred.Response)
	assert.Equal(t, "Mufasa", cred.Username)
	assert.Equal(t, "testrealm@host.com", cred.Realm)
	assert.Equal(t, "/dir/index.html", cred.URI)
	assert.Equal(t, "auth", cred.QOP)
	assert.Equal(t, 1, cred.Nc)
	assert.Equal(t, "5ccc069c403ebaf9f0171e9517f40e41", cred.Opaque)
}

func TestDigestHeaderValueRejectsNonDigest(t *testing.T) {
	t.Parallel()

	_, _, err := digestHeaderValue(`Basic realm="x"`, "REGISTER", "sip:x", "u", "p", "", nil)
	assert.Error(t, err)
}

// TestDigestHeaderValueAuthInt: with qop=auth-int the entity body is part
// of A2 (RFC 2617 §3.2.2.3), so an INVITE's SDP must reach the hash.
func TestDigestHeaderValueAuthInt(t *testing.T) {
	t.Parallel()

	const (
		user, realm, pass = "alice", "sipmaid-dut", "secret"
		nonce, cnonce     = "n1", "c1"
		method, uri       = "INVITE", "sip:+18005551234@sipmaid-dut"
	)
	body := []byte("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\n")
	challenge := `Digest realm="` + realm + `", nonce="` + nonce + `", qop="auth-int"`

	_, value, err := digestHeaderValue(challenge, method, uri, user, pass, cnonce, body)
	require.NoError(t, err)
	cred, err := digest.ParseCredentials(value)
	require.NoError(t, err)
	assert.Equal(t, "auth-int", cred.QOP)

	h := func(s string) string { sum := md5.Sum([]byte(s)); return hex.EncodeToString(sum[:]) }
	ha1 := h(user + ":" + realm + ":" + pass)
	ha2 := h(method + ":" + uri + ":" + h(string(body)))
	want := h(ha1 + ":" + nonce + ":00000001:" + cnonce + ":auth-int:" + ha2)
	assert.Equal(t, want, cred.Response)
}
