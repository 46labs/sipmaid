package assert

import (
	"fmt"
	"testing"

	"github.com/46labs/sipmaid/pkg/sdp/sdptest"
	"github.com/46labs/sipmaid/pkg/types"
)

// These tests pin what the SDP assertions, on the shared pkg/sdp readers, do
// with the shared bodies in sdptest. The results are in testdata/sdp.

// pinSDP pins one sdp assertion's verdict on the bodies prefixes select.
func pinSDP(t *testing.T, file string, prefixes []string, subject string, op types.AssertOp, value string) {
	t.Helper()
	sdptest.Pin(t, file, prefixes, func(b []byte) string {
		r := EvaluateSDP(types.AssertRule{Domain: types.AssertSDP, Subject: subject, Operator: op, Value: value}, b)
		return fmt.Sprintf("pass=%v actual=%q err=%q", r.Passed, r.Actual, r.Error)
	})
}

// TestSharedSDP_codecPresent lists the audio section's encoding names as
// written, static types with no rtpmap by their RFC 3551 names.
func TestSharedSDP_codecPresent(t *testing.T) {
	pinSDP(t, "codec-present", sdptest.Rtpmap, "codec", types.AssertPresent, "")
}

// TestSharedSDP_codecContains compares encoding names in any case.
func TestSharedSDP_codecContains(t *testing.T) {
	pinSDP(t, "codec-contains-PCMU", sdptest.Rtpmap, "codec", types.AssertContains, "PCMU")
}

// TestSharedSDP_telephoneEvent takes the audio section's first listed
// telephone-event type at any clock rate.
func TestSharedSDP_telephoneEvent(t *testing.T) {
	pinSDP(t, "telephone-event-present", sdptest.Rtpmap, "telephone-event", types.AssertPresent, "")
}

// TestSharedSDP_cn finds the audio section's first CN type at any rate.
func TestSharedSDP_cn(t *testing.T) {
	pinSDP(t, "cn-present", sdptest.Rtpmap, "cn", types.AssertPresent, "")
}

// TestSharedSDP_direction is the audio section's direction, the session's
// as its default.
func TestSharedSDP_direction(t *testing.T) {
	pinSDP(t, "direction-present", sdptest.Direction, "direction", types.AssertPresent, "")
}

// TestSharedSDP_cryptoPresent reports the suite of the first a=crypto line in
// force for the audio section.
func TestSharedSDP_cryptoPresent(t *testing.T) {
	pinSDP(t, "crypto-present", sdptest.Crypto, "crypto", types.AssertPresent, "")
}

// TestSharedSDP_cryptoEquals compares the suite of every such line.
func TestSharedSDP_cryptoEquals(t *testing.T) {
	pinSDP(t, "crypto-equals-80", sdptest.Crypto, "crypto", types.AssertEquals, "AES_CM_128_HMAC_SHA1_80")
}

// TestSharedSDP_cryptoFormat checks each a=crypto line against RFC 4568, with
// the shared suite table.
func TestSharedSDP_cryptoFormat(t *testing.T) {
	pinSDP(t, "crypto-format", sdptest.Crypto, "crypto", types.AssertFormat, "rfc4568")
}

// TestSharedSDP_cryptoFormatLifetime additionally wants a lifetime on every key.
func TestSharedSDP_cryptoFormatLifetime(t *testing.T) {
	pinSDP(t, "crypto-format-lifetime", sdptest.Crypto, "crypto", types.AssertFormat, "rfc4568 lifetime")
}
