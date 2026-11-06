package assert

import (
	"errors"
	"fmt"
	"strings"

	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/sipmime"
	"github.com/46labs/sipmaid/pkg/types"
)

// EvaluateSDPMediaStable judges `@assert.sdp.media stable`: the audio
// section's connection address and port are those of prev, the SDP the
// same sender last sent the same receiver on this dialog. A re-offer that
// moves the media (a new c= or m= port) fails, as a peer that does not
// support media retargeting needs. Both bodies may be multipart.
func EvaluateSDPMediaStable(rule types.AssertRule, contentType string, body []byte, prevContentType string, prev []byte) Result {
	if rule.Operator != types.AssertStable {
		return unsupported(rule)
	}
	cur, err := sdpPart(contentType, body)
	if err != nil {
		return fail(rule, "", err.Error())
	}
	if len(prev) == 0 {
		return fail(rule, "", "no earlier SDP from this sender to this receiver on the dialog")
	}
	was, err := sdpPart(prevContentType, prev)
	if err != nil {
		return fail(rule, "", "earlier SDP: "+err.Error())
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

// sdpPart is body's SDP: the body itself, or a multipart body's single
// application/sdp part.
func sdpPart(contentType string, body []byte) ([]byte, error) {
	if len(body) == 0 {
		return nil, errors.New("no SDP body")
	}
	if !sipmime.IsMultipart(contentType) {
		return body, nil
	}
	parts, _ := sipmime.Parse(contentType, body)
	switch s := sipmime.Select(parts, sipmime.TypeSDP); len(s) {
	case 1:
		return s[0].Content, nil
	default:
		return nil, fmt.Errorf("multipart body carries %d application/sdp parts; SDP assertions need exactly one", len(s))
	}
}

// audioMedia is the audio section's connection address and port as
// "address:port": its own c= line, or the session's (RFC 8866 §5.7).
func audioMedia(body []byte) (string, bool) {
	session, sections := sdp.Split(body)
	audio, ok := sdp.Audio(sections)
	if !ok {
		return "", false
	}
	addr := connAddr(audio.Attrs)
	if addr == "" {
		addr = connAddr(session)
	}
	if addr == "" {
		return "", false
	}
	return addr + ":" + audio.Port(), true
}

// connAddr is the address of the first c= line in lines, without its
// network and address types.
func connAddr(lines []string) string {
	for _, l := range lines {
		if v, ok := strings.CutPrefix(l, "c="); ok {
			if f := strings.Fields(v); len(f) == 3 {
				return f[2]
			}
		}
	}
	return ""
}
