package endpoint

import (
	"net"
	"slices"
	"testing"

	"github.com/emiago/diago/media"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdoptOfferPayloadTypes(t *testing.T) {
	t.Parallel()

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

// TestAnswerRemoteSDPDynamicType: the answer to an offer on other dynamic
// types than diago's carries each codec on the offer's type under its own
// rtpmap, and so does the next offer this side makes (pee #1339).
func TestAnswerRemoteSDPDynamicType(t *testing.T) {
	t.Parallel()

	head := []string{"v=0", "o=- 1 1 IN IP4 127.0.0.1", "s=-", "c=IN IP4 127.0.0.1", "t=0 0"}
	pcmu := []media.Codec{media.CodecAudioUlaw, media.CodecTelephoneEvent8000}
	opus := []media.Codec{media.CodecAudioOpus, media.CodecTelephoneEvent8000}
	g722 := []media.Codec{codecAudioG722, media.CodecTelephoneEvent8000}
	for _, tc := range []struct {
		name          string
		local         []media.Codec
		offer         []string
		audio         string
		answer, never []string
	}{
		{name: "opus on 102", local: opus,
			offer: []string{"m=audio 40000 RTP/AVP 102 101", "a=rtpmap:102 opus/48000/2", "a=rtpmap:101 telephone-event/8000"},
			audio: "opus", answer: []string{"a=rtpmap:102 opus/48000/2", "a=fmtp:102 useinbandfec=0", "a=rtpmap:101 telephone-event/8000"}},
		{name: "telephone-event on 96", local: pcmu,
			offer: []string{"m=audio 40000 RTP/AVP 0 96", "a=rtpmap:96 telephone-event/8000"},
			audio: "PCMU", answer: []string{"a=rtpmap:96 telephone-event/8000", "a=fmtp:96 0-16"}, never: []string{"opus"}},
		{name: "opus on 101", local: opus,
			offer: []string{"m=audio 40000 RTP/AVP 101 102", "a=rtpmap:101 opus/48000/2", "a=rtpmap:102 telephone-event/8000"},
			audio: "opus", answer: []string{"a=rtpmap:101 opus/48000/2", "a=fmtp:101 useinbandfec=0", "a=rtpmap:102 telephone-event/8000", "a=fmtp:102 0-16"},
			never: []string{"a=rtpmap:101 telephone-event"}},
		{name: "upper-case telephone-event first", local: pcmu,
			offer: []string{"m=audio 40000 RTP/AVP 101 0", "a=rtpmap:101 TELEPHONE-EVENT/8000"},
			audio: "PCMU", answer: []string{"a=rtpmap:101 telephone-event/8000", "a=fmtp:101 0-16", "a=rtpmap:0 PCMU/8000"}},
		{name: "G.722 static with no rtpmap", local: g722,
			offer: []string{"m=audio 40000 RTP/AVP 9 101", "a=rtpmap:101 telephone-event/8000"},
			audio: "G722", answer: []string{"a=rtpmap:9 G722/8000"}},
		{name: "session-scoped g722", local: g722,
			offer: []string{"a=rtpmap:9 g722/8000", "m=audio 40000 RTP/AVP 9 101", "a=rtpmap:101 telephone-event/8000"},
			audio: "G722", answer: []string{"a=rtpmap:9 G722/8000"}},
		{name: "lower-case g722", local: g722,
			offer: []string{"m=audio 40000 RTP/AVP 9 101", "a=rtpmap:9 g722/8000", "a=rtpmap:101 telephone-event/8000"},
			audio: "G722", answer: []string{"a=rtpmap:9 G722/8000"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess, err := media.NewMediaSession(net.IPv4(127, 0, 0, 1), 0)
			require.NoError(t, err)
			t.Cleanup(func() { _ = sess.Close() })
			sess.Codecs = slices.Clone(tc.local)
			require.NoError(t, answerRemoteSDP(sess, desc(append(slices.Clone(head), tc.offer...)...)))
			assert.Equal(t, tc.audio, media.CodecAudioFromSession(sess).Name)
			// The answer, then this side's next offer, from a fork as a re-INVITE makes it.
			for _, body := range []string{string(renderSDP(sess)), string(renderSDP(sess.Fork()))} {
				for _, line := range tc.answer {
					assert.Contains(t, body, line+"\r\n")
				}
				for _, s := range tc.never {
					assert.NotContains(t, body, s)
				}
			}
		})
	}
	before, err := media.NewMediaSession(net.IPv4(127, 0, 0, 1), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = before.Close() })
	before.Codecs = slices.Clone(opus)
	require.NoError(t, remoteSDP(before, desc(append(slices.Clone(head), "m=audio 40000 RTP/AVP 102 101", "a=rtpmap:102 opus/48000/2", "a=rtpmap:101 telephone-event/8000")...)))
	assert.NotContains(t, string(before.LocalSDP()), "opus", "diago alone answers telephone-event only")
}
