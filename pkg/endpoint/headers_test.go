package endpoint

import (
	"strings"
	"testing"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMessageHeaders: repeated rows combine in message order, a list
// header's with ", " and any other's with a newline; names fold case and
// compact names expand.
func TestMessageHeaders(t *testing.T) {
	t.Parallel()

	raw := "INVITE sip:bob@example.com SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP a.example.com;branch=z9hG4bK1, SIP/2.0/UDP b.example.com;branch=z9hG4bK2\r\n" +
		"v: SIP/2.0/UDP c.example.com;branch=z9hG4bK3\r\n" +
		"Record-Route: <sip:p1.example.com;lr>\r\n" +
		"Record-Route: <sip:p2.example.com;lr>\r\n" +
		"History-Info: <sip:a@example.com>;index=1\r\n" +
		"History-Info: <sip:b@example.com>;index=1.1\r\n" +
		"x-ms-sbc: 46labs/PEE/1.0\r\n" +
		"X-MS-SBC: second\r\n" +
		"WWW-Authenticate: Digest realm=\"a\", nonce=\"1\"\r\n" +
		"WWW-Authenticate: Digest realm=\"b\", nonce=\"2\"\r\n" +
		"k: 100rel\r\n" +
		"a: *;audio\r\n" +
		"From: <sip:alice@example.com>;tag=1\r\n" +
		"To: <sip:bob@example.com>\r\n" +
		"Call-ID: c1\r\n" +
		"CSeq: 1 INVITE\r\n" +
		"m: <sip:alice@10.0.0.1>\r\n" +
		"Content-Length: 0\r\n\r\n"
	msg, err := sip.ParseMessage([]byte(raw))
	require.NoError(t, err)
	got := messageHeaders(msg.(*sip.Request).Headers())

	via := got["Via"]
	a, b, c := strings.Index(via, "a.example.com"), strings.Index(via, "b.example.com"), strings.Index(via, "c.example.com")
	assert.True(t, a >= 0 && a < b && b < c, "Via in message order: %q", via)
	assert.Equal(t, "<sip:p1.example.com;lr>, <sip:p2.example.com;lr>", got["Record-Route"])
	assert.Equal(t, "<sip:a@example.com>;index=1, <sip:b@example.com>;index=1.1", got["History-Info"])
	assert.Equal(t, "46labs/PEE/1.0\nsecond", got["x-ms-sbc"], "first spelling keeps the key; not a list header")
	assert.Equal(t, "Digest realm=\"a\", nonce=\"1\"\nDigest realm=\"b\", nonce=\"2\"", got["WWW-Authenticate"])
	assert.NotContains(t, got, "X-MS-SBC")
	assert.Equal(t, "100rel", got["Supported"])
	assert.Equal(t, "*;audio", got["Accept-Contact"])
	assert.Contains(t, got["Contact"], "alice@10.0.0.1")
	assert.NotContains(t, got, "v")
	assert.NotContains(t, got, "m")
}

// TestInboundLogHeaders: a received message's headers and Request-URI are
// logged only while LogHeaders is on.
func TestInboundLogHeaders(t *testing.T) {
	t.Parallel()

	msg, err := sip.ParseMessage([]byte("INVITE sip:+15551234567@sbc.example.com SIP/2.0\r\nVia: SIP/2.0/UDP a;branch=z9hG4bK1\r\nFrom: <sip:a@x>;tag=1\r\nTo: <sip:b@x>\r\nCall-ID: c\r\nCSeq: 1 INVITE\r\nContent-Length: 0\r\n\r\n"))
	require.NoError(t, err)
	req := msg.(*sip.Request)
	d := NewDiago("UAS")
	e := d.inboundLog(req)
	assert.Equal(t, "INVITE", e.Method)
	assert.Nil(t, e.Headers)
	assert.Empty(t, e.RequestURI)
	d.LogHeaders(true)
	e = d.inboundLog(req)
	assert.Equal(t, "sip:+15551234567@sbc.example.com", e.RequestURI)
	assert.Equal(t, "c", e.Headers["Call-ID"])
}
