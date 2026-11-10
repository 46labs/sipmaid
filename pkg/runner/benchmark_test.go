package runner

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
)

// successFactory always queues a 200 OK response so every call passes.
func successFactory(from, to string, _ bool) (map[string]endpoint.Endpoint, error) {
	uac := endpoint.NewMock("UAC")
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
	return map[string]endpoint.Endpoint{"UAC": uac}, nil
}

// minimalTD returns a TestDefinition with a single response step that the
// mock factory's queued 200 OK will satisfy.
func minimalTD() *types.TestDefinition {
	return &types.TestDefinition{
		Name:    "bench-test",
		Timeout: 2 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index:      0,
				From:       "UAC",
				To:         "UAC",
				StatusCode: 200,
				Method:     "INVITE",
				Type:       types.StepTypeResponse,
				Timeout:    500 * time.Millisecond,
			},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:           2,
			Concurrency:   2,
			Duration:      500 * time.Millisecond,
			PassThreshold: 95.0,
		},
	}
}

// TestBenchmarkRunner_Basic verifies that at least some calls are executed
// over a 500ms window at 2 CPS.
func TestBenchmarkRunner_Basic(t *testing.T) {
	t.Parallel()

	td := minimalTD()

	br := NewBenchmarkRunner(td, successFactory, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	result := br.Run(ctx)

	if result.TotalCalls == 0 {
		t.Error("expected TotalCalls > 0, got 0")
	}
	t.Logf("Basic: TotalCalls=%d Successful=%d Failed=%d", result.TotalCalls, result.Successful, result.Failed)
}

// TestBenchmarkRunner_CallsStop verifies count-gated dispatch: with Duration=0
// and Calls set, the runner dispatches exactly Calls calls (not zero — which
// would happen if WithTimeout(ctx, 0) fired immediately) and then drains.
func TestBenchmarkRunner_CallsStop(t *testing.T) {
	t.Parallel()

	td := minimalTD()
	td.Benchmark = &types.BenchmarkConfig{
		CPS:           1000, // high rate so the call cap, not the rate, bounds it
		Concurrency:   10,
		Calls:         25, // exact dispatch cap
		Duration:      0,  // count-gated; must NOT exit immediately
		PassThreshold: 95.0,
	}

	br := NewBenchmarkRunner(td, successFactory, nil)
	// Outer deadline is a safety net; a working count-stop finishes far sooner.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	result := br.Run(ctx)

	if result.TotalCalls != 25 {
		t.Errorf("expected exactly 25 calls dispatched, got %d", result.TotalCalls)
	}
}

// TestBenchmarkRunner_Concurrency verifies that PeakConc never exceeds the
// configured Concurrency limit (3) even at high CPS (100).
func TestBenchmarkRunner_Concurrency(t *testing.T) {
	t.Parallel()

	td := &types.TestDefinition{
		Name:    "conc-test",
		Timeout: 2 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index:      0,
				From:       "UAC",
				To:         "UAC",
				StatusCode: 200,
				Method:     "INVITE",
				Type:       types.StepTypeResponse,
				Timeout:    500 * time.Millisecond,
			},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:           100,
			Concurrency:   3,
			Duration:      200 * time.Millisecond,
			PassThreshold: 0, // no threshold required
		},
	}

	br := NewBenchmarkRunner(td, successFactory, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	result := br.Run(ctx)

	if result.PeakConc > 3 {
		t.Errorf("PeakConc = %d, expected <= 3", result.PeakConc)
	}
	t.Logf("Concurrency: TotalCalls=%d PeakConc=%d", result.TotalCalls, result.PeakConc)
}

// TestBenchmarkRunner_PassThreshold verifies that when every 3rd call has no
// response queued (causing a timeout), the result is marked as failed when the
// threshold is 100%.
func TestBenchmarkRunner_PassThreshold(t *testing.T) {
	t.Parallel()

	var callCount atomic.Int32
	// Factory that fails every 3rd call by not queuing a response.
	thresholdFactory := func(from, to string, _ bool) (map[string]endpoint.Endpoint, error) {
		n := callCount.Add(1)
		uac := endpoint.NewMock("UAC")
		if n%3 != 0 {
			uac.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
		}
		// On every 3rd call, no response is queued — Expect will timeout.
		return map[string]endpoint.Endpoint{"UAC": uac}, nil
	}

	td := &types.TestDefinition{
		Name:    "threshold-test",
		Timeout: 1 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index:      0,
				From:       "UAC",
				To:         "UAC",
				StatusCode: 200,
				Method:     "INVITE",
				Type:       types.StepTypeResponse,
				Timeout:    200 * time.Millisecond, // short timeout so failures are fast
			},
		},
		Benchmark: &types.BenchmarkConfig{
			CPS:           10,
			Concurrency:   5,
			Duration:      500 * time.Millisecond,
			PassThreshold: 100.0, // 100% required — any failure causes Passed=false
		},
	}

	br := NewBenchmarkRunner(td, thresholdFactory, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	result := br.Run(ctx)

	if result.Passed {
		t.Error("expected result.Passed == false when some calls timed out with 100% threshold")
	}
	if result.Failed == 0 {
		t.Error("expected Failed > 0 when every 3rd call has no response")
	}
	t.Logf("PassThreshold: TotalCalls=%d Successful=%d Failed=%d Passed=%v",
		result.TotalCalls, result.Successful, result.Failed, result.Passed)
}

// TestBenchmarkRunner_Paced verifies dispatch follows the rate from the first
// call: a token bucket holding a second of calls would start them all at once.
func TestBenchmarkRunner_Paced(t *testing.T) {
	t.Parallel()

	td := minimalTD()
	td.Benchmark = &types.BenchmarkConfig{CPS: 1000, Concurrency: 1000, Calls: 200, PassThreshold: 95.0}
	var mu sync.Mutex
	var starts []time.Time
	factory := func(from, to string, media bool) (map[string]endpoint.Endpoint, error) {
		mu.Lock()
		starts = append(starts, time.Now())
		mu.Unlock()
		return successFactory(from, to, media)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	NewBenchmarkRunner(td, factory, nil).Run(ctx)

	slices.SortFunc(starts, time.Time.Compare)
	// 200 calls at 1000 CPS span 190 ms after a 10-call (10 ms) burst.
	if span := starts[len(starts)-1].Sub(starts[0]); span < 150*time.Millisecond {
		t.Fatalf("200 calls at 1000 CPS started within %v, want them paced over about 190ms", span)
	}
}

// TestBenchmarkRunner_MediaSample: the factory opens a media call only for a
// sampled call; @media.sample 0 samples none, and a scenario with no media
// step samples none whatever the percentage.
func TestBenchmarkRunner_MediaSample(t *testing.T) {
	t.Parallel()

	hold := types.Step{Type: types.StepTypeMedia, From: "UAC", Media: &types.MediaConfig{Duration: time.Millisecond}}
	for _, tc := range []struct {
		name  string
		pct   *float64
		media bool
		want  int
	}{
		{name: "0 samples none", pct: new(0.0), media: true, want: 0},
		{name: "100 samples every call", pct: new(100.0), media: true, want: 300},
		{name: "no media step samples none", pct: new(100.0), want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			td := minimalTD()
			if tc.media {
				td.Steps = append(td.Steps, hold)
			}
			td.Benchmark = &types.BenchmarkConfig{CPS: 10000, Concurrency: 300, Calls: 300, MediaSamplePct: tc.pct}
			var sampled atomic.Int32
			factory := func(from, to string, media bool) (map[string]endpoint.Endpoint, error) {
				if media {
					sampled.Add(1)
				}
				return successFactory(from, to, media)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			NewBenchmarkRunner(td, factory, nil).Run(ctx)
			if got := int(sampled.Load()); got != tc.want {
				t.Fatalf("%d of 300 calls sampled, want %d", got, tc.want)
			}
		})
	}
}
