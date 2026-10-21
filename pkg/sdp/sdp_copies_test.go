package sdp

import (
	"fmt"
	"testing"

	"github.com/46labs/sipmaid/pkg/sdp/sdptest"
)

// These tests pin what the shared readers make of every body in sdptest: the
// one reading the packages that used to parse SDP themselves now share. The
// results are in testdata/sdp; a change there is a change of semantics.

// TestSharedSDP_Formats reads the audio section's payload types with their
// rtpmap and fmtp, static types by their RFC 3551 assignment.
func TestSharedSDP_Formats(t *testing.T) {
	sdptest.Pin(t, "Formats", sdptest.Rtpmap, func(b []byte) string {
		return fmt.Sprintf("%+v", Formats(b))
	})
}

// TestSharedSDP_Direction reads the audio section's last direction, else
// the session's, else sendrecv.
func TestSharedSDP_Direction(t *testing.T) {
	sdptest.Pin(t, "Direction", sdptest.Direction, Direction)
}

// TestSharedSDP_Cryptos reads the a=crypto lines of the session and the
// audio section.
func TestSharedSDP_Cryptos(t *testing.T) {
	sdptest.Pin(t, "Cryptos", sdptest.Crypto, func(b []byte) string {
		return fmt.Sprintf("%+v", Cryptos(b))
	})
}

// TestSharedSDP_ParseOrigin reads the session's o= line, numeric ids only.
func TestSharedSDP_ParseOrigin(t *testing.T) {
	sdptest.Pin(t, "ParseOrigin", sdptest.Origin, func(b []byte) string {
		o, ok := ParseOrigin(b)
		return fmt.Sprintf("%v %+v", ok, o)
	})
}

// TestSharedSDP_SplitJoin rebuilds a body in CRLF with blank lines and
// trailing spaces dropped.
func TestSharedSDP_SplitJoin(t *testing.T) {
	sdptest.Pin(t, "SplitJoin", sdptest.LineEndings, func(b []byte) string {
		return fmt.Sprintf("%q", Join(Split(b)))
	})
}
