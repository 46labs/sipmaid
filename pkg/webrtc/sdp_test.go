package webrtc

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// diagoOffer is the shape media.MediaSession.LocalSDP produces with
// SecureRTP == 2 (media_session.go generateSDPForAudio).
const diagoOffer = "v=0\r\n" +
	"o=- 1 1 IN IP4 127.0.0.1\r\n" +
	"s=Sip Go Media\r\n" +
	"c=IN IP4 127.0.0.1\r\n" +
	"t=0 0\r\n" +
	"m=audio 40000 UDP/TLS/RTP/SAVP 0 8 101\r\n" +
	"a=rtpmap:0 PCMU/8000\r\n" +
	"a=rtpmap:8 PCMA/8000\r\n" +
	"a=rtpmap:101 telephone-event/8000\r\n" +
	"a=fmtp:101 0-16\r\n" +
	"a=ptime:20\r\n" +
	"a=maxptime:20\r\n" +
	"a=sendrecv\r\n" +
	"a=setup:actpass\r\n" +
	"a=connection:new\r\n" +
	"a=fingerprint:SHA-256 AB:CD\r\n"

var local = Local{Ufrag: "uf", Pwd: "pw", Candidates: []string{
	"candidate:1 1 udp 2130706431 127.0.0.1 40000 typ host",
	"2 1 udp 2130706430 10.0.0.5 40000 typ host",
}}

func TestDecorate(t *testing.T) {
	out, err := Decorate([]byte(diagoOffer), local)
	require.NoError(t, err)
	s := string(out)
	assert.Contains(t, s, "m=audio 40000 UDP/TLS/RTP/SAVPF 0 8 101\r\n")
	assert.Contains(t, s, "t=0 0\r\na=group:BUNDLE 0\r\n")
	for _, want := range []string{
		"a=mid:0", "a=rtcp-mux", "a=ice-ufrag:uf", "a=ice-pwd:pw",
		"a=candidate:1 1 udp 2130706431 127.0.0.1 40000 typ host",
		"a=candidate:2 1 udp 2130706430 10.0.0.5 40000 typ host",
		"a=setup:actpass", "a=fingerprint:SHA-256 AB:CD",
	} {
		assert.Contains(t, s, want+"\r\n", want)
	}
	assert.NotContains(t, s, "UDP/TLS/RTP/SAVP ", "profile rewritten")
	assert.True(t, strings.HasSuffix(s, "\r\n"))
	// The decorated SDP is itself a valid remote description.
	r, err := ParseRemote(out)
	require.NoError(t, err)
	assert.Equal(t, "uf", r.Ufrag)
	assert.Len(t, r.Candidates, 2)
}

// TestDecorateVideo: the recvonly video section a browser adds, bundled on
// the audio port, with the DTLS and ICE attributes of the audio section
// repeated, and the audio section left as without video.
func TestDecorateVideo(t *testing.T) {
	withVideo := local
	withVideo.Video = true
	out, err := Decorate([]byte(diagoOffer), withVideo)
	require.NoError(t, err)
	s := string(out)
	assert.Contains(t, s, "t=0 0\r\na=group:BUNDLE 0 1\r\n")
	audio, video, ok := strings.Cut(s, "m=video ")
	require.True(t, ok, "video section")
	assert.NotContains(t, audio, "a=recvonly")
	assert.NotContains(t, audio, "VP8")
	assert.Contains(t, audio, "a=mid:0\r\n")
	assert.True(t, strings.HasPrefix(video, "40000 UDP/TLS/RTP/SAVPF 97\r\n"), "video on the audio port: %q", video)
	for _, want := range []string{
		"a=rtpmap:97 VP8/90000", "a=recvonly", "a=mid:1", "a=rtcp-mux",
		"a=setup:actpass", "a=fingerprint:SHA-256 AB:CD",
		"a=ice-ufrag:uf", "a=ice-pwd:pw",
		"a=candidate:1 1 udp 2130706431 127.0.0.1 40000 typ host",
		"a=candidate:2 1 udp 2130706430 10.0.0.5 40000 typ host",
	} {
		assert.Contains(t, video, want+"\r\n", want)
	}
	assert.NotContains(t, video, "m=", "one video section")
	assert.NotContains(t, video, "a=sendrecv")
	// The audio attributes still parse as the remote description.
	r, err := ParseRemote(out)
	require.NoError(t, err)
	assert.Equal(t, "uf", r.Ufrag)
	assert.Len(t, r.Candidates, 2)
	// Without video the offer is unchanged.
	plain, err := Decorate([]byte(diagoOffer), local)
	require.NoError(t, err)
	assert.NotContains(t, string(plain), "m=video")
	assert.Contains(t, string(plain), "a=group:BUNDLE 0\r\n")
}

// TestDecorateMid: an answer repeats the offered audio mid, and the BUNDLE
// group names only that section.
func TestDecorateMid(t *testing.T) {
	withMid := local
	withMid.Mid = "1"
	out, err := Decorate([]byte(diagoOffer), withMid)
	require.NoError(t, err)
	s := string(out)
	assert.Contains(t, s, "a=group:BUNDLE 1\r\n")
	assert.Contains(t, s, "a=mid:1\r\n")
	assert.NotContains(t, s, "a=mid:0")
}

func TestDecorateRefuses(t *testing.T) {
	tests := []struct {
		name string
		sdp  string
		l    Local
		want string
	}{
		{"plain rtp", strings.Replace(diagoOffer, "UDP/TLS/RTP/SAVP", "RTP/AVP", 1), local, "not DTLS-SRTP"},
		{"sdes", strings.Replace(diagoOffer, "UDP/TLS/RTP/SAVP", "RTP/SAVP", 1), local, "not DTLS-SRTP"},
		{"rtcp-range payload type", strings.Replace(diagoOffer, "0 8 101", "0 72", 1), local, "collides with RTCP"},
		{"pt 64", strings.Replace(diagoOffer, "0 8 101", "64", 1), local, "collides with RTCP"},
		{"pt 95", strings.Replace(diagoOffer, "0 8 101", "95", 1), local, "collides with RTCP"},
		{"no media", "v=0\r\nt=0 0\r\n", local, "no audio media section"},
		{"video", diagoOffer + "m=video 1 UDP/TLS/RTP/SAVPF 97\r\n", local, "unsupported media section"},
		{"no candidates", diagoOffer, Local{Ufrag: "u", Pwd: "p"}, "candidates missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Decorate([]byte(tt.sdp), tt.l)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

// rtpengineAnswer is the shape of an ICE-lite answer with rtcp-mux, as
// rtpengine and mediabridge send it.
const rtpengineAnswer = "v=0\r\n" +
	"o=- 1 2 IN IP4 127.0.0.1\r\n" +
	"s=rtpengine\r\n" +
	"t=0 0\r\n" +
	"a=ice-lite\r\n" +
	"m=audio 30002 UDP/TLS/RTP/SAVPF 0\r\n" +
	"c=IN IP4 127.0.0.1\r\n" +
	"a=rtpmap:0 PCMU/8000\r\n" +
	"a=sendrecv\r\n" +
	"a=rtcp-mux\r\n" +
	"a=setup:active\r\n" +
	"a=fingerprint:sha-256 11:22:33\r\n" +
	"a=ice-ufrag:abcd\r\n" +
	"a=ice-pwd:efghijklmnopqrstuvwxyz\r\n" +
	"a=candidate:foo 1 UDP 2130706431 127.0.0.1 30002 typ host\r\n"

func TestParseRemote(t *testing.T) {
	r, err := ParseRemote([]byte(rtpengineAnswer))
	require.NoError(t, err)
	assert.Equal(t, Remote{
		Ufrag: "abcd", Pwd: "efghijklmnopqrstuvwxyz", Fingerprint: "11:22:33", Setup: "active", RTCPMux: true, Lite: true,
		Candidates: []string{"foo 1 UDP 2130706431 127.0.0.1 30002 typ host"},
	}, r)
}

// plainOffer is a plain RTP offer from an rtcp_mux=true participant.
const plainOffer = "v=0\r\n" +
	"o=- 1 1 IN IP4 127.0.0.1\r\n" +
	"s=Sip Go Media\r\n" +
	"c=IN IP4 127.0.0.1\r\n" +
	"t=0 0\r\n" +
	"m=audio 40000 RTP/AVP 0 101\r\n" +
	"a=rtpmap:0 PCMU/8000\r\n" +
	"a=rtpmap:101 telephone-event/8000\r\n" +
	"a=sendrecv\r\n" +
	"a=rtcp-mux\r\n"

// TestDecorateICE: the ICE attributes go on the audio section and nothing
// WebRTC-only is added; the profile is kept.
func TestDecorateICE(t *testing.T) {
	out, err := DecorateICE([]byte(plainOffer), local)
	require.NoError(t, err)
	s := string(out)
	assert.Contains(t, s, "m=audio 40000 RTP/AVP 0 101\r\n")
	for _, want := range []string{"a=ice-ufrag:uf\r\n", "a=ice-pwd:pw\r\n", "a=candidate:"} {
		assert.Contains(t, s, want)
	}
	for _, not := range []string{"a=group:BUNDLE", "a=mid:", "a=fingerprint", "a=setup", "SAVP"} {
		assert.NotContains(t, s, not)
	}
	r, err := ParseRemoteICE(out)
	require.NoError(t, err, "a decorated description parses back")
	assert.Equal(t, "uf", r.Ufrag)
	assert.False(t, r.Lite)

	_, err = DecorateICE([]byte(plainOffer), Local{})
	assert.Error(t, err, "no credentials")
}

// TestParseRemoteICE: credentials, candidates and rtcp-mux are required; no
// DTLS attribute is.
func TestParseRemoteICE(t *testing.T) {
	r, err := ParseRemoteICE([]byte(strings.Replace(rtpengineAnswer, "UDP/TLS/RTP/SAVPF", "RTP/AVP", 1)))
	require.NoError(t, err)
	_, err = ParseRemoteICE([]byte(rtpengineAnswer))
	assert.ErrorContains(t, err, "UDP/TLS/RTP/SAVPF", "a secure profile is refused")
	assert.True(t, r.Lite)
	assert.Equal(t, "abcd", r.Ufrag)
	plain := strings.Replace(rtpengineAnswer, "UDP/TLS/RTP/SAVPF", "RTP/AVP", 1)
	for _, drop := range []string{"a=ice-ufrag:abcd\r\n", "a=ice-pwd:efghijklmnopqrstuvwxyz\r\n", "a=rtcp-mux\r\n", "a=candidate:foo 1 UDP 2130706431 127.0.0.1 30002 typ host\r\n"} {
		_, err := ParseRemoteICE([]byte(strings.Replace(plain, drop, "", 1)))
		assert.Error(t, err, "without %q", drop)
	}
}

func TestParseRemoteMissing(t *testing.T) {
	tests := []struct {
		name string
		drop string
		want string
	}{
		{"ufrag", "a=ice-ufrag:abcd\r\n", "a=ice-ufrag"},
		{"pwd", "a=ice-pwd:efghijklmnopqrstuvwxyz\r\n", "a=ice-pwd"},
		{"candidate", "a=candidate:foo 1 UDP 2130706431 127.0.0.1 30002 typ host\r\n", "a=candidate"},
		{"fingerprint", "a=fingerprint:sha-256 11:22:33\r\n", "a=fingerprint (SHA-256)"},
		{"setup", "a=setup:active\r\n", "a=setup"},
		{"rtcp-mux", "a=rtcp-mux\r\n", "a=rtcp-mux"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseRemote([]byte(strings.Replace(rtpengineAnswer, tt.drop, "", 1)))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
	t.Run("sha-1 fingerprint only", func(t *testing.T) {
		sdp := strings.Replace(rtpengineAnswer, "a=fingerprint:sha-256 11:22:33", "a=fingerprint:sha-1 44:55", 1)
		_, err := ParseRemote([]byte(sdp))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "SHA-256")
	})
	t.Run("another section cannot supply the audio attributes", func(t *testing.T) {
		stripped := strings.Replace(rtpengineAnswer, "a=ice-ufrag:abcd\r\n", "", 1)
		video := stripped + "m=video 30004 UDP/TLS/RTP/SAVPF 97\r\na=ice-ufrag:video\r\na=rtcp-mux\r\n"
		_, err := ParseRemote([]byte(video))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "a=ice-ufrag")
	})
	t.Run("session-level attributes count", func(t *testing.T) {
		moved := strings.Replace(rtpengineAnswer, "a=ice-ufrag:abcd\r\n", "", 1)
		moved = strings.Replace(moved, "a=ice-lite\r\n", "a=ice-lite\r\na=ice-ufrag:abcd\r\n", 1)
		r, err := ParseRemote([]byte(moved))
		require.NoError(t, err)
		assert.Equal(t, "abcd", r.Ufrag)
	})
	t.Run("bad setup", func(t *testing.T) {
		sdp := strings.Replace(rtpengineAnswer, "a=setup:active", "a=setup:holdconn", 1)
		_, err := ParseRemote([]byte(sdp))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "holdconn")
	})
}
