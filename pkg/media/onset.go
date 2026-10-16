package media

import (
	"fmt"
	"time"

	"github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
)

// onsetSkew allows the two collectors' stamps to cross: each stamps its
// side of the socket.
const onsetSkew = time.Millisecond

// EvaluateOnset checks `onset=BOUND`: the first sound heard arrived within
// BOUND of the first sound the peer sent, so the start of the audio was not
// clipped (the plan's "no clipping at answer").
func EvaluateOnset(bound string, heard, peer Stats) assert.Result {
	rule := types.AssertRule{Domain: types.AssertMedia, Subject: "onset", Operator: types.AssertEquals, Value: bound}
	limit, err := time.ParseDuration(bound)
	switch {
	case err != nil || limit <= 0:
		return assert.Result{Rule: rule, Error: fmt.Sprintf("onset needs a positive duration, got %q", bound)}
	case peer.FirstSoundSent.IsZero():
		return assert.Result{Rule: rule, Error: "the peer sent no sound"}
	case heard.FirstSoundRecv.IsZero():
		return assert.Result{Rule: rule, Error: "no sound received"}
	}
	onset := heard.FirstSoundRecv.Sub(peer.FirstSoundSent)
	res := assert.Result{Rule: rule, Actual: onset.Round(time.Microsecond).String()}
	switch {
	case onset < -onsetSkew:
		res.Error = fmt.Sprintf("sound arrived %s before the peer sent any: audio from before the step", res.Actual)
	case onset > limit:
		res.Error = fmt.Sprintf("first sound arrived %s after the peer sent it, over %s", res.Actual, limit)
	default:
		res.Passed = true
	}
	return res
}
