package runner

import (
	"context"
	"testing"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestV2MultiDialogIntegration(t *testing.T) {
	t.Parallel()

	input := `sequenceDiagram
  %% @name multi-dialog-test
  %% @timeout 10s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @dialog original
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.header Contact present

  %% @dialog consult
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
`
	td, err := parser.Parse(input)
	require.NoError(t, err)

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	// UAC receives a 200 OK for each dialog's INVITE.
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	// Contact header present so the @assert.header Contact present assertion passes.
	uac.SetLastReceived(map[string]string{"Contact": "<sip:uas@127.0.0.1:15062>"}, nil)

	endpoints := map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	}

	vars := variables.New()
	r := New(td, endpoints, vars)
	result := r.Run(context.Background())

	assert.True(t, result.Passed, "test should pass, error: %v", result.Error)
	assert.Contains(t, result.Dialogs, "original")
	assert.Contains(t, result.Dialogs, "consult")

	// Steps 0 and 1 belong to the original dialog.
	for _, s := range result.Steps {
		if s.Index < 2 {
			assert.Equal(t, "original", s.Dialog, "first steps should be original dialog")
		}
	}

	assert.NotEmpty(t, result.Assertions, "should have assertion results")
}

func TestV2AssertionFailureIntegration(t *testing.T) {
	t.Parallel()

	input := `sequenceDiagram
  %% @name assert-fail-test
  %% @timeout 10s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.header X-Custom-Header present
`
	td, err := parser.Parse(input)
	require.NoError(t, err)

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
	// X-Custom-Header is absent — assertion will fail.
	uac.SetLastReceived(map[string]string{"Contact": "<sip:uas@127.0.0.1>"}, nil)

	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}
	r := New(td, endpoints, nil)
	result := r.Run(context.Background())

	assert.False(t, result.Passed, "test should fail due to missing header")
	require.NotEmpty(t, result.Assertions)
	assert.False(t, result.Assertions[0].Result.Passed)
	assert.Contains(t, result.Assertions[0].Result.Error, "not present")
}

func TestV2BackwardCompatibility(t *testing.T) {
	t.Parallel()

	input := `sequenceDiagram
  %% @name basic-call
  %% @timeout 10s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`
	td, err := parser.Parse(input)
	require.NoError(t, err)

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	// UAC receives 200 OK for INVITE and 200 OK for BYE.
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}
	r := New(td, endpoints, nil)
	result := r.Run(context.Background())

	assert.True(t, result.Passed, "v0.1.x test should still pass")
	assert.Empty(t, result.Assertions, "v0.1.x should have no assertions")
	assert.Equal(t, "basic-call", result.Name)
}
