package webrtc

import (
	"fmt"
	"testing"

	"github.com/46labs/sipmaid/pkg/sdp/sdptest"
)

// These tests pin what the WebRTC SDP scanner and rewriter do with the shared
// bodies in sdptest. The results are in testdata/sdp.

// TestSharedSDP_scanRemote collects the ICE, DTLS and rtcp-mux attributes in
// force for the audio section: the session's and its own.
func TestSharedSDP_scanRemote(t *testing.T) {
	sdptest.Pin(t, "scanRemote", []string{"webrtc-", "dtls-", "audio-crlf", "audio-lf", "audio-blank", "audio-no-final", "multi-"}, func(b []byte) string {
		return fmt.Sprintf("%+v", scanRemote(b))
	})
}

// TestSharedSDP_Decorate re-emits the body in CRLF with a final terminator
// plus the bundle, mid and ICE lines. A payload type in 64..95 is refused.
func TestSharedSDP_Decorate(t *testing.T) {
	sdptest.Pin(t, "Decorate", []string{"dtls-"}, func(b []byte) string {
		out, err := Decorate(b, Local{Ufrag: "u", Pwd: "p", Candidates: []string{"1 1 udp 1 127.0.0.1 9 typ host"}})
		return fmt.Sprintf("%q err=%v", out, err)
	})
}

// TestSharedSDP_DecorateICE adds the ICE lines to the audio section of each
// plain body and keeps its profile.
func TestSharedSDP_DecorateICE(t *testing.T) {
	sdptest.Pin(t, "DecorateICE", []string{"audio-", "multi-"}, func(b []byte) string {
		out, err := DecorateICE(b, Local{Ufrag: "u", Pwd: "p", Candidates: []string{"1 1 udp 1 127.0.0.1 9 typ host"}})
		return fmt.Sprintf("%q err=%v", out, err)
	})
}
