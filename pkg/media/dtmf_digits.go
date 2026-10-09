package media

import (
	"fmt"
	"sort"
	"strings"

	"github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
)

// DTMFDigits maps RFC 4733 event codes 0-15 to their characters: the
// alphabet a scenario may dial and assert.
const DTMFDigits = "0123456789*#ABCD"

// DTMFCode returns the RFC 4733 event code for a digit.
func DTMFCode(ch rune) (uint8, bool) {
	i := strings.IndexRune(DTMFDigits, ch)
	if i < 0 {
		return 0, false
	}
	return uint8(i), true //nolint:gosec // i < 16
}

// DTMFString renders the received telephone-events as the digit string the
// sender dialled: grouped by sender (SSRC), each sender's events in
// start-timestamp order. One event per start timestamp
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
		if int(ev.Event) < len(DTMFDigits) {
			out = append(out, DTMFDigits[ev.Event])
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
