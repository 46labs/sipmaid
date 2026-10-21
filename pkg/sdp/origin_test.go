package sdp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseOrigin(t *testing.T) {
	o, ok := ParseOrigin([]byte("v=0\r\no=jdoe  2890844526 2890842807 IN IP6 ::1\r\ns=-\r\n"))
	require.True(t, ok)
	assert.Equal(t, Origin{Username: "jdoe", ID: 2890844526, Version: 2890842807, NetType: "IN", AddrType: "IP6", Address: "::1"}, o)
	assert.Equal(t, "o=jdoe 2890844526 2890842807 IN IP6 ::1", o.String())

	for name, body := range map[string]string{
		"none":          "v=0\r\ns=-\r\n",
		"five fields":   "v=0\r\no=- 1 1 IN IP4\r\n",
		"seven fields":  "v=0\r\no=- 1 1 IN IP4 127.0.0.1 x\r\n",
		"not a number":  "v=0\r\no=- abc 1 IN IP4 127.0.0.1\r\n",
		"out of range":  "v=0\r\no=- 18446744073709551616 1 IN IP4 127.0.0.1\r\n",
		"under m=":      "v=0\r\nm=audio 1 RTP/AVP 0\r\no=- 1 1 IN IP4 127.0.0.1\r\n",
		"second one ok": "v=0\r\no=- x 1 IN IP4 127.0.0.1\r\no=- 1 1 IN IP4 127.0.0.1\r\n",
	} {
		_, ok := ParseOrigin([]byte(body))
		assert.False(t, ok, name)
	}
}

func TestEditOrigin(t *testing.T) {
	in := []byte("v=0\no=- 1 1 IN IP4 127.0.0.1\n\nm=audio 1 RTP/AVP 0\n")
	out := EditOrigin(in, func(o *Origin) { o.Version++; o.Address = "203.0.113.9" })
	assert.Equal(t, "v=0\r\no=- 1 2 IN IP4 203.0.113.9\r\nm=audio 1 RTP/AVP 0\r\n", string(out))
	bad := []byte("v=0\no=- 1 1 IN IP4\n")
	assert.Equal(t, bad, EditOrigin(bad, func(o *Origin) { o.Version++ }), "a malformed o= line leaves the body as it was")
}
