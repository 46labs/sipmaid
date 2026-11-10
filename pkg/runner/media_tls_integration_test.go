package runner

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntegration_MediaAndTLS(t *testing.T) {
	t.Parallel()

	// Both a TLS assertion and media check assertions are placed on the same
	// media step. Within a single step, step.Assertions and step.Media.Assertions
	// are both evaluated regardless of individual assertion outcomes, so all
	// results are collected even when some assertions fail.
	td := &types.TestDefinition{
		Name: "integration-media-tls",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Transport: "tls"},
			{Name: "DUT", Type: types.ParticipantTypeDUT, Transport: "tls"},
			{Name: "UAS", Type: types.ParticipantTypeSIP, Transport: "tls"},
		},
		Steps: []types.Step{
			{
				Index: 0,
				Type:  types.StepTypeMedia,
				From:  "UAC",
				To:    "UAS",
				Label: "RTP Media",
				// TLS assertion on a media step: runner evaluates step.Assertions
				// for all step types, then step.Media.Assertions for media steps.
				Assertions: []types.AssertRule{
					{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertRange, Value: ">=1.2"},
				},
				Media: &types.MediaConfig{
					Duration: 50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{
							Participant: "UAC",
							Checks:      []string{"ssrc_stable", "rtcp_present", "bidirectional"},
						},
						{
							Participant: "UAC",
							Checks:      []string{"rtcp_passthrough"},
						},
					},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}
	vars := variables.New()

	result := New(td, endpoints, vars).Run(context.Background())

	// Collect assertions by domain.
	var tlsAsserts, mediaAsserts []report.AssertionResult
	for _, a := range result.Assertions {
		switch a.Result.Rule.Domain {
		case types.AssertTLS:
			tlsAsserts = append(tlsAsserts, a)
		case types.AssertMedia:
			mediaAsserts = append(mediaAsserts, a)
		}
	}

	// TLS: should fail with "no TLS" (mock has no real TLS), not "not yet implemented"
	require.Len(t, tlsAsserts, 1)
	assert.False(t, tlsAsserts[0].Result.Passed)
	assert.Contains(t, tlsAsserts[0].Result.Error, "no TLS")

	// Media local checks: should fail with real reasons (no RTP packets), not "not yet implemented"
	localChecks := 0
	crossLegChecks := 0
	for _, ma := range mediaAsserts {
		assert.False(t, ma.Result.Passed)
		assert.NotContains(t, ma.Result.Error, "not yet implemented")
		if ma.Result.Rule.Subject == "rtcp_passthrough" {
			assert.Contains(t, ma.Result.Error, "cross-leg")
			crossLegChecks++
		} else {
			localChecks++
		}
	}
	assert.Equal(t, 3, localChecks)    // ssrc_stable, rtcp_present, bidirectional
	assert.Equal(t, 1, crossLegChecks) // rtcp_passthrough
}
