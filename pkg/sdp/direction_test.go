package sdp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDirection(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
	}{
		{"none", "v=0\r\nm=audio 1 RTP/AVP 0\r\n", "sendrecv"},
		{"media", "v=0\r\nm=audio 1 RTP/AVP 0\r\na=sendonly\r\n", "sendonly"},
		{"session", "v=0\r\na=recvonly\r\nm=audio 1 RTP/AVP 0\r\n", "recvonly"},
		{"media over session", "v=0\r\na=recvonly\r\nm=audio 1 RTP/AVP 0\r\na=inactive\r\n", "inactive"},
		{"last wins", "v=0\r\nm=audio 1 RTP/AVP 0\r\na=sendonly\r\na=inactive\r\n", "inactive"},
		{"another section's", "v=0\r\nm=video 2 RTP/AVP 97\r\na=sendonly\r\nm=audio 1 RTP/AVP 0\r\n", "sendrecv"},
		{"declined section's", "v=0\r\nm=audio 0 RTP/AVP 0\r\na=sendonly\r\nm=audio 1 RTP/AVP 0\r\n", "sendrecv"},
		{"trailing space and LF", "v=0\nm=audio 1 RTP/AVP 0\na=sendonly \n", "sendonly"},
		{"not an attribute", "v=0\r\ni=a=sendonly\r\nm=audio 1 RTP/AVP 0\r\n", "sendrecv"},
		{"empty", "", "sendrecv"},
	} {
		assert.Equal(t, tc.want, Direction([]byte(tc.body)), tc.name)
	}
}

func TestSetDirection(t *testing.T) {
	_, sections := Split([]byte("m=audio 1 RTP/AVP 0\r\na=sendonly\r\na=rtpmap:0 PCMU/8000\r\na=inactive\r\n"))
	require.Len(t, sections, 1)
	sections[0].SetDirection("recvonly")
	assert.Equal(t, []string{"a=rtpmap:0 PCMU/8000", "a=recvonly"}, sections[0].Attrs)
}
