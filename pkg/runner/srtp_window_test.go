package runner

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/endpoint"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
)

// risingSRTP reports more authenticated packets on every read, plus bad
// ones only before the step: a window that includes them fails.
type risingSRTP struct {
	*endpoint.Mock
	reads atomic.Int64
}

func (e *risingSRTP) SRTPCounts() mediapkg.SRTPCounts {
	n := e.reads.Add(1)
	return mediapkg.SRTPCounts{RTPOK: 100 * n, RTPBad: 3, RTCPOK: n}
}

// TestSRTPCountsAreTheStepWindow: the checks read the counts between the
// step's start and end, not the call's totals.
func TestSRTPCountsAreTheStepWindow(t *testing.T) {
	t.Parallel()

	td := &types.TestDefinition{
		Name:    "srtp-window",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, SRTP: "sdes"},
			{Name: "UAS", Type: types.ParticipantTypeSIP, SRTP: "sdes"},
		},
		Steps: []types.Step{{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{
			Direction:  types.MediaDirectionSendRecv,
			Duration:   time.Millisecond,
			Assertions: []types.MediaAssertRule{{Participant: "UAC", Checks: []string{"srtp_secure", "srtcp_present"}}},
		}}},
	}
	uac := &risingSRTP{Mock: endpoint.NewMock("UAC")}
	result := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": endpoint.NewMock("UAS")}, nil).Run(context.Background())
	require.Len(t, result.Assertions, 2)
	for _, a := range result.Assertions {
		require.True(t, a.Result.Passed, "%s: %s %s", a.Result.Rule.Subject, a.Result.Actual, a.Result.Error)
		require.Equal(t, "srtp ok=100 bad=0 srtcp ok=1 bad=0", a.Result.Actual)
	}
}
