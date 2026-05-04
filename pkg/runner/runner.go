// Package runner executes SIP test scenarios step by step.
// It takes a TestDefinition (from the parser) and a map of Endpoints,
// then runs each step sequentially, collecting results.
package runner

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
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
	Index      int
	Expected   string
	Actual     string
	Passed     bool
	Skipped    bool
	Duration   time.Duration
	AudioScore float64
	Error      error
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

	// Send BYE to clean up established dialogs regardless of test result.
	// Without this, failed tests leave calls open in the SBC until timeout.
	r.cleanupDialogs(ctx)

	// Post-test audit: wait briefly for any late messages, then check each
	// endpoint's message log. Every message must be accounted for by a step.
	if result.Passed {
		time.Sleep(100 * time.Millisecond) // allow late messages to arrive
		if auditErr := r.auditMessages(); auditErr != nil {
			result.Passed = false
			result.Error = auditErr
		}
	}

	result.Duration = time.Since(start)
	return result
}

// auditMessages checks that every message in each endpoint's log was
// accounted for by a test step. Returns an error describing any unexpected
// messages.
func (r *Runner) auditMessages() error {
	// Build expected message counts per endpoint from the test steps.
	// For each step, the sender logs an outbound and the receiver logs an inbound.
	expected := make(map[string]int)
	for _, step := range r.td.Steps {
		if step.Type == types.StepTypeMedia {
			continue // media steps don't produce SIP messages
		}
		if _, ok := r.endpoints[step.From]; ok {
			expected[step.From]++
		}
		if _, ok := r.endpoints[step.To]; ok {
			expected[step.To]++
		}
	}

	var problems []string
	for name, ep := range r.endpoints {
		log := ep.MessageLog()
		if log == nil {
			continue // mock endpoints don't track messages
		}
		exp := expected[name]
		if len(log) != exp {
			var details []string
			for i, msg := range log {
				if i >= exp {
					desc := msg.Direction + " "
					if msg.Method != "" {
						desc += msg.Method
					} else {
						desc += fmt.Sprintf("%d", msg.Status)
					}
					details = append(details, desc)
				}
			}
			problems = append(problems,
				fmt.Sprintf("%s: expected %d messages, got %d (unexpected: %v)",
					name, exp, len(log), details))
		}
	}

	if len(problems) > 0 {
		return fmt.Errorf("audit failed:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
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

	// If the receiver is not controlled (e.g. a DUT passthrough), the response
	// was sent and will propagate through the DUT. Nothing to expect here.
	if _, ok := r.endpoints[step.To]; !ok {
		return StepResult{
			Index:    step.Index,
			Expected: label,
			Passed:   true,
			Duration: time.Since(start),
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

// executeMedia triggers playback and/or recording on the appropriate
// endpoints, then optionally compares the recorded audio against the
// reference file using normalized cross-correlation.
func (r *Runner) executeMedia(ctx context.Context, step types.Step, start time.Time) StepResult {
	label := stepLabel(step)
	sr := StepResult{Index: step.Index, Expected: label}

	if step.Media == nil {
		sr.Passed = true
		sr.Duration = time.Since(start)
		return sr
	}

	mc := step.Media

	// Determine endpoints for play and record.
	// PlayFile plays from step.From endpoint (or first controlled endpoint).
	// Verify records on step.To endpoint (or based on mc.Verify).
	var playEP, recordEP endpoint.Endpoint

	if mc.PlayFile != "" {
		if ep, ok := r.endpoints[step.From]; ok {
			playEP = ep
		} else {
			// Fall back to any controlled endpoint.
			for _, ep := range r.endpoints {
				playEP = ep
				break
			}
		}
	}

	if mc.Verify != types.MediaVerifyNone && mc.Verify != "" {
		// Record on the opposite side from the player.
		if ep, ok := r.endpoints[step.To]; ok {
			recordEP = ep
		}
	}

	// Start recording before playback so we capture everything.
	recordFile := ""
	if recordEP != nil {
		recordFile = fmt.Sprintf("/tmp/sipmaid-recording-%d-%d.wav", time.Now().UnixNano(), step.Index)
		if err := recordEP.RecordAudio(ctx, recordFile); err != nil {
			sr.Error = fmt.Errorf("start recording: %w", err)
			sr.Duration = time.Since(start)
			return sr
		}
	}

	// Play audio (blocks for duration of file or context timeout).
	if playEP != nil && mc.PlayFile != "" {
		mediaCtx := ctx
		if mc.Duration > 0 {
			var cancel context.CancelFunc
			mediaCtx, cancel = context.WithTimeout(ctx, mc.Duration+500*time.Millisecond)
			defer cancel()
		}
		if err := playEP.PlayAudio(mediaCtx, mc.PlayFile); err != nil && ctx.Err() == nil {
			sr.Error = fmt.Errorf("playback: %w", err)
			sr.Duration = time.Since(start)
			return sr
		}
	} else if mc.Duration > 0 {
		// No playback, just wait for duration (recording only).
		select {
		case <-time.After(mc.Duration):
		case <-ctx.Done():
		}
	}

	// Small delay for last RTP packets to arrive.
	time.Sleep(200 * time.Millisecond)

	// Stop recording and compare audio.
	if recordEP != nil {
		recordedPath, err := recordEP.StopRecording()
		if err != nil {
			sr.Error = fmt.Errorf("stop recording: %w", err)
			sr.Duration = time.Since(start)
			return sr
		}

		// Audio comparison if we have both reference and recording.
		if mc.PlayFile != "" && recordedPath != "" {
			score, err := audio.CompareWAVFiles(mc.PlayFile, recordedPath)
			if err != nil {
				sr.Error = fmt.Errorf("audio comparison: %w", err)
				sr.Duration = time.Since(start)
				return sr
			}
			sr.AudioScore = score

			threshold := mc.Threshold
			if threshold == 0 {
				threshold = 0.7
			}
			if score < threshold {
				sr.Error = fmt.Errorf("audio match %.2f below threshold %.2f", score, threshold)
				sr.Duration = time.Since(start)
				return sr
			}
		}

		// Clean up temp recording.
		if recordedPath != "" {
			_ = os.Remove(recordedPath)
		}
	}

	sr.Passed = true
	sr.Actual = label
	sr.Duration = time.Since(start)
	return sr
}

// cleanupDialogs sends BYE from any controlled endpoint that has an
// established dialog. This prevents stale calls in the SBC after test failure.
func (r *Runner) cleanupDialogs(ctx context.Context) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	for _, ep := range r.endpoints {
		byeStep := types.Step{
			Method: "BYE",
			Type:   types.StepTypeSend,
		}
		// Send returns an error if no dialog is established — that's fine.
		_ = ep.Send(cleanupCtx, byeStep)
	}
	// Brief wait for BYE responses.
	time.Sleep(500 * time.Millisecond)
}

// stepTimeout returns the step's configured timeout, or the default of 5s.
func stepTimeout(step types.Step) time.Duration {
	if step.Timeout > 0 {
		return step.Timeout
	}
	return defaultStepTimeout
}

// stepLabel returns a human-readable label for a step, e.g. "UAC -> UAS: INVITE".
// For media steps it uses the step's Label field (e.g. "RTP Media").
func stepLabel(step types.Step) string {
	if step.Type == types.StepTypeMedia && step.Label != "" {
		return step.Label
	}
	method := step.Method
	if step.StatusCode != 0 {
		method = fmt.Sprintf("%d %s", step.StatusCode, step.Method)
	}
	return fmt.Sprintf("%s -> %s: %s", step.From, step.To, method)
}
