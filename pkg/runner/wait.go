package runner

import (
	"context"
	"time"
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
	// echoPoll is how often the echo check samples the RTP counters.
	echoPoll = 100 * time.Millisecond
)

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
