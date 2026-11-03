package endpoint

import (
	"net"
	"testing"

	"github.com/emiago/diago/media"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdoptOfferPayloadTypes(t *testing.T) {
	offer := func(lines ...string) []byte {
		return desc(append([]string{"v=0", "o=- 1 1 IN IP4 10.0.0.1", "s=-", "c=IN IP4 10.0.0.1", "t=0 0"}, lines...)...)
	}
	speex := media.Codec{Name: "speex", PayloadType: 102, SampleRate: 8000, NumChannels: 1}
	pts := func(codecs []media.Codec) map[string]uint8 {
		out := map[string]uint8{}
		for _, c := range codecs {
			out[c.Name] = c.PayloadType
		}
		return out
	}
	for _, tc := range []struct {
		name  string
		local []media.Codec
		offer []byte
		want  map[string]uint8
	}{
		{name: "opus on the offer's type",
			local: []media.Codec{media.CodecAudioOpus, media.CodecTelephoneEvent8000},
			offer: offer("m=audio 4000 RTP/AVP 0 102 101", "a=rtpmap:102 opus/48000/2", "a=rtpmap:101 telephone-event/8000"),
			want:  map[string]uint8{"opus": 102, "telephone-event": 101}},
		{name: "telephone-event on the offer's type",
			local: []media.Codec{media.CodecAudioUlaw, media.CodecTelephoneEvent8000},
			offer: offer("m=audio 4000 RTP/AVP 0 96", "a=rtpmap:96 telephone-event/8000"),
			want:  map[string]uint8{"PCMU": 0, "telephone-event": 96}},
		{name: "the offer's spelling",
			local: []media.Codec{media.CodecAudioOpus},
			offer: offer("m=audio 4000 RTP/AVP 111", "a=rtpmap:111 OPUS/48000/2"),
			want:  map[string]uint8{"OPUS": 111}},
		{name: "a codec on another clock keeps its type",
			local: []media.Codec{media.CodecAudioOpus, media.CodecTelephoneEvent8000},
			offer: offer("m=audio 4000 RTP/AVP 103", "a=rtpmap:103 telephone-event/48000"),
			want:  map[string]uint8{"opus": 96, "telephone-event": 101}},
		{name: "a codec the offer lacks moves off a type the offer uses",
			local: []media.Codec{media.CodecAudioOpus, speex},
			offer: offer("m=audio 4000 RTP/AVP 102", "a=rtpmap:102 opus/48000/2"),
			want:  map[string]uint8{"opus": 102, "speex": 96}},
		{name: "a static codec keeps its type",
			local: []media.Codec{media.CodecAudioUlaw},
			offer: offer("m=audio 4000 RTP/AVP 97", "a=rtpmap:97 PCMU/8000"),
			want:  map[string]uint8{"PCMU": 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := append([]media.Codec(nil), tc.local...)
			sess := &media.MediaSession{Codecs: local}
			adoptOfferPayloadTypes(sess, tc.offer)
			assert.Equal(t, tc.want, pts(sess.Codecs))
			assert.Equal(t, tc.local, local, "the slice a fork may share is not edited")
		})
	}
	adoptOfferPayloadTypes(nil, offer("m=audio 4000 RTP/AVP 0"))
}

// diago answers opus offered on 102 once the type is adopted, and none
// before (pee #1339).
func TestAnswerRemoteSDPDynamicType(t *testing.T) {
	offer := desc("v=0", "o=- 1 1 IN IP4 127.0.0.1", "s=-", "c=IN IP4 127.0.0.1", "t=0 0",
		"m=audio 40000 RTP/AVP 102 101", "a=rtpmap:102 opus/48000/2", "a=rtpmap:101 telephone-event/8000")
	newSess := func() *media.MediaSession {
		sess, err := media.NewMediaSession(net.IPv4(127, 0, 0, 1), 0)
		require.NoError(t, err)
		t.Cleanup(func() { _ = sess.Close() })
		sess.Codecs = []media.Codec{media.CodecAudioOpus, media.CodecTelephoneEvent8000}
		return sess
	}

	before := newSess()
	require.NoError(t, remoteSDP(before, offer))
	assert.NotContains(t, string(before.LocalSDP()), "opus", "diago alone answers telephone-event only")

	after := newSess()
	require.NoError(t, answerRemoteSDP(after, offer))
	answer := string(after.LocalSDP())
	assert.Contains(t, answer, "a=rtpmap:102 opus/48000/2")
	assert.Equal(t, "opus", media.CodecAudioFromSession(after).Name)
}
