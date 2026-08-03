package runner

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBenchmarkIntegration_FullRun(t *testing.T) {
	td := &types.TestDefinition{
		Name: "integration-bench",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Bind: "127.0.0.1:0"},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{Index: 0, Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE"},
			{Index: 1, Type: types.StepTypeResponse, From: "DUT", To: "UAC", Method: "INVITE", StatusCode: 200},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:           10,
			Concurrency:   5,
			Duration:      500 * time.Millisecond,
			PassThreshold: 90,
		},
	}

	callFactory := func(from, to string, _ bool) (map[string]endpoint.Endpoint, error) {
		uac := endpoint.NewMock("UAC")
		uac.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
		return map[string]endpoint.Endpoint{"UAC": uac}, nil
	}

	br := NewBenchmarkRunner(td, callFactory, nil)
	result := br.Run(context.Background())

	require.Greater(t, result.TotalCalls, 0)
	assert.True(t, result.Passed)
	assert.Equal(t, 100.0, result.PassPercent)
	assert.Equal(t, 0, result.Failed)
	assert.Greater(t, result.Latency.P50, time.Duration(0))

	// Render report to verify no panics.
	md := report.RenderBenchmark(result)
	assert.Contains(t, md, "integration-bench")
	assert.Contains(t, md, "PASS")
}

func TestBenchmarkIntegration_WithRamp(t *testing.T) {
	td := &types.TestDefinition{
		Name: "bench-ramp",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Bind: "127.0.0.1:0"},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{Index: 0, Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE"},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:           10,
			Concurrency:   10,
			Duration:      600 * time.Millisecond,
			PassThreshold: 0,
			RampUp: &types.RampConfig{
				From:     1,
				To:       10,
				Duration: 400 * time.Millisecond,
			},
		},
	}

	callFactory := func(from, to string, _ bool) (map[string]endpoint.Endpoint, error) {
		uac := endpoint.NewMock("UAC")
		uac.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
		return map[string]endpoint.Endpoint{"UAC": uac}, nil
	}

	br := NewBenchmarkRunner(td, callFactory, nil)
	result := br.Run(context.Background())

	assert.Greater(t, result.TotalCalls, 0)
}

func TestBenchmarkIntegration_MediaSamplingSemantics(t *testing.T) {
	// Test that:
	// 1. Unsampled calls skip media assertions entirely
	// 2. Sampled media failures are non-gating (don't fail the call)
	td := &types.TestDefinition{
		Name: "bench-media-sampling",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Bind: "127.0.0.1:0"},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{Index: 0, Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE"},
			{
				Index: 1,
				Type:  types.StepTypeMedia,
				From:  "UAC",
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Duration: 10 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						// This will always fail with mocks (no real RTP).
						{Participant: "UAC", Checks: []string{"bidirectional"}},
					},
				},
			},
			// BYE after media — exercises the skipped-step path. If media fails
			// and causes this to be skipped, it must NOT count as a non-media failure.
			{Index: 2, Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "BYE"},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:            5,
			Concurrency:    5,
			Duration:       400 * time.Millisecond,
			PassThreshold:  90,
			MediaSamplePct: 100, // sample ALL calls so we can verify semantics
		},
	}

	callFactory := func(from, to string, _ bool) (map[string]endpoint.Endpoint, error) {
		uac := endpoint.NewMock("UAC")
		uac.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
		// Queue BYE response too in case it's not skipped.
		uac.QueueResponse(types.Step{StatusCode: 200, Method: "BYE"})
		return map[string]endpoint.Endpoint{"UAC": uac}, nil
	}

	br := NewBenchmarkRunner(td, callFactory, nil)
	result := br.Run(context.Background())

	// All calls should PASS because media failures are non-gating.
	// The SIP flow itself succeeds (INVITE -> 200 OK).
	assert.True(t, result.Passed, "benchmark should pass — media failures are non-gating")
	assert.Equal(t, 100.0, result.PassPercent, "all calls should be marked successful")
	assert.Equal(t, 0, result.Failed)

	// But media sampling should report failures (bidirectional fails with no RTP).
	assert.Greater(t, result.MediaSampled, 0, "should have sampled calls")
	assert.Greater(t, result.MediaFailed, 0, "media should fail (no real RTP)")
}

func TestBenchmarkIntegration_UnsampledSkipsMedia(t *testing.T) {
	// With MediaSamplePct=0, no calls should execute media steps.
	// We verify by using a media step that would fail if executed.
	td := &types.TestDefinition{
		Name: "bench-unsampled",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Bind: "127.0.0.1:0"},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{Index: 0, Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE"},
			{
				Index: 1,
				Type:  types.StepTypeMedia,
				From:  "UAC",
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Duration: 10 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "UAC", Checks: []string{"bidirectional"}},
					},
				},
			},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:            5,
			Concurrency:    5,
			Duration:       400 * time.Millisecond,
			PassThreshold:  100, // require 100% pass
			MediaSamplePct: -1,  // negative disables sampling entirely
		},
	}

	callFactory := func(from, to string, _ bool) (map[string]endpoint.Endpoint, error) {
		uac := endpoint.NewMock("UAC")
		uac.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
		return map[string]endpoint.Endpoint{"UAC": uac}, nil
	}

	br := NewBenchmarkRunner(td, callFactory, nil)
	result := br.Run(context.Background())

	// All calls should pass because media steps are stripped entirely.
	assert.True(t, result.Passed, "benchmark should pass when media is not sampled")
	assert.Equal(t, 100.0, result.PassPercent)
	assert.Equal(t, 0, result.Failed)
	// No media sampling should have occurred.
	assert.Equal(t, 0, result.MediaSampled)
}
