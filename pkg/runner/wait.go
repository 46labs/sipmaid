package runner

import (
	"context"
	"slices"
	"time"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
)

const (
	// cleanupTimeout bounds the cleanup: subscription waits, BYEs and
	// their finals.
	cleanupTimeout = 3 * time.Second
	// referNotifyWait is how long cleanup gives an open refer subscription
	// to see its NOTIFY-terminated before the BYE.
	referNotifyWait = 500 * time.Millisecond
	// byeFinalCeiling bounds the wait for the cleanup BYEs' final
	// responses. A peer that never answers runs it out: sipmaid's own UAS
	// answers no BYE a step does not expect.
	byeFinalCeiling = 500 * time.Millisecond
	// auditQuiet is how long no endpoint may log a SIP message before the
	// audit: one landing later is not the scenario's. auditQuietCeiling
	// bounds the wait against a peer that keeps sending.
	auditQuiet        = 100 * time.Millisecond
	auditQuietCeiling = 3 * time.Second
	// ackHandledCeiling bounds the wait for a controlled receiver to handle
	// an ACK with SDP from a controlled sender. One that never arrives (a
	// proxy in between that absorbs it) runs it out; the step still passes.
	ackHandledCeiling = time.Second
	// mediaTail is how long a media step that judges its media keeps
	// collecting after the media ends.
	mediaTail = 200 * time.Millisecond
	// verifyTail is mediaTail for a step with a recording to verify.
	verifyTail = time.Second
	// echoPoll is how often the echo check samples the RTP counters.
	echoPoll = 100 * time.Millisecond
	// roundTripCeiling bounds, from the step's start, the wait for a report
	// echoing an SR: three of diago's 5 s intervals.
	roundTripCeiling = 15 * time.Second
)

// awaitRoundTrips keeps the step's collectors running until every
// participant asserting rtcp_round_trip has seen one, start+roundTripCeiling
// passes, or ctx ends. A step that already saw them returns at once.
func (r *Runner) awaitRoundTrips(ctx context.Context, step types.Step, start time.Time) {
	if step.Media == nil {
		return
	}
	var waiting []*mediapkg.Collector
	for _, n := range r.trackedTargets(step, "rtcp_round_trip") {
		if c := r.lastMediaCollectors[n]; c != nil {
			waiting = append(waiting, c)
		}
	}
	deadline := time.NewTimer(time.Until(start.Add(roundTripCeiling)))
	defer deadline.Stop()
	tick := time.NewTicker(echoPoll)
	defer tick.Stop()
	for {
		waiting = slices.DeleteFunc(waiting, func(c *mediapkg.Collector) bool { return c.Stats().RTCPRoundTrips > 0 })
		if len(waiting) == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-tick.C:
		}
	}
}

// awaitQuiet returns once no endpoint has logged a SIP message, sent or
// received, for window, or when ctx ends. A message logged meanwhile
// restarts the window.
func (r *Runner) awaitQuiet(ctx context.Context, window time.Duration) {
	for {
		var last time.Time
		for _, ep := range r.endpoints {
			if t := ep.LastMessage(); t.After(last) {
				last = t
			}
		}
		wait := time.Until(last.Add(window))
		if wait <= 0 {
			return
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
