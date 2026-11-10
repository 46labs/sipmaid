package endpoint

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestCheckICERestart: a plain ICE leg keeps its pair; a later description
// with another ufrag, or none, fails it with the reason.
func TestCheckICERestart(t *testing.T) {
	t.Parallel()

	desc := func(ufrag string) []byte {
		s := "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 0\r\na=rtcp-mux\r\n"
		if ufrag != "" {
			s += "a=ice-ufrag:" + ufrag + "\r\na=ice-pwd:0123456789abcdefghijkl\r\na=candidate:1 1 udp 1 127.0.0.1 4000 typ host\r\n"
		}
		return []byte(s)
	}
	for _, tt := range []struct {
		name    string
		leg     *webrtcLeg
		body    []byte
		wantErr string
	}{
		{"same credentials", &webrtcLeg{plain: true, started: true, remoteUfrag: "abcd"}, desc("abcd"), ""},
		{"a restart", &webrtcLeg{plain: true, started: true, remoteUfrag: "abcd"}, desc("wxyz"), "restarted ICE"},
		{"ICE dropped", &webrtcLeg{plain: true, started: true, remoteUfrag: "abcd"}, desc(""), "dropped ICE"},
		{"not started yet", &webrtcLeg{plain: true}, desc("wxyz"), ""},
		{"a WebRTC leg", &webrtcLeg{started: true, remoteUfrag: "abcd"}, desc("wxyz"), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.leg.done = make(chan struct{})
			(&Diago{}).checkICERestart(&call{webrtc: tt.leg}, SDPRoleOffer, tt.body)
			if tt.wantErr == "" {
				assert.NoError(t, tt.leg.err)
				return
			}
			if assert.Error(t, tt.leg.err) {
				assert.True(t, strings.Contains(tt.leg.err.Error(), tt.wantErr), tt.leg.err.Error())
			}
		})
	}
	// An OPTIONS capability body without ICE is not an offer or answer.
	leg := &webrtcLeg{plain: true, started: true, remoteUfrag: "abcd", done: make(chan struct{})}
	(&Diago{}).checkICERestart(&call{webrtc: leg}, SDPRoleNone, desc(""))
	assert.NoError(t, leg.err)
}
