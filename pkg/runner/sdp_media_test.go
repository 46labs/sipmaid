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

// `@assert.sdp.media stable` compares a message with the SDP the same
// sender last sent the same receiver, not with any message on the dialog.
func TestSDPMediaStableComparesTheSameDirection(t *testing.T) {
	t.Parallel()

	teams := endpoint.NewMock("TEAMS")
	td := &types.TestDefinition{
		Name:    "media-stable",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "TEAMS", Type: types.ParticipantTypeSIP},
		},
	}
	r := New(td, map[string]endpoint.Endpoint{"TEAMS": teams}, nil)
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "media", Operator: types.AssertStable}
	invite := types.Step{From: "DUT", To: "TEAMS", Method: "INVITE", Type: types.StepTypeSend,
		Assertions: []types.AssertRule{rule}}
	sdpHeaders := map[string]string{"Content-Type": "application/sdp"}
	body := func(port string) []byte {
		return []byte("v=0\r\no=- 1 1 IN IP4 192.0.2.10\r\ns=-\r\nc=IN IP4 192.0.2.10\r\nt=0 0\r\nm=audio " + port + " RTP/SAVP 0\r\n")
	}
	judge := func(port string) assertpkg.Result {
		teams.SetLastReceived(sdpHeaders, body(port))
		var got []assertpkg.Result
		r.evaluateStepAssertions(invite, invite, func(res assertpkg.Result) { got = append(got, res) })
		r.rememberSDP(invite)
		require.Len(t, got, 1)
		return got[0]
	}

	assert.False(t, judge("40000").Passed, "the first offer has nothing to compare with")
	assert.True(t, judge("40000").Passed, "a re-offer on the same port")
	res := judge("40002")
	assert.False(t, res.Passed, "a re-offer that moves the port")
	assert.Contains(t, res.Error, "40000")

	// What TEAMS sends the DUT is another direction, compared on its own.
	teams.SetLastSent(sdpHeaders, body("50000"))
	r.rememberSDP(types.Step{From: "TEAMS", To: "DUT", StatusCode: 200, Type: types.StepTypeResponse})
	assert.True(t, judge("40002").Passed, "the DUT's offers still compare with the DUT's last")
}
