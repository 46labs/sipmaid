package endpoint

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/emiago/diago/media"
	"github.com/pion/srtp/v3"

	"github.com/46labs/sipmaid/pkg/sdp/sdptest"
	"github.com/46labs/sipmaid/pkg/types"
)

// These tests pin what pkg/endpoint's SDP readers and rewriters, on the
// shared pkg/sdp helpers, do with the shared bodies in sdptest. The results
// are in testdata/sdp.
//
// A rewriter's result is "unchanged", the changed lines (old -> new, with
// their terminators) when the line count holds, or the whole output.

// sdpDiff renders out against in.
func sdpDiff(in, out []byte) string {
	if string(in) == string(out) {
		return "unchanged"
	}
	a, b := strings.SplitAfter(string(in), "\n"), strings.SplitAfter(string(out), "\n")
	if len(a) != len(b) {
		return fmt.Sprintf("rewritten %q", string(out))
	}
	var parts []string
	for i := range a {
		if a[i] != b[i] {
			parts = append(parts, fmt.Sprintf("%q -> %q", a[i], b[i]))
		}
	}
	return strings.Join(parts, "; ")
}

// originLineOf is the first o= line of body, without its terminator.
func originLineOf(body []byte) string {
	for _, l := range strings.SplitAfter(string(body), "\n") {
		if strings.HasPrefix(l, "o=") {
			return strings.TrimRight(l, "\r\n")
		}
	}
	return "none"
}

// sharedCodecs are the codecs offeredCodecs filters: payload types only.
var sharedCodecs = []media.Codec{
	{PayloadType: 0, Name: "PCMU"}, {PayloadType: 8, Name: "PCMA"}, {PayloadType: 13, Name: "CN"},
	{PayloadType: 96, Name: "x"}, {PayloadType: 101, Name: "telephone-event"}, {PayloadType: 111, Name: "opus"},
}

// TestSharedSDP_directionIsHeld is true when the audio direction is not
// sendrecv.
func TestSharedSDP_directionIsHeld(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "directionIsHeld", sdptest.Direction, func(b []byte) string {
		return strconv.FormatBool(directionIsHeld(b))
	})
}

// TestSharedSDP_offeredCodecs keeps the codecs whose payload type the audio m=
// line lists, in the line's order, and never reads an rtpmap.
func TestSharedSDP_offeredCodecs(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "offeredCodecs", sdptest.Rtpmap, func(b []byte) string {
		codecs := offeredCodecs(sharedCodecs, b)
		pts := make([]uint8, 0, len(codecs))
		for _, c := range codecs {
			pts = append(pts, c.PayloadType)
		}
		return fmt.Sprintf("%v", pts)
	})
}

// TestSharedSDP_sdpCNPT is 13 when the m= line lists it, else a listed type
// 96..127 whose rtpmap is CN/8000.
func TestSharedSDP_sdpCNPT(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "sdpCNPT", sdptest.Rtpmap, func(b []byte) string {
		return strconv.Itoa(sdpCNPT(b))
	})
}

// TestSharedSDP_telephoneEventPT is the audio section's listed
// telephone-event/8000 type in 96..127.
func TestSharedSDP_telephoneEventPT(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "telephoneEventPT", sdptest.Rtpmap, func(b []byte) string {
		return strconv.FormatUint(uint64(telephoneEventPT(b)), 10)
	})
}

// TestSharedSDP_sdesInline80 is the key and MKI of the first 80-bit a=crypto
// line, lifetime dropped.
func TestSharedSDP_sdesInline80(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "sdesInline80", sdptest.Crypto, func(b []byte) string {
		return fmt.Sprintf("%q", sdesInline(b, srtp.ProtectionProfileAes128CmHmacSha1_80))
	})
}

// TestSharedSDP_sdesInline32 is the same for the 32-bit suite.
func TestSharedSDP_sdesInline32(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "sdesInline32", sdptest.Crypto, func(b []byte) string {
		return fmt.Sprintf("%q", sdesInline(b, srtp.ProtectionProfileAes128CmHmacSha1_32))
	})
}

// TestSharedSDP_sdesInlineAes256 accepts both the AES_256_CM and AES_CM_256
// spellings of the 256-bit suite.
func TestSharedSDP_sdesInlineAes256(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "sdesInlineAes256", sdptest.Crypto, func(b []byte) string {
		return fmt.Sprintf("%q", sdesInline(b, srtp.ProtectionProfileAes256CmHmacSha1_80))
	})
}

// TestSharedSDP_sdesKeysForDiago drops a key's lifetime and keeps its MKI.
func TestSharedSDP_sdesKeysForDiago(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "sdesKeysForDiago", sdptest.Crypto, func(b []byte) string {
		return sdpDiff(b, sdesKeysForDiago(b))
	})
}

// TestSharedSDP_withoutCrypto drops the key material of the audio section's
// a=crypto lines.
func TestSharedSDP_withoutCrypto(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "withoutCrypto", sdptest.Crypto, func(b []byte) string {
		return sdpDiff(b, withoutCrypto(b))
	})
}

// TestSharedSDP_stampOrigin_state keeps the dialog's new session ID, shown
// as <sid>, and the first body's version when the same body is stamped again.
func TestSharedSDP_stampOrigin_state(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "stampOrigin-state", sdptest.Origin, func(b []byte) string {
		o := &mediaOwner{}
		o.stampOrigin("default", "", false, b)
		second := o.stampOrigin("default", "", false, b)
		org, set := o.origins["default"]
		return fmt.Sprintf("ver=%d set=%v 2nd=%q", org.version, set, maskID(originLineOf(second), org.id))
	})
}

// TestSharedSDP_stampOrigin_bytes rebuilds the body through sdp.Join: CRLF
// throughout, blank lines gone, a final terminator added.
func TestSharedSDP_stampOrigin_bytes(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "stampOrigin-bytes", sdptest.LineEndings, func(b []byte) string {
		o := &mediaOwner{}
		stamped := o.stampOrigin("default", "", false, b)
		return fmt.Sprintf("%q", maskID(string(stamped), o.origins["default"].id))
	})
}

// maskID is s with the o= session ID id shown as <sid>.
func maskID(s string, id uint64) string {
	if id == 0 {
		return s
	}
	return strings.Replace(s, " "+strconv.FormatUint(id, 10)+" ", " <sid> ", 1)
}

// TestSharedSDP_advertiseSDPOrigin rewrites the address of the session's o=
// line and rebuilds the body through sdp.Join.
func TestSharedSDP_advertiseSDPOrigin(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "advertiseSDPOrigin", sdptest.Origin, func(b []byte) string {
		d := &Diago{name: "UAC", mediaIP: net.ParseIP("127.0.0.1"), advMediaIP: net.ParseIP("203.0.113.9")}
		return sdpDiff(b, d.advertiseSDPOrigin(b))
	})
}

// TestSharedSDP_advertiseSDPOrigin_ipv6 also moves the address type with the
// address.
func TestSharedSDP_advertiseSDPOrigin_ipv6(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "advertiseSDPOrigin-v6", []string{"audio-crlf", "origin-ipv6", "origin-five-fields", "tests-update-offer"}, func(b []byte) string {
		d := &Diago{name: "UAC", mediaIP: net.ParseIP("127.0.0.1"), advMediaIP: net.ParseIP("2001:db8::1")}
		return sdpDiff(b, d.advertiseSDPOrigin(b))
	})
}

// TestSharedSDP_setCN_13 puts CN/8000 on type 13 before telephone-event and
// rebuilds the body in CRLF; a declined audio section is not the audio section.
func TestSharedSDP_setCN_13(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "setCN13", sdptest.Rtpmap, func(b []byte) string {
		return sdpDiff(b, setCN(b, 13))
	})
}

// TestSharedSDP_setCN_none removes CN whatever the case of its name, and returns
// a body without CN as it came.
func TestSharedSDP_setCN_none(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "setCNnone", sdptest.Rtpmap, func(b []byte) string {
		return sdpDiff(b, setCN(b, -1))
	})
}

// TestSharedSDP_applySDP_direction replaces the audio section's direction
// lines with the new one, last, and rebuilds the body in CRLF.
func TestSharedSDP_applySDP_direction(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "applySDP-sendonly", sdptest.Direction, func(b []byte) string {
		return sdpDiff(b, applySDP(b, &types.SDPConfig{Direction: "sendonly"}))
	})
}

// TestSharedSDP_applySDP_crypto swaps the suite of the audio section's
// a=crypto lines, key material kept.
func TestSharedSDP_applySDP_crypto(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "applySDP-crypto32", sdptest.Crypto, func(b []byte) string {
		return sdpDiff(b, applySDP(b, &types.SDPConfig{Crypto: "AES_CM_128_HMAC_SHA1_32"}))
	})
}

// TestSharedSDP_applySDP_codecs keeps the audio section's named codecs, in
// any case, static types by their RFC 3551 names, with their rtpmap, fmtp and
// rtcp-fb lines.
func TestSharedSDP_applySDP_codecs(t *testing.T) {
	t.Parallel()

	sdptest.Pin(t, "applySDP-PCMU", sdptest.Rtpmap, func(b []byte) string {
		return sdpDiff(b, applySDP(b, &types.SDPConfig{Codecs: []string{"pcmu"}}))
	})
}
