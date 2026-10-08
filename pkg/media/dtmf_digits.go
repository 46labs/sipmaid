package media

import (
	"fmt"
	"sort"

	"github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
)

// dtmfDigits maps RFC 4733 event codes to their characters.
const dtmfDigits = "0123456789*#ABCD"

// DTMFString renders the received telephone-events as the digit string the
// sender dialled, in start-timestamp order. One event per start timestamp
// (the collector merges an event's update and end packets), and only events
// whose end packet arrived count: a digit whose end was lost is not a
// received digit. A flash event (16) renders as "!".
func DTMFString(events []DTMFEvent) string {
	sorted := make([]DTMFEvent, 0, len(events))
	for _, ev := range events {
		if ev.EndOfEvent {
			sorted = append(sorted, ev)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].SSRC != sorted[j].SSRC {
			return sorted[i].SSRC < sorted[j].SSRC
		}
		return sorted[i].StartTimestamp < sorted[j].StartTimestamp
	})
	out := make([]byte, 0, len(sorted))
	for _, ev := range sorted {
		if int(ev.Event) < len(dtmfDigits) {
			out = append(out, dtmfDigits[ev.Event])
		} else {
			out = append(out, '!')
		}
	}
	return string(out)
}

// EvaluateDTMFDigits is the `dtmf=<digits>` media property: the digits
// received on this leg must equal expected.
func EvaluateDTMFDigits(stats Stats, expected string) assert.Result {
	rule := types.AssertRule{Domain: types.AssertMedia, Subject: "dtmf", Operator: types.AssertEquals, Value: expected}
	got := DTMFString(stats.DTMFEvents)
	if got != expected {
		return assert.Result{Rule: rule, Passed: false, Actual: got, Error: fmt.Sprintf("received DTMF %q, want %q", got, expected)}
	}
	return assert.Result{Rule: rule, Passed: true, Actual: got}
}
