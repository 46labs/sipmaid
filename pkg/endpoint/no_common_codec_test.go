package endpoint

import (
	"testing"

	"github.com/emiago/diago/media"
	"github.com/stretchr/testify/assert"
)

func TestNoCommonCodec(t *testing.T) {
	t.Parallel()

	pcmu := &media.MediaSession{Codecs: []media.Codec{media.CodecAudioUlaw, media.CodecTelephoneEvent8000}}
	offer := func(lines ...string) []byte {
		return desc(append([]string{"v=0", "o=- 1 1 IN IP4 10.0.0.1", "s=-", "c=IN IP4 10.0.0.1", "t=0 0"}, lines...)...)
	}
	for _, tc := range []struct {
		name  string
		offer []byte
		want  string
	}{
		{name: "a codec in common", offer: offer("m=audio 4000 RTP/AVP 8 0 101", "a=rtpmap:8 PCMA/8000", "a=rtpmap:0 PCMU/8000", "a=rtpmap:101 telephone-event/8000")},
		{name: "none in common", offer: offer("m=audio 4000 RTP/AVP 8 101 13", "a=rtpmap:8 PCMA/8000", "a=rtpmap:101 telephone-event/8000", "a=rtpmap:13 CN/8000"),
			want: "the offer carries PCMA, telephone-event, CN, none of this participant's codecs (PCMU)"},
		{name: "telephone-event alone answers nothing", offer: offer("m=audio 4000 RTP/AVP 101", "a=rtpmap:101 telephone-event/8000"),
			want: "the offer carries telephone-event, none of this participant's codecs (PCMU)"},
		{name: "a static type without rtpmap", offer: offer("m=audio 4000 RTP/AVP 0")},
		{name: "audio declined, nothing to judge", offer: offer("m=audio 0 RTP/AVP 8", "a=rtpmap:8 PCMA/8000")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, noCommonCodec(pcmu, tc.offer))
		})
	}
	assert.Empty(t, noCommonCodec(nil, offer("m=audio 4000 RTP/AVP 8")), "no media session")

	// A dynamic codec is matched on its name, clock and channels, not its
	// type: the session adopts the offer's (adoptOfferPayloadTypes).
	opus := &media.MediaSession{Codecs: []media.Codec{media.CodecAudioOpus, media.CodecTelephoneEvent8000}}
	assert.Empty(t, noCommonCodec(opus, offer("m=audio 4000 RTP/AVP 102 101", "a=rtpmap:102 opus/48000/2", "a=rtpmap:101 telephone-event/8000")),
		"opus on 102 is opus")
	assert.Equal(t, "the offer carries opus, telephone-event, none of this participant's codecs (opus)",
		noCommonCodec(opus, offer("m=audio 4000 RTP/AVP 102 101", "a=rtpmap:102 opus/48000", "a=rtpmap:101 telephone-event/8000")),
		"mono opus is not the stereo opus diago takes")
}
