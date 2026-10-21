package sdp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const browserOffer = "v=0\r\n" +
	"o=- 1 1 IN IP4 127.0.0.1\r\n" +
	"s=-\r\n" +
	"t=0 0\r\n" +
	"a=group:BUNDLE 0 1\r\n" +
	"m=audio 40000 UDP/TLS/RTP/SAVPF 0 101\r\n" +
	"c=IN IP4 127.0.0.1\r\n" +
	"a=rtpmap:0 PCMU/8000\r\n" +
	"a=mid:0\r\n" +
	"a=sendrecv\r\n" +
	"m=video 40000 UDP/TLS/RTP/SAVPF 97\r\n" +
	"c=IN IP4 127.0.0.1\r\n" +
	"a=rtpmap:97 VP8/90000\r\n" +
	"a=mid:1\r\n" +
	"a=recvonly\r\n"

func TestSplitJoin(t *testing.T) {
	session, sections := Split([]byte(browserOffer))
	assert.Equal(t, []string{"v=0", "o=- 1 1 IN IP4 127.0.0.1", "s=-", "t=0 0", "a=group:BUNDLE 0 1"}, session)
	require.Len(t, sections, 2)
	assert.Equal(t, "audio", sections[0].Media())
	assert.Equal(t, "40000", sections[0].Port())
	assert.Equal(t, "UDP/TLS/RTP/SAVPF", sections[0].Proto())
	assert.Equal(t, []string{"0", "101"}, sections[0].PTs())
	assert.Equal(t, "0", sections[0].Mid())
	assert.Equal(t, 1, sections[1].Index)
	assert.Equal(t, "video", sections[1].Media())
	assert.Equal(t, "1", sections[1].Mid())
	assert.Equal(t, browserOffer, string(Join(session, sections)), "round trip")

	t.Run("LF, blank lines and trailing spaces are dropped", func(t *testing.T) {
		session, sections := Split([]byte("v=0\n\nm=audio 1 RTP/AVP 0 \na=sendonly \n\n"))
		assert.Equal(t, []string{"v=0"}, session)
		require.Len(t, sections, 1)
		assert.Equal(t, "audio 1 RTP/AVP 0", sections[0].Line)
		assert.Equal(t, []string{"a=sendonly"}, sections[0].Attrs)
	})
	t.Run("SetPTs keeps media, port and profile", func(t *testing.T) {
		s := Section{Line: "audio 1 RTP/AVP 0 8"}
		s.SetPTs([]string{"8"})
		assert.Equal(t, "audio 1 RTP/AVP 8", s.Line)
		s.SetPTs(nil)
		assert.Equal(t, "audio 1 RTP/AVP", s.Line)
		short := Section{Line: "audio"}
		short.SetPTs([]string{"0"})
		assert.Equal(t, "audio", short.Line)
	})
}

func TestAudio(t *testing.T) {
	_, sections := Split([]byte("v=0\r\nm=video 2 RTP/AVP 97\r\nm=audio 0/2 RTP/AVP 0\r\nm=audio 4/2 RTP/AVP 8\r\n"))
	audio, ok := Audio(sections)
	require.True(t, ok)
	assert.Equal(t, "4", audio.Port(), "the first audio section with a port, the port count aside")
	_, ok = Audio(sections[:2])
	assert.False(t, ok, "a declined section is not the audio section")
}

func TestScopeAndHas(t *testing.T) {
	body := []byte("v=0\r\na=rtcp-mux\r\nm=video 2 RTP/AVP 97\r\na=ice-ufrag:v\r\nm=audio 4 RTP/AVP 8\r\na=ice-ufrag:a\r\n")
	assert.Equal(t, []string{"v=0", "a=rtcp-mux", "a=ice-ufrag:a"}, Scope(body))
	assert.True(t, Has(body, "a=rtcp-mux"), "session level")
	assert.False(t, Has(body, "a=ice-ufrag:v"), "another section's")

	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"present_lf", "m=audio 5000 RTP/AVP 0\na=rtpmap:0 PCMU/8000\na=rtcp-mux\n", true},
		{"present_crlf", "m=audio 5000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=rtcp-mux\r\n", true},
		{"present_first_line", "a=rtcp-mux\nm=audio 5000 RTP/AVP 0\n", true},
		{"absent", "m=audio 5000 RTP/AVP 0\na=rtpmap:0 PCMU/8000\n", false},
		{"empty_body", "", false},
		{"comment_lookalike", "a=fmtp:0 rtcp-mux\n", false},
		{"substring_not_anchored", "a=rtcp-muxnope\n", false},
		{"different_attribute", "a=rtcp-fb:* nack\n", false},
		{"prefix_only", "a=rtcp\n", false},
		{"under video only", "m=audio 5000 RTP/AVP 0\nm=video 5002 RTP/AVP 97\na=rtcp-mux\n", false},
	} {
		assert.Equal(t, tc.want, Has([]byte(tc.body), "a=rtcp-mux"), tc.name)
	}
}

func TestEditAudio(t *testing.T) {
	in := []byte("v=0\no=- 1 1 IN IP4 127.0.0.1\n\nm=audio 0 RTP/AVP 0\nm=audio 4 RTP/AVP 8 \na=sendrecv\n")
	out := EditAudio(in, func(s *Section) { s.Attrs = append(s.Attrs, "a=rtcp-mux") })
	assert.Equal(t, "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\nm=audio 0 RTP/AVP 0\r\nm=audio 4 RTP/AVP 8\r\na=sendrecv\r\na=rtcp-mux\r\n", string(out), "CRLF, blank lines dropped, the live section edited")
	none := []byte("v=0\nm=video 2 RTP/AVP 97\n")
	assert.Equal(t, none, EditAudio(none, func(s *Section) { s.Attrs = nil }), "no audio section: as it was")
}

func TestAudioOnly(t *testing.T) {
	audio, mid, removed := AudioOnly([]byte(browserOffer))
	require.Len(t, removed, 1)
	assert.Equal(t, "video", removed[0].Media())
	assert.Equal(t, "0", mid)
	s := string(audio)
	assert.NotContains(t, s, "m=video")
	assert.NotContains(t, s, "a=recvonly")
	assert.Contains(t, s, "m=audio 40000 UDP/TLS/RTP/SAVPF 0 101\r\n")
	assert.Contains(t, s, "a=group:BUNDLE 0 1\r\n", "session part untouched")

	t.Run("audio only is returned as is", func(t *testing.T) {
		in := []byte("v=0\r\nm=audio 1 RTP/AVP 0\r\na=sendrecv\r\n")
		out, mid, removed := AudioOnly(in)
		assert.Nil(t, removed)
		assert.Empty(t, mid)
		assert.Equal(t, in, out)
	})
	t.Run("video first keeps the audio section", func(t *testing.T) {
		in := "v=0\r\nm=video 2 RTP/AVP 97\r\na=mid:0\r\nm=audio 1 RTP/AVP 0\r\na=mid:1\r\n"
		out, mid, removed := AudioOnly([]byte(in))
		require.Len(t, removed, 1)
		assert.Equal(t, 0, removed[0].Index)
		assert.Equal(t, "1", mid)
		assert.Equal(t, "v=0\r\nm=audio 1 RTP/AVP 0\r\na=mid:1\r\n", string(out))
	})
	t.Run("second audio section is removed too", func(t *testing.T) {
		in := "v=0\r\nm=audio 1 RTP/AVP 0\r\nm=audio 3 RTP/AVP 8\r\n"
		out, _, removed := AudioOnly([]byte(in))
		require.Len(t, removed, 1)
		assert.Equal(t, "3", removed[0].Port())
		assert.Equal(t, "v=0\r\nm=audio 1 RTP/AVP 0\r\n", string(out))
	})
	t.Run("a declined audio section is removed with the rest", func(t *testing.T) {
		in := "v=0\r\nm=audio 0 RTP/AVP 0\r\nm=audio 3 RTP/AVP 8\r\n"
		out, _, removed := AudioOnly([]byte(in))
		require.Len(t, removed, 1)
		assert.Equal(t, "0", removed[0].Port())
		assert.Equal(t, "v=0\r\nm=audio 3 RTP/AVP 8\r\n", string(out))
	})
	t.Run("a declined audio section alone is kept", func(t *testing.T) {
		in := "v=0\r\nm=audio 0 RTP/AVP 0\r\na=mid:0\r\nm=video 2 RTP/AVP 97\r\n"
		out, mid, removed := AudioOnly([]byte(in))
		require.Len(t, removed, 1)
		assert.Equal(t, "video", removed[0].Media())
		assert.Equal(t, "0", mid)
		assert.Equal(t, "v=0\r\nm=audio 0 RTP/AVP 0\r\na=mid:0\r\n", string(out))
		only := []byte("v=0\r\nm=audio 0 RTP/AVP 0\r\n")
		out, _, removed = AudioOnly(only)
		assert.Nil(t, removed)
		assert.Equal(t, only, out)
	})
	t.Run("empty body", func(t *testing.T) {
		out, mid, removed := AudioOnly(nil)
		assert.Nil(t, removed)
		assert.Empty(t, mid)
		assert.Nil(t, out)
	})
}

func TestDeclinedAndMerge(t *testing.T) {
	_, _, removed := AudioOnly([]byte(browserOffer))
	declined := Declined(removed)
	require.Len(t, declined, 1)
	assert.Equal(t, "video 0 UDP/TLS/RTP/SAVPF 97", declined[0].Line)
	assert.Equal(t, []string{"a=mid:1"}, declined[0].Attrs)

	answer := "v=0\r\no=- 2 2 IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio 50000 UDP/TLS/RTP/SAVPF 0\r\na=sendrecv\r\n"
	merged := string(Merge([]byte(answer), declined))
	assert.Equal(t, answer+"m=video 0 UDP/TLS/RTP/SAVPF 97\r\na=mid:1\r\n", merged)

	t.Run("offered order is kept", func(t *testing.T) {
		first := Declined([]Section{{Index: 0, Line: "video 9 RTP/AVP 97"}})
		merged := string(Merge([]byte("v=0\r\nm=audio 1 RTP/AVP 0\r\n"), first))
		assert.Equal(t, "v=0\r\nm=video 0 RTP/AVP 97\r\nm=audio 1 RTP/AVP 0\r\n", merged)
	})
	t.Run("no mid, no attributes", func(t *testing.T) {
		d := Declined([]Section{{Index: 1, Line: "video 9 RTP/AVP 97", Attrs: []string{"a=recvonly"}}})
		assert.Empty(t, d[0].Attrs)
	})
	t.Run("nothing to merge", func(t *testing.T) {
		in := []byte("v=0\r\nm=audio 1 RTP/AVP 0\r\n")
		assert.Equal(t, in, Merge(in, nil))
	})
	t.Run("index past the count still lands", func(t *testing.T) {
		merged := string(Merge([]byte("v=0\r\nm=audio 1 RTP/AVP 0\r\n"), []Section{{Index: 5, Line: "video 0 RTP/AVP 97"}}))
		assert.Equal(t, "v=0\r\nm=audio 1 RTP/AVP 0\r\nm=video 0 RTP/AVP 97\r\n", merged)
	})
}

// TestDeclinedAudio: an offer whose only audio section has port 0 is answered
// with that section declined, its mid kept, at the audio section's position.
func TestDeclinedAudio(t *testing.T) {
	offer := []byte("v=0\r\no=- 1 1 IN IP4 10.0.0.1\r\ns=-\r\nt=0 0\r\n" +
		"m=audio 0 RTP/AVP 0 8\r\na=mid:a\r\na=rtpmap:0 PCMU/8000\r\n" +
		"m=video 9 RTP/AVP 97\r\na=mid:v\r\n")
	offered, ok := DeclinedAudio(offer)
	require.True(t, ok)
	assert.Equal(t, "audio 0 RTP/AVP 0 8", offered.Line)

	_, live := DeclinedAudio([]byte("v=0\r\nm=audio 4000 RTP/AVP 0\r\n"))
	assert.False(t, live, "a live audio section is not declined")
	_, none := DeclinedAudio([]byte("v=0\r\nm=video 9 RTP/AVP 97\r\n"))
	assert.False(t, none, "no audio section")

	answer := DeclineAudio([]byte("v=0\r\no=- 2 2 IN IP4 10.0.0.2\r\ns=-\r\nt=0 0\r\n"+
		"m=audio 5000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=sendrecv\r\n"), offered)
	assert.Equal(t, "v=0\r\no=- 2 2 IN IP4 10.0.0.2\r\ns=-\r\nt=0 0\r\nm=audio 0 RTP/AVP 0 8\r\na=mid:a\r\n", string(answer))
	body := []byte("v=0\r\nm=video 9 RTP/AVP 97\r\n")
	assert.Equal(t, body, DeclineAudio(body, offered), "a body without audio is unchanged")
}
