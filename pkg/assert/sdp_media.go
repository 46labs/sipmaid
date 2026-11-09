package assert

import (
	"fmt"
	"strings"

	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/sipmime"
	"github.com/46labs/sipmaid/pkg/types"
)

const noSDP = "no SDP body, or a multipart body without exactly one application/sdp part"

// EvaluateSDPMediaStable judges `@assert.sdp.media stable`: the audio
// section's connection address and port are those of prev, the SDP the
// same sender last sent the same receiver on this dialog. A re-offer that
// moves the media (a new c= or m= port) fails, as a peer that does not
// support media retargeting needs. Both bodies may be multipart.
func EvaluateSDPMediaStable(rule types.AssertRule, contentType string, body []byte, prevContentType string, prev []byte) Result {
	if rule.Operator != types.AssertStable {
		return unsupported(rule)
	}
	cur := sipmime.SDPFromBody(contentType, body)
	if cur == nil {
		return fail(rule, "", noSDP)
	}
	if len(prev) == 0 {
		return fail(rule, "", "no earlier SDP from this sender to this receiver on the dialog")
	}
	was := sipmime.SDPFromBody(prevContentType, prev)
	if was == nil {
		return fail(rule, "", "earlier SDP: "+noSDP)
	}
	got, ok := audioMedia(cur)
	if !ok {
		return fail(rule, "", "no audio section with a port and a connection address")
	}
	want, ok := audioMedia(was)
	if !ok {
		return fail(rule, got, "earlier SDP has no audio section with a port and a connection address")
	}
	if got != want {
		return fail(rule, got, fmt.Sprintf("audio media moved from %s to %s", want, got))
	}
	return pass(rule, got)
}

// audioMedia is the audio section's connection address and port as
// "address:port": its own c= line, or the session's (RFC 8866 §5.7).
func audioMedia(body []byte) (string, bool) {
	_, sections := sdp.Split(body)
	audio, ok := sdp.Audio(sections)
	if !ok {
		return "", false
	}
	addr := ""
	for _, l := range sdp.Scope(body) {
		if v, ok := strings.CutPrefix(l, "c="); ok {
			if f := strings.Fields(v); len(f) == 3 {
				addr = f[2]
			}
		}
	}
	if addr == "" {
		return "", false
	}
	return addr + ":" + audio.Port(), true
}
