package media

import (
	"fmt"
	"testing"

	"github.com/46labs/sipmaid/pkg/sdp/sdptest"
)

// These tests pin what pkg/media's SDP readers, on the shared pkg/sdp
// helpers, do with the shared bodies in sdptest. The results are in
// testdata/sdp.

// TestSharedSDP_PayloadClocks reads each listed type's clock, static types
// by RFC 3551, and the telephone-event types.
func TestSharedSDP_PayloadClocks(t *testing.T) {
	sdptest.Pin(t, "PayloadClocks", sdptest.Rtpmap, func(b []byte) string {
		clocks, events := PayloadClocks(b)
		return fmt.Sprint(clocks, events)
	})
}

// TestSharedSDP_TableFromSDP_PCMU finds PCMU by rtpmap or static type, in
// any case, and always skips type 13.
func TestSharedSDP_TableFromSDP_PCMU(t *testing.T) {
	sdptest.Pin(t, "TableFromSDP-PCMU", sdptest.Rtpmap, func(b []byte) string {
		return fmt.Sprintf("%+v", TableFromSDP("PCMU", b))
	})
}

// TestSharedSDP_TableFromSDP_opus has no static fallback for opus: only an
// rtpmap puts it in Want.
func TestSharedSDP_TableFromSDP_opus(t *testing.T) {
	sdptest.Pin(t, "TableFromSDP-opus", sdptest.Rtpmap, func(b []byte) string {
		return fmt.Sprintf("%+v", TableFromSDP("opus", b))
	})
}
