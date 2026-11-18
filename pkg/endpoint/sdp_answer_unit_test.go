package endpoint

import (
	"net"
	"testing"

	"github.com/emiago/diago/media"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestBuildLocalSDPDeclinesPerDialog: an answer declines the sections of
// the offer received on its own dialog at their offered position; an offer
// carries none.
func TestBuildLocalSDPDeclinesPerDialog(t *testing.T) {
	t.Parallel()

	sess, err := media.NewMediaSession(net.IPv4(127, 0, 0, 1), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close() })
	d := &Diago{}
	c := callWithMedia(t, sess)
	a, b := dialog.NewState("a"), dialog.NewState("b")
	d.noteInboundSDP(c, a, []byte("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n"+
		"m=video 9 RTP/AVP 97\r\na=mid:v\r\na=recvonly\r\n"+
		"m=audio 9 RTP/AVP 0\r\na=mid:a\r\n"), false)
	d.noteInboundSDP(c, b, []byte("v=0\r\no=- 2 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n"+
		"m=audio 9 RTP/AVP 0\r\na=mid:0\r\n"+
		"m=video 9 RTP/AVP 97\r\na=mid:1\r\na=recvonly\r\n"+
		"m=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\na=mid:2\r\n"), false)

	tests := []struct {
		name  string
		call  *call
		role  SDPRole
		ds    *dialog.State
		lines []string // m= lines without the prefix; "" is this call's own audio
		mids  []string // the audio mid is only repeated on a WebRTC leg
	}{
		{"video first", c, SDPRoleAnswer, a, []string{"video 0 RTP/AVP 97", ""}, []string{"v", ""}},
		{"audio first", c, SDPRoleAnswer, b, []string{"", "video 0 RTP/AVP 97", "application 0 UDP/DTLS/SCTP webrtc-datachannel"}, []string{"", "1", "2"}},
		{"unknown dialog answers the latest offer", c, SDPRoleAnswer, dialog.NewState("c"), []string{"", "video 0 RTP/AVP 97", "application 0 UDP/DTLS/SCTP webrtc-datachannel"}, nil},
		{"offer adds nothing", c, SDPRoleOffer, b, []string{""}, nil},
		{"nothing noted", callWithMedia(t, sess), SDPRoleAnswer, a, []string{""}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := d.buildLocalSDP(tt.call, types.Step{}, tt.role, tt.ds)
			require.NoError(t, err)
			_, sections := sdp.Split(body)
			require.Len(t, sections, len(tt.lines), "%s", body)
			for i, s := range sections {
				if tt.lines[i] == "" {
					assert.Equal(t, "audio", s.Media())
				} else {
					assert.Equal(t, tt.lines[i], s.Line)
				}
				if tt.mids != nil {
					assert.Equal(t, tt.mids[i], s.Mid())
				}
			}
		})
	}
}

// TestBuildLocalSDPAnswersDeclinedAudio: an offer whose audio section is
// declined gets port 0 back (RFC 3264 §6), with its other sections declined
// at their positions.
func TestBuildLocalSDPAnswersDeclinedAudio(t *testing.T) {
	t.Parallel()

	sess, err := media.NewMediaSession(net.IPv4(127, 0, 0, 1), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close() })
	d := &Diago{}
	c := callWithMedia(t, sess)
	ds := dialog.NewState("a")
	d.noteInboundSDP(c, ds, []byte("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n"+
		"m=video 9 RTP/AVP 97\r\na=mid:v\r\n"+
		"m=audio 0 RTP/AVP 0 8\r\na=mid:a\r\n"), false)

	body, err := d.buildLocalSDP(c, types.Step{}, SDPRoleAnswer, ds)
	require.NoError(t, err)
	_, sections := sdp.Split(body)
	require.Len(t, sections, 2, "%s", body)
	assert.Equal(t, "video 0 RTP/AVP 97", sections[0].Line)
	assert.Equal(t, "audio 0 RTP/AVP 0 8", sections[1].Line)
	assert.Equal(t, "a", sections[1].Mid())
}
