package assert

import (
	"fmt"
	"math"

	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/sipmime"
	"github.com/46labs/sipmaid/pkg/types"
)

const noOrigin = "no o= line with six fields and a decimal session id and version"

// EvaluateSDPOrigin judges `@assert.sdp.origin same` and `next`: the o= line
// against that of prev, the SDP the same sender last sent the same receiver
// on this dialog. RFC 3264 §8 keeps every field but the version; same
// expects the version kept, as an SDP sent again unchanged carries it, and
// next expects it raised by one, as a changed SDP must. Both bodies may be
// multipart.
func EvaluateSDPOrigin(rule types.AssertRule, contentType string, body []byte, prevContentType string, prev []byte) Result {
	if rule.Operator != types.AssertSame && rule.Operator != types.AssertNext {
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

	got, ok := sdp.ParseOrigin(cur)
	if !ok {
		return fail(rule, "", noOrigin)
	}

	want, ok := sdp.ParseOrigin(was)
	if !ok {
		return fail(rule, got.String(), "earlier SDP: "+noOrigin)
	}

	// Every field but the version stays.
	kept := got
	kept.Version = want.Version
	if kept != want {
		return fail(rule, got.String(), fmt.Sprintf("o= differs from the earlier %q in more than its version", want.String()))
	}

	expected := want.Version
	if rule.Operator == types.AssertNext {
		if expected == math.MaxUint64 {
			return fail(rule, got.String(), fmt.Sprintf("version %d after %d: no version is one higher", got.Version, want.Version))
		}
		expected++
	}
	if got.Version != expected {
		return fail(rule, got.String(), fmt.Sprintf("version %d after %d, expected %d", got.Version, want.Version, expected))
	}

	return pass(rule, got.String())
}
