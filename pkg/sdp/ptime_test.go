package sdp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetPtime(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"replaces ptime and drops maxptime", "m=audio 1 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=ptime:20\r\na=maxptime:20\r\na=sendrecv\r\n",
			[]string{"a=rtpmap:0 PCMU/8000", "a=sendrecv", "a=ptime:30"}},
		{"adds ptime", "m=audio 1 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n",
			[]string{"a=rtpmap:0 PCMU/8000", "a=ptime:30"}},
	} {
		_, sections := Split([]byte(tc.body))
		require.Len(t, sections, 1, tc.name)
		sections[0].SetPtime(30)
		assert.Equal(t, tc.want, sections[0].Attrs, tc.name)
	}
}
