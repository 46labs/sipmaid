// Package runner executes SIP test scenarios step by step.
// It takes a TestDefinition (from the parser) and a map of Endpoints,
// then runs each step sequentially, collecting results.
package runner

import (
	"context"
	"fmt"
	"time"

	"github.com/sipmaid/sipmaid/pkg/endpoint"
	"github.com/sipmaid/sipmaid/pkg/types"
)

const defaultStepTimeout = 5 * time.Second

// Result holds the outcome of a complete test run.
type Result struct {
	Name     string
	Passed   bool
	Duration time.Duration
	Steps    []StepResult
	Error    error
}

// StepResult holds the outcome of a single step execution.
type StepResult struct {
	Index    int
	Expected string
	Actual   string
	Passed   bool
	Skipped  bool
	Duration time.Duration
	Error    error
}

// Runner executes a test definition against a set of endpoints.
type Runner struct {
	td        *types.TestDefinition
	endpoints map[string]endpoint.Endpoint
}

// New creates a Runner for the given test definition and endpoint map.
func New(td *types.TestDefinition, endpoints map[string]endpoint.Endpoint) *Runner {
	return &Runner{
		td:        td,
		endpoints: endpoints,
	}
}

// Run executes all steps in the test definition sequentially.
// It applies the test-level timeout and skips remaining steps on failure.
func (r *Runner) Run(ctx context.Context) Result {
	start := time.Now()

	timeout := r.td.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	result := Result{
		Name:   r.td.Name,
		Passed: true,
	}

	failed := false
	for _, step := range r.td.Steps {
		if failed {
			result.Steps = append(result.Steps, StepResult{
				Index:    step.Index,
				Expected: stepLabel(step),
				Skipped:  true,
			})
			continue
		}

		sr := r.executeStep(ctx, step)
		result.Steps = append(result.Steps, sr)

		if !sr.Passed {
			failed = true
			result.Passed = false
		}
	}

	result.Duration = time.Since(start)
	return result
}

// executeStep dispatches a step to the appropriate executor based on its type.
func (r *Runner) executeStep(ctx context.Context, step types.Step) StepResult {
	start := time.Now()

	switch step.Type {
	case types.StepTypeSend:
		return r.executeSend(ctx, step, start)
	case types.StepTypeResponse:
		return r.executeResponse(ctx, step, start)
	case types.StepTypeMedia:
		return r.executeMedia(ctx, step, start)
	default:
		return StepResult{
			Index:    step.Index,
			Expected: stepLabel(step),
			Passed:   false,
			Duration: time.Since(start),
			Error:    fmt.Errorf("unknown step type: %d", step.Type),
		}
	}
}

// executeSend sends a SIP request from the originating endpoint.
// If the sender is not in the endpoint map (e.g. it is a DUT), it falls
// through to executeExpect on the receiver instead.
func (r *Runner) executeSend(ctx context.Context, step types.Step, start time.Time) StepResult {
	label := stepLabel(step)

	ep, ok := r.endpoints[step.From]
	if !ok {
		// Sender is a DUT — expect the message to arrive at the receiver.
		return r.executeExpect(ctx, step, stepTimeout(step), start)
	}

	if err := ep.Send(ctx, step); err != nil {
		return StepResult{
			Index:    step.Index,
			Expected: label,
			Passed:   false,
			Duration: time.Since(start),
			Error:    fmt.Errorf("send failed: %w", err),
		}
	}

	return StepResult{
		Index:    step.Index,
		Expected: label,
		Actual:   label,
		Passed:   true,
		Duration: time.Since(start),
	}
}

// executeResponse handles a SIP response step. If the sender is a controlled
// endpoint, it sends the response first, then expects it at the receiver.
// If the sender is a DUT, it just expects the response at the receiver.
func (r *Runner) executeResponse(ctx context.Context, step types.Step, start time.Time) StepResult {
	label := stepLabel(step)

	// If the sender is controlled, send the response from that endpoint.
	if sender, ok := r.endpoints[step.From]; ok {
		if err := sender.Send(ctx, step); err != nil {
			return StepResult{
				Index:    step.Index,
				Expected: label,
				Passed:   false,
				Duration: time.Since(start),
				Error:    fmt.Errorf("send response failed: %w", err),
			}
		}
	}

	return r.executeExpect(ctx, step, stepTimeout(step), start)
}

// executeExpect waits for a response on the receiver endpoint and validates
// that the status code matches the expected value.
func (r *Runner) executeExpect(ctx context.Context, step types.Step, timeout time.Duration, start time.Time) StepResult {
	label := stepLabel(step)

	receiver, ok := r.endpoints[step.To]
	if !ok {
		return StepResult{
			Index:    step.Index,
			Expected: label,
			Passed:   false,
			Duration: time.Since(start),
			Error:    fmt.Errorf("receiver endpoint %q not found", step.To),
		}
	}

	got, err := receiver.Expect(ctx, step, timeout)
	if err != nil {
		return StepResult{
			Index:    step.Index,
			Expected: label,
			Passed:   false,
			Duration: time.Since(start),
			Error:    err,
		}
	}

	// Validate status code for response steps.
	if step.StatusCode != 0 && got.StatusCode != step.StatusCode {
		return StepResult{
			Index:    step.Index,
			Expected: label,
			Actual:   fmt.Sprintf("%d %s", got.StatusCode, got.Method),
			Passed:   false,
			Duration: time.Since(start),
			Error:    fmt.Errorf("expected status %d, got %d", step.StatusCode, got.StatusCode),
		}
	}

	return StepResult{
		Index:    step.Index,
		Expected: label,
		Actual:   label,
		Passed:   true,
		Duration: time.Since(start),
	}
}

// executeMedia is a placeholder for media operations. It waits for the
// configured duration and returns a passing result.
func (r *Runner) executeMedia(_ context.Context, step types.Step, start time.Time) StepResult {
	label := stepLabel(step)

	if step.Media != nil && step.Media.Duration > 0 {
		time.Sleep(step.Media.Duration)
	}

	return StepResult{
		Index:    step.Index,
		Expected: label,
		Actual:   label,
		Passed:   true,
		Duration: time.Since(start),
	}
}

// stepTimeout returns the step's configured timeout, or the default of 5s.
func stepTimeout(step types.Step) time.Duration {
	if step.Timeout > 0 {
		return step.Timeout
	}
	return defaultStepTimeout
}

// stepLabel returns a human-readable label for a step, e.g. "UAC -> UAS: INVITE".
func stepLabel(step types.Step) string {
	method := step.Method
	if step.StatusCode != 0 {
		method = fmt.Sprintf("%d %s", step.StatusCode, step.Method)
	}
	return fmt.Sprintf("%s -> %s: %s", step.From, step.To, method)
}
