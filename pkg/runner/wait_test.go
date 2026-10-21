package runner

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// TestDrainJudges: a media step judges its media, and so keeps collecting
// for mediaTail, when it has media assertions or a recording to verify.
func TestDrainJudges(t *testing.T) {
	for _, tc := range []struct {
		name       string
		assertions []types.MediaAssertRule
		recordings []recordJob
		judges     bool
	}{
		{"nothing judged", nil, nil, false},
		{"a recording that only drives reads", nil, []recordJob{{name: "UAC"}}, false},
		{"media assertions", []types.MediaAssertRule{{Participant: "UAC", Checks: []string{"rtcp_present"}}}, nil, true},
		{"audio verify", nil, []recordJob{{name: "UAC", verify: true}}, true},
	} {
		m := &mediaOp{mc: &types.MediaConfig{Assertions: tc.assertions}, recordings: tc.recordings}
		assert.Equal(t, tc.judges, m.judges(), tc.name)
	}
}

// quietMock reports the last arrival its function gives.
type quietMock struct {
	*endpoint.Mock
	last func() time.Time
}

func (m *quietMock) LastMessage() time.Time { return m.last() }

func TestAwaitQuiet(t *testing.T) {
	runner := func(last func() time.Time) *Runner {
		ep := &quietMock{Mock: endpoint.NewMock("UAC"), last: last}
		return New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": ep}, variables.New())
	}
	const window = 20 * time.Millisecond

	// The cases that return at once use an hour-long window: a wait would
	// hold the test until its deadline.
	t.Run("nothing logged returns at once", func(t *testing.T) {
		runner(func() time.Time { return time.Time{} }).awaitQuiet(context.Background(), time.Hour)
	})
	t.Run("a message older than the window returns at once", func(t *testing.T) {
		old := time.Now().Add(-2 * time.Hour)
		runner(func() time.Time { return old }).awaitQuiet(context.Background(), time.Hour)
	})
	t.Run("a cancelled ctx returns at once", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		at := time.Now()
		runner(func() time.Time { return at }).awaitQuiet(ctx, time.Hour)
	})
	t.Run("a fresh message waits out the window", func(t *testing.T) {
		at := time.Now()
		runner(func() time.Time { return at }).awaitQuiet(context.Background(), window)
		assert.GreaterOrEqual(t, time.Since(at), window)
	})
	t.Run("a message during the wait restarts it", func(t *testing.T) {
		var reads int
		var last time.Time
		arrival := func() time.Time {
			reads++
			if reads <= 2 {
				last = time.Now()
			}
			return last
		}
		start := time.Now()
		runner(arrival).awaitQuiet(context.Background(), window)
		assert.Equal(t, 3, reads, "two messages, then the window passes")
		assert.GreaterOrEqual(t, time.Since(start), 2*window)
	})
}

// finalMock reports a BYE's final once final is closed; until then the
// peer is silent. It records how its wait ended and the time it was given.
type finalMock struct {
	*mockWithDialog
	final     chan struct{}
	bounded   bool
	remaining time.Duration
	err       error
}

func (m *finalMock) AwaitFinal(ctx context.Context, _ endpoint.RequestCopy) error {
	if d, ok := ctx.Deadline(); ok {
		m.bounded, m.remaining = true, time.Until(d)
	}
	select {
	case <-m.final:
	case <-ctx.Done():
		m.err = ctx.Err()
	}
	return m.err
}

// TestCleanupWaitsForByeFinal: cleanup waits for each BYE's final response
// whatever the dialog's phase, byeFinalCeiling at most. A BYE sent mid
// re-INVITE leaves the dialog in PhaseUpdating, so the phase cannot be the
// signal.
func TestCleanupWaitsForByeFinal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		updating bool
		answered bool
	}{
		{"answered dialog, final arrives", false, true},
		{"answered dialog, silent peer", false, false},
		{"dialog mid re-INVITE, final arrives", true, true},
		{"dialog mid re-INVITE, silent peer", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ep := &finalMock{mockWithDialog: newMockWithDialog("UAC"), final: make(chan struct{})}
			ep.dm.Set("default")
			ds := ep.dm.Active()
			ds.SetPeerName("peer")
			events := []dialog.Event{dialog.EventInviteSent, dialog.EventAnswered, dialog.EventAckSent}
			if tc.updating {
				events = append(events, dialog.EventReInviteSent)
			}
			for _, ev := range events {
				require.NoError(t, ds.Transition(ev))
			}
			if tc.answered {
				close(ep.final)
			}
			r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": ep}, variables.New())
			r.cleanupDialogs()

			assert.Len(t, ep.Sent(), 1, "one BYE")
			assert.True(t, ep.bounded, "the wait has a deadline")
			assert.LessOrEqual(t, ep.remaining, byeFinalCeiling, "the ceiling bounds it, not the cleanup timeout")
			if tc.answered {
				assert.NoError(t, ep.err, "the final ended the wait")
			} else {
				assert.ErrorIs(t, ep.err, context.DeadlineExceeded, "the ceiling ended the wait")
			}
		})
	}
}

func TestWaitForSubscriptionTermination(t *testing.T) {
	t.Run("returns on NOTIFY-terminated", func(t *testing.T) {
		ds := dialog.NewState("call")
		ds.CreateSubscription("refer", 1)
		go ds.SetSubscriptionState("refer", 1, dialog.SubscriptionTerminated, "noresource")
		waitForSubscriptionTermination(context.Background(), ds, "refer", time.Minute)
		assert.False(t, ds.HasOpenSubscription("refer"))
	})
	t.Run("a nil dialog returns", func(t *testing.T) {
		waitForSubscriptionTermination(context.Background(), nil, "refer", time.Minute)
	})
	t.Run("an open subscription runs out the ceiling", func(t *testing.T) {
		ds := dialog.NewState("call")
		ds.CreateSubscription("refer", 1)
		start := time.Now()
		waitForSubscriptionTermination(context.Background(), ds, "refer", 20*time.Millisecond)
		assert.GreaterOrEqual(t, time.Since(start), 20*time.Millisecond)
		assert.True(t, ds.HasOpenSubscription("refer"))
	})
}
