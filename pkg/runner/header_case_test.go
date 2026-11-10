package runner

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestRunnerHeaderLookupFoldsCase: headers captured in another case reach
// the header and Allow evaluators (RFC 3261 §7.3.1).
func TestRunnerHeaderLookupFoldsCase(t *testing.T) {
	t.Parallel()

	td := &types.TestDefinition{
		Name:    "header-case",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{
				Index: 1, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
				Assertions: []types.AssertRule{
					{Domain: types.AssertAllow, Subject: "Allow", Operator: types.AssertContains, Value: "INFO"},
					{Domain: types.AssertHeader, Subject: "X-MS-SBC", Operator: types.AssertEquals, Value: "46labs/PEE/1.0"},
				},
			},
		},
	}
	uac, uas := endpoint.NewMock("UAC"), endpoint.NewMock("UAS")
	uac.SetLastReceived(map[string]string{"allow": "INVITE, ACK, INFO", "x-ms-sbc": "46labs/PEE/1.0"}, nil)
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	result := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil).Run(context.Background())
	require.Len(t, result.Assertions, 2)
	for _, ar := range result.Assertions {
		assert.True(t, ar.Result.Passed, "%s %s: %s", ar.Result.Rule.Domain, ar.Result.Rule.Subject, ar.Result.Error)
	}
}
