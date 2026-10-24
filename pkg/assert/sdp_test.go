package assert

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/types"
)

const audioOnlyAnswer = "v=0\r\nt=0 0\r\nm=audio 50000 UDP/TLS/RTP/SAVPF 0\r\na=sendrecv\r\n"

func TestSDPDirectionReadsTheAudioSection(t *testing.T) {
	rule := func(value string) types.AssertRule {
		return types.AssertRule{Domain: types.AssertSDP, Subject: "direction", Operator: types.AssertEquals, Value: value}
	}
	tests := []struct {
		name string
		sdp  string
		want string
	}{
		{"audio then recvonly video", audioOnlyAnswer + "m=video 50000 UDP/TLS/RTP/SAVPF 97\r\na=recvonly\r\n", "sendrecv"},
		{"video first", "v=0\r\nm=video 9 RTP/AVP 97\r\na=inactive\r\nm=audio 1 RTP/AVP 0\r\na=sendonly\r\n", "sendonly"},
		{"session level is the default", "v=0\r\na=inactive\r\nm=audio 1 RTP/AVP 0\r\n", "inactive"},
		{"audio level overrides session level", "v=0\r\na=inactive\r\nm=audio 1 RTP/AVP 0\r\na=sendrecv\r\n", "sendrecv"},
		{"no attribute", "v=0\r\nm=audio 1 RTP/AVP 0\r\n", "sendrecv"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := EvaluateSDP(rule(tt.want), []byte(tt.sdp))
			assert.True(t, r.Passed, r.Error)
		})
	}
}

func TestSDPVideo(t *testing.T) {
	declined := audioOnlyAnswer + "m=video 0 UDP/TLS/RTP/SAVPF 97\r\na=mid:1\r\n"
	accepted := audioOnlyAnswer + "m=video 50000 UDP/TLS/RTP/SAVPF 97\r\na=mid:1\r\na=sendonly\r\n"
	rule := func(op types.AssertOp, value string) types.AssertRule {
		return types.AssertRule{Domain: types.AssertSDP, Subject: "video", Operator: op, Value: value}
	}
	tests := []struct {
		name string
		rule types.AssertRule
		sdp  string
		pass bool
		err  string
	}{
		{"declined", rule(types.AssertEquals, "declined"), declined, true, ""},
		{"accepted is not declined", rule(types.AssertEquals, "declined"), accepted, false, "port 50000"},
		{"no video is not declined", rule(types.AssertEquals, "declined"), audioOnlyAnswer, false, "no m=video"},
		{"present", rule(types.AssertPresent, ""), accepted, true, ""},
		{"present when declined", rule(types.AssertPresent, ""), declined, true, ""},
		{"present without video", rule(types.AssertPresent, ""), audioOnlyAnswer, false, "no m=video"},
		{"absent", rule(types.AssertAbsent, ""), audioOnlyAnswer, true, ""},
		{"absent with video", rule(types.AssertAbsent, ""), declined, false, "expected absent"},
		{"unknown value", rule(types.AssertEquals, "accepted"), accepted, false, "unsupported video value"},
		{"unknown operator", rule(types.AssertContains, "x"), accepted, false, "unsupported operator"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := EvaluateSDP(tt.rule, []byte(tt.sdp))
			assert.Equal(t, tt.pass, r.Passed, r.Error)
			if tt.err != "" {
				assert.Contains(t, r.Error, tt.err)
			}
		})
	}
}

// TestSDPICELite: a=ice-lite counts at session or media level.
func TestSDPICELite(t *testing.T) {
	media := "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=audio 4000 RTP/AVP 0\r\na=ice-lite\r\n"
	session := "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\na=ice-lite\r\nm=audio 4000 RTP/AVP 0\r\n"
	none := "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=audio 4000 RTP/AVP 0\r\n"
	rule := func(op types.AssertOp) types.AssertRule {
		return types.AssertRule{Domain: types.AssertSDP, Subject: "ice-lite", Operator: op}
	}
	for _, body := range []string{media, session} {
		assert.True(t, EvaluateSDP(rule(types.AssertPresent), []byte(body)).Passed, body)
		assert.False(t, EvaluateSDP(rule(types.AssertAbsent), []byte(body)).Passed, body)
	}
	res := EvaluateSDP(rule(types.AssertAbsent), []byte(none))
	assert.True(t, res.Passed)
	assert.Empty(t, res.Actual)
	for _, malformed := range []string{"a=ice-litefoo", "a=ice-lite:garbage"} {
		body := []byte(strings.Replace(media, "a=ice-lite", malformed, 1))
		assert.False(t, EvaluateSDP(rule(types.AssertPresent), body).Passed, malformed)
	}
}
