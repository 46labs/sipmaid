package assert

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/types"
)

func mediaSDP(conn, port, mediaConn string) []byte {
	s := "v=0\r\no=- 1 1 IN IP4 " + conn + "\r\ns=-\r\n"
	if conn != "" {
		s += "c=IN IP4 " + conn + "\r\n"
	}
	s += "t=0 0\r\nm=audio " + port + " RTP/SAVP 0\r\n"
	if mediaConn != "" {
		s += "c=IN IP4 " + mediaConn + "\r\n"
	}
	return []byte(s + "a=rtpmap:0 PCMU/8000\r\na=inactive\r\n")
}

func TestSDPMediaStable(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "media", Operator: types.AssertStable}
	was := mediaSDP("192.0.2.10", "40000", "")
	for _, tc := range []struct {
		name string
		body []byte
		pass bool
	}{
		{"same address and port, another direction", mediaSDP("192.0.2.10", "40000", ""), true},
		{"the address on the media section instead", mediaSDP("", "40000", "192.0.2.10"), true},
		{"a new port", mediaSDP("192.0.2.10", "40002", ""), false},
		{"a new session address", mediaSDP("192.0.2.11", "40000", ""), false},
		{"a media address overriding the session's", mediaSDP("192.0.2.10", "40000", "192.0.2.12"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := EvaluateSDPMediaStable(rule, "application/sdp", tc.body, "application/sdp", was)
			assert.Equal(t, tc.pass, res.Passed, res.Error)
		})
	}
	t.Run("no earlier SDP", func(t *testing.T) {
		res := EvaluateSDPMediaStable(rule, "application/sdp", was, "", nil)
		assert.False(t, res.Passed)
		assert.Contains(t, res.Error, "no earlier SDP")
	})
	t.Run("no SDP now", func(t *testing.T) {
		assert.False(t, EvaluateSDPMediaStable(rule, "", nil, "application/sdp", was).Passed)
	})
	t.Run("only stable", func(t *testing.T) {
		eq := rule
		eq.Operator = types.AssertEquals
		assert.False(t, EvaluateSDPMediaStable(eq, "application/sdp", was, "application/sdp", was).Passed)
	})
}
