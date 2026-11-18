package assert

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/types"
)

func originSDP(origin string) []byte {
	return []byte("v=0\r\n" + origin + "\r\ns=-\r\nc=IN IP4 192.0.2.10\r\nt=0 0\r\nm=audio 40000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n")
}

func originRule(op types.AssertOp) types.AssertRule {
	return types.AssertRule{Domain: types.AssertSDP, Subject: "origin", Operator: op}
}

func TestSDPOrigin(t *testing.T) {
	t.Parallel()

	was := originSDP("o=- 7 1 IN IP4 192.0.2.10")

	for _, tc := range []struct {
		name   string
		op     types.AssertOp
		origin string
		pass   bool
	}{
		{"same version", types.AssertSame, "o=- 7 1 IN IP4 192.0.2.10", true},
		{"same after a raise", types.AssertSame, "o=- 7 2 IN IP4 192.0.2.10", false},
		{"same after a drop", types.AssertSame, "o=- 7 0 IN IP4 192.0.2.10", false},
		{"next version", types.AssertNext, "o=- 7 2 IN IP4 192.0.2.10", true},
		{"next without a raise", types.AssertNext, "o=- 7 1 IN IP4 192.0.2.10", false},
		{"next raised by two", types.AssertNext, "o=- 7 3 IN IP4 192.0.2.10", false},
		{"another username", types.AssertSame, "o=fs 7 1 IN IP4 192.0.2.10", false},
		{"another session id", types.AssertNext, "o=- 8 2 IN IP4 192.0.2.10", false},
		{"another address", types.AssertSame, "o=- 7 1 IN IP4 192.0.2.11", false},
		{"another address type", types.AssertSame, "o=- 7 1 IN IP6 2001:db8::1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res := EvaluateSDPOrigin(originRule(tc.op), "application/sdp", originSDP(tc.origin), "application/sdp", was)
			assert.Equal(t, tc.pass, res.Passed, res.Error)
		})
	}

	t.Run("a failure names the versions", func(t *testing.T) {
		t.Parallel()

		res := EvaluateSDPOrigin(originRule(types.AssertNext), "application/sdp", originSDP("o=- 7 3 IN IP4 192.0.2.10"), "application/sdp", was)
		assert.Equal(t, "version 3 after 1, expected 2", res.Error)
		assert.Equal(t, "o=- 7 3 IN IP4 192.0.2.10", res.Actual)
	})
	t.Run("the largest version", func(t *testing.T) {
		t.Parallel()

		largest := originSDP("o=- 7 18446744073709551615 IN IP4 192.0.2.10")

		res := EvaluateSDPOrigin(originRule(types.AssertNext), "application/sdp", largest, "application/sdp", originSDP("o=- 7 18446744073709551614 IN IP4 192.0.2.10"))
		assert.True(t, res.Passed, res.Error)

		res = EvaluateSDPOrigin(originRule(types.AssertNext), "application/sdp", originSDP("o=- 7 0 IN IP4 192.0.2.10"), "application/sdp", largest)
		assert.False(t, res.Passed, "the version does not wrap to 0")
	})
	t.Run("multipart", func(t *testing.T) {
		t.Parallel()

		mp := "--b\r\nContent-Type: application/sdp\r\n\r\n" + string(was) + "\r\n--b--\r\n"

		res := EvaluateSDPOrigin(originRule(types.AssertSame), "multipart/mixed; boundary=b", []byte(mp), "application/sdp", was)
		assert.True(t, res.Passed, res.Error)
	})
	t.Run("no earlier SDP", func(t *testing.T) {
		t.Parallel()

		res := EvaluateSDPOrigin(originRule(types.AssertSame), "application/sdp", was, "", nil)
		assert.False(t, res.Passed)
		assert.Contains(t, res.Error, "no earlier SDP")
	})
	t.Run("no SDP now", func(t *testing.T) {
		t.Parallel()

		assert.False(t, EvaluateSDPOrigin(originRule(types.AssertSame), "", nil, "application/sdp", was).Passed)
	})
	t.Run("no o= line", func(t *testing.T) {
		t.Parallel()

		bare := []byte("v=0\r\ns=-\r\nc=IN IP4 192.0.2.10\r\nt=0 0\r\nm=audio 40000 RTP/AVP 0\r\n")

		res := EvaluateSDPOrigin(originRule(types.AssertSame), "application/sdp", bare, "application/sdp", was)
		assert.Equal(t, noOrigin, res.Error)

		res = EvaluateSDPOrigin(originRule(types.AssertSame), "application/sdp", was, "application/sdp", bare)
		assert.Equal(t, "earlier SDP: "+noOrigin, res.Error)
	})
	t.Run("only same and next", func(t *testing.T) {
		t.Parallel()

		res := EvaluateSDPOrigin(originRule(types.AssertEquals), "application/sdp", was, "application/sdp", was)
		assert.False(t, res.Passed)
		assert.Contains(t, res.Error, "unsupported operator")
	})
}
