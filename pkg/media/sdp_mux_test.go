package media_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/media"
)

// hasSDPRTCPMux is exercised indirectly via the rtcp_mux_negotiated
// evaluator (which is the only intended caller); these tests pin the
// SDP-body discrimination directly via the exported helper so the
// false-positive surface is auditable.

func TestHasSDPRTCPMux_LineAnchored(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body []byte
		want bool
	}{
		{"present_lf", []byte("m=audio 5000 RTP/AVP 0\na=rtpmap:0 PCMU/8000\na=rtcp-mux\n"), true},
		{"present_crlf", []byte("m=audio 5000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=rtcp-mux\r\n"), true},
		{"present_first_line", []byte("a=rtcp-mux\nm=audio 5000 RTP/AVP 0\n"), true},
		{"absent", []byte("m=audio 5000 RTP/AVP 0\na=rtpmap:0 PCMU/8000\n"), false},
		{"empty_body", []byte(""), false},
		{"nil_body", nil, false},
		{"comment_lookalike", []byte("a=fmtp:0 rtcp-mux\n"), false}, // not the attribute we want
		{"substring_not_anchored", []byte("a=rtcp-muxnope\n"), false},
		{"different_attribute", []byte("a=rtcp-fb:* nack\n"), false},
		{"prefix_only", []byte("a=rtcp\n"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := media.HasSDPRTCPMux(c.body)
			assert.Equal(t, c.want, got, "input: %q", string(c.body))
		})
	}
}
