package assert

import (
	"testing"

	"github.com/46labs/sipmaid/pkg/types"
)

func TestBodyContentAbsent(t *testing.T) {
	sdp := "v=0\r\nm=audio 4000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"
	tests := []struct {
		name    string
		value   string
		content string
		pass    bool
	}{
		{"attribute stripped", "a=fingerprint", sdp, true},
		{"attribute present", "a=rtpmap", sdp, false},
		{"empty body with no value", "", "", true},
		{"body with no value", "", sdp, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rule := types.AssertRule{Domain: types.AssertBody, Subject: "content", Operator: types.AssertAbsent, Value: tt.value}
			got := EvaluateBody(rule, "application/sdp", tt.content)
			if got.Passed != tt.pass {
				t.Fatalf("absent %q on %q: passed=%v (%s), want %v", tt.value, tt.content, got.Passed, got.Error, tt.pass)
			}
		})
	}
}
