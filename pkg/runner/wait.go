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
	// mediaTail is how long a media step that judges its media keeps
	// collecting after the media ends.
	mediaTail = 200 * time.Millisecond
	// verifyTail is mediaTail for a step with a recording to verify.
	verifyTail = time.Second
	// echoPoll is how often the echo check samples the RTP counters.
	echoPoll = 100 * time.Millisecond
	// roundTripCeiling bounds, from the step's start, the wait for the RTCP
	// a check judges (awaitRTCP): three of diago's 5 s intervals.
	roundTripCeiling = 15 * time.Second
)

// rtcpAwaited is what each RTCP check needs to have received before it is
// judged.
var rtcpAwaited = map[string]func(mediapkg.Stats) bool{
	"rtcp_round_trip":        func(s mediapkg.Stats) bool { return s.RTCPRoundTrips > 0 },
	"rtcp_report_ssrc_known": func(s mediapkg.Stats) bool { return s.RTCPRecv.SR+s.RTCPRecv.RR > 0 },
	"rtcp_loss_none":         func(s mediapkg.Stats) bool { return len(s.RTCPBlocksRecv) > 0 },
}

// awaitRTCP keeps the step's collectors running until every participant
// asserting a check of rtcpAwaited has received what it needs,
// start+roundTripCeiling passes, a request received since start waits for a
// step to answer it, or ctx ends. A step that already received it returns at
// once. The checks are judged on what arrived by then: holding a BYE for a
// report would fail the peer's call as well.
func (r *Runner) awaitRTCP(ctx context.Context, step types.Step, start time.Time) {
	if step.Media == nil {
		return
	}
	type wait struct {
		c   *mediapkg.Collector
		got func(mediapkg.Stats) bool
	}
	var waiting []wait
	for check, got := range rtcpAwaited {
		for _, n := range r.trackedTargets(step, check) {
			if c := r.lastMediaCollectors[n]; c != nil {
				waiting = append(waiting, wait{c, got})
			}
		}
	}
	deadline := time.NewTimer(time.Until(start.Add(roundTripCeiling)))
	defer deadline.Stop()
	tick := time.NewTicker(echoPoll)
	defer tick.Stop()
	for {
		waiting = slices.DeleteFunc(waiting, func(w wait) bool { return w.got(w.c.Stats()) })
		if len(waiting) == 0 || r.unansweredSince(start) {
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

// unansweredSince reports whether an endpoint has a request received at t or
// later that no step has answered.
func (r *Runner) unansweredSince(t time.Time) bool {
	for _, ep := range r.endpoints {
		if ep.UnansweredSince(t) {
			return true
		}
	}
	return false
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

// waitFor waits d, a step's @wait, or until ctx ends.
func waitFor(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
