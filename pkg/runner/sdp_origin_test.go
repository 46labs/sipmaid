package runner

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
)

// originJudge runs one `@assert.sdp.origin` check on a DUT-->>UAC response
// whose SDP has version, as the runner does for a step, and remembers that
// SDP for the next check.
type originJudge func(status int, op types.AssertOp, version string) assertpkg.Result

func newOriginRunner(t *testing.T) (*Runner, originJudge) {
	t.Helper()

	var (
		uac        = endpoint.NewMock("UAC")
		sdpHeaders = map[string]string{"Content-Type": "application/sdp"}
	)

	td := &types.TestDefinition{
		Name:    "sdp-origin",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAC", Type: types.ParticipantTypeSIP},
		},
	}
	r := New(td, map[string]endpoint.Endpoint{"UAC": uac}, nil)
	body := func(version string) []byte {
		return []byte("v=0\r\no=- 7 " + version + " IN IP4 192.0.2.10\r\ns=-\r\nc=IN IP4 192.0.2.10\r\nt=0 0\r\nm=audio 40000 RTP/AVP 0\r\n")
	}
	judge := func(status int, op types.AssertOp, version string) assertpkg.Result {
		step := types.Step{From: "DUT", To: "UAC", StatusCode: status, Type: types.StepTypeResponse,
			Assertions: []types.AssertRule{{Domain: types.AssertSDP, Subject: "origin", Operator: op}}}
		uac.SetLastReceived(sdpHeaders, body(version))

		var got []assertpkg.Result
		r.evaluateStepAssertions(step, step, func(res assertpkg.Result) { got = append(got, res) })
		r.rememberSDP(step)
		require.Len(t, got, 1)

		return got[0]
	}

	return r, judge
}

// `@assert.sdp.origin` reads a message's o= line against the SDP the same
// sender last sent the same receiver: a 200 OK repeating its 183 keeps the
// version, and each changed answer after it raises the version by one.
func TestSDPOriginComparesWithTheDirectionsLastSDP(t *testing.T) {
	t.Parallel()

	_, judge := newOriginRunner(t)

	assert.False(t, judge(183, types.AssertSame, "1").Passed, "the first SDP has nothing to compare with")
	assert.True(t, judge(200, types.AssertSame, "1").Passed, "a 200 OK repeating its 183")
	assert.True(t, judge(200, types.AssertNext, "2").Passed, "a hold answer")

	res := judge(200, types.AssertNext, "4")
	assert.False(t, res.Passed, "a resume answer raised by two")
	assert.Equal(t, "version 4 after 2, expected 3", res.Error)
}

// An error response leaves the session as it was (RFC 3261 §14.1), so the
// next check compares with the SDP before it, as `@assert.sdp.media stable`
// does through the same store.
func TestSDPOriginSkipsErrorResponses(t *testing.T) {
	t.Parallel()

	_, judge := newOriginRunner(t)

	judge(183, types.AssertSame, "1")
	judge(488, types.AssertSame, "9")
	assert.True(t, judge(200, types.AssertNext, "2").Passed, "the hold answer after a 488 with SDP")
}

// Steps before any @dialog run in the implicit "default": naming it later
// with `@dialog default` keeps the SDP sent before.
func TestSDPOriginKeepsTheImplicitDefaultDialog(t *testing.T) {
	t.Parallel()

	r, judge := newOriginRunner(t)

	assert.False(t, judge(183, types.AssertSame, "1").Passed, "the first SDP has nothing to compare with")
	r.dm.Set("default")
	assert.True(t, judge(200, types.AssertSame, "1").Passed, "the 183 before `@dialog default` is on the same dialog")
}
