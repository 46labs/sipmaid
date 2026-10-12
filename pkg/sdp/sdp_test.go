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
	assert.Equal(t, "0", sections[0].Mid())
	assert.Equal(t, 1, sections[1].Index)
	assert.Equal(t, "video", sections[1].Media())
	assert.Equal(t, "1", sections[1].Mid())
	assert.Equal(t, browserOffer, string(Join(session, sections)), "round trip")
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
