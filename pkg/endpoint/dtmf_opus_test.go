package endpoint

import (
	"net"
	"testing"

	"github.com/emiago/diago/media"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTelephoneEventPT(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		sdp  string
		want uint8
	}{
		{"announced 101", "m=audio 4000 RTP/AVP 0 101\r\na=rtpmap:101 telephone-event/8000\r\n", 101},
		{"announced 126", "m=audio 4000 RTP/AVP 0 126\r\na=rtpmap:126 telephone-event/8000\r\na=fmtp:126 0-16\r\n", 126},
		{"case of the name", "m=audio 4000 RTP/AVP 0 100\r\na=rtpmap:100 Telephone-Event/8000\r\n", 100},
		{"48 kHz only is not the 8 kHz event", "m=audio 4000 RTP/AVP 0 110\r\na=rtpmap:110 telephone-event/48000\r\n", 0},
		{"none", "m=audio 4000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n", 0},
		{"not on the m= line", "m=audio 4000 RTP/AVP 0\r\na=rtpmap:101 telephone-event/8000\r\n", 0},
		{"static range refused", "m=audio 4000 RTP/AVP 0 13\r\na=rtpmap:13 telephone-event/8000\r\n", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, telephoneEventPT([]byte(tt.sdp)))
		})
	}
}

// The peer's telephone-event number joins the session's codec list once,
// and only when it differs from what the list already has.
func TestApplyPeerTelephoneEvent(t *testing.T) {
	t.Parallel()

	sess, err := media.NewMediaSession(net.IPv4(127, 0, 0, 1), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close() })
	c := callWithMedia(t, sess)
	before := len(sess.Codecs)

	announcing := func(pt string) []byte {
		return []byte("m=audio 4000 RTP/AVP 0 " + pt + "\r\na=rtpmap:" + pt + " telephone-event/8000\r\n")
	}
	applyPeerTelephoneEvent(c, announcing("101"))
	assert.Len(t, sess.Codecs, before, "101 is already in the default list")

	applyPeerTelephoneEvent(c, announcing("126"))
	require.Len(t, sess.Codecs, before+1)
	added := sess.Codecs[before]
	assert.Equal(t, uint8(126), added.PayloadType)
	assert.Equal(t, media.CodecTelephoneEvent8000.Name, added.Name)

	applyPeerTelephoneEvent(c, announcing("126"))
	assert.Len(t, sess.Codecs, before+1, "idempotent")

	applyPeerTelephoneEvent(c, []byte("m=audio 4000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"))
	assert.Len(t, sess.Codecs, before+1, "no event announced, nothing added")

	applyPeerTelephoneEvent(newCall(), announcing("126"))
}

func TestCodecsFor(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		in    string
		first string
		err   bool
	}{
		{"", "", false}, {"pcmu", "PCMU", false}, {"PCMA", "PCMA", false}, {"opus", "opus", false}, {"g729", "", true},
	} {
		codecs, err := codecsFor(tt.in)
		if tt.err {
			assert.Error(t, err, tt.in)
			continue
		}
		require.NoError(t, err, tt.in)
		if tt.first == "" {
			assert.Nil(t, codecs)
			continue
		}
		require.Len(t, codecs, 2, tt.in)
		assert.Equal(t, tt.first, codecs[0].Name)
		assert.Equal(t, uint8(101), codecs[1].PayloadType, "telephone-event rides along")
	}
}

func applyPeerTelephoneEvent(c *call, body []byte) {
	c.media.do(func() { addPeerTelephoneEvent(c.media.load().sess, body) })
}
