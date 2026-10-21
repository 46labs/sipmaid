package sdp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFormats(t *testing.T) {
	body := []byte("v=0\r\nm=audio 4000 RTP/AVP 0 9 96 97 98 101 x\r\n" +
		"a=rtpmap:96 opus/48000/2\r\n" +
		"a=fmtp:96 minptime=10;useinbandfec=1\r\n" +
		"a=rtpmap:97 CN/0\r\n" + // no positive clock
		"a=rtpmap:98\r\n" + // no encoding
		"a=rtpmap:101  telephone-event/8000\r\n" + // two spaces
		"a=fmtp:101 0-16\r\n" +
		"a=fmtp:101 0-15\r\n" + // the first a=fmtp counts
		"a=rtpmap:102 G726-32/8000\r\n" + // not on the m= line
		"a=rtpmap:0 L16/44100\r\n") // an explicit a=rtpmap overrides the static assignment
	assert.Equal(t, []Format{
		{PT: 0, Name: "L16", Clock: 44100},
		{PT: 9, Name: "G722", Clock: 8000},
		{PT: 96, Name: "opus", Clock: 48000, Channels: 2, Fmtp: "minptime=10;useinbandfec=1"},
		{PT: 97},
		{PT: 98},
		{PT: 101, Name: "telephone-event", Clock: 8000, Fmtp: "0-16"},
	}, Formats(body))
	assert.Nil(t, Formats([]byte("v=0\r\nm=audio 0 RTP/AVP 0\r\n")), "no live audio section")

	f, ok := Static(13)
	assert.True(t, ok)
	assert.Equal(t, Format{PT: 13, Name: "CN", Clock: 8000}, f)
	_, ok = Static(96)
	assert.False(t, ok)
	assert.True(t, f.Is("cn"))
	assert.Equal(t, "a=rtpmap:13 CN/8000", f.Rtpmap())
	assert.Equal(t, "a=rtpmap:96 opus/48000/2", Format{PT: 96, Name: "opus", Clock: 48000, Channels: 2}.Rtpmap())
}

func TestKeep(t *testing.T) {
	_, sections := Split([]byte("m=audio 4000 RTP/AVP 0 8 96 101\r\n" +
		"a=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\na=rtpmap:96 opus/48000\r\na=rtcp-fb:96 nack\r\na=rtcp-fb:* trr-int 0\r\n" +
		"a=rtpmap:101 telephone-event/8000\r\na=fmtp:101 0-15\r\na=fmtp:8 annexb=no\r\na=sendrecv\r\n"))
	require.Len(t, sections, 1)
	s := &sections[0]
	s.Keep(func(f Format) bool { return f.Is("pcmu") || f.Is("telephone-event") })
	assert.Equal(t, "audio 4000 RTP/AVP 0 101", s.Line)
	assert.Equal(t, []string{"a=rtpmap:0 PCMU/8000", "a=rtcp-fb:* trr-int 0", "a=rtpmap:101 telephone-event/8000", "a=fmtp:101 0-15", "a=sendrecv"}, s.Attrs)

	s.Keep(func(Format) bool { return false })
	assert.Equal(t, "audio 4000 RTP/AVP", s.Line)
	assert.Equal(t, []string{"a=rtcp-fb:* trr-int 0", "a=sendrecv"}, s.Attrs)
}
