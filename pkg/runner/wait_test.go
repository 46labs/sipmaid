package runner

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// TestDrainJudges: a media step judges its media, and so keeps collecting
// for mediaTail, when it has media assertions or a recording to verify.
func TestDrainJudges(t *testing.T) {
	t.Parallel()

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

// TestDrainTail: a recording to verify waits verifyTail, so a last play that
// lands late is still recorded; other judged media wait mediaTail.
func TestDrainTail(t *testing.T) {
	t.Parallel()

	asserts := []types.MediaAssertRule{{Participant: "UAC", Checks: []string{"rtcp_present"}}}
	for _, tc := range []struct {
		name       string
		assertions []types.MediaAssertRule
		recordings []recordJob
		diagnostic bool
		tail       time.Duration
	}{
		{"nothing judged", nil, nil, false, 0},
		{"a recording that only drives reads", nil, []recordJob{{name: "UAC"}}, false, 0},
		{"media assertions", asserts, nil, false, mediaTail},
		{"audio verify", nil, []recordJob{{name: "UAC", verify: true}}, false, verifyTail},
		{"audio verify and assertions", asserts, []recordJob{{name: "UAC", verify: true}}, false, verifyTail},
		{"diagnostic audio verify", nil, []recordJob{{name: "UAC", verify: true}}, true, mediaTail},
	} {
		m := &mediaOp{r: &Runner{mediaDiagnostic: tc.diagnostic}, mc: &types.MediaConfig{Assertions: tc.assertions}, recordings: tc.recordings}
		assert.Equal(t, tc.tail, m.tail(), tc.name)
	}
}

// quietMock reports the last arrival its function gives.
type quietMock struct {
	*endpoint.Mock
	last func() time.Time
}

func (m *quietMock) LastMessage() time.Time { return m.last() }

func TestAwaitQuiet(t *testing.T) {
	t.Parallel()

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
	t.Parallel()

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

// TestAuditBeforeCleanup: a scenario that leaves its call up passes the
// audit, and cleanup still sends its BYE once the audit has run (#6).
func TestAuditBeforeCleanup(t *testing.T) {
	t.Parallel()

	uacAddr, uasAddr := loopbackAddr(t), loopbackAddr(t)
	td, err := parser.Parse(fmt.Sprintf(`sequenceDiagram
  %%%% @name no-bye
  %%%% @timeout 10s
  %%%% @participant.UAC bind=%s transport=udp
  %%%% @participant.UAS bind=%s transport=udp
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK
`, uacAddr, uasAddr))
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	addrs := map[string]string{"UAC": uacAddr, "UAS": uasAddr}
	eps := map[string]endpoint.Endpoint{}
	for _, p := range td.Participants {
		ep := endpoint.NewDiago(p.Name)
		ep.SetTargetResolver(func(name string) string { return addrs[name] })
		require.NoError(t, ep.Start(ctx, p), p.Name)
		t.Cleanup(func() { _ = ep.Stop() })
		eps[p.Name] = ep
	}

	res := New(td, eps, variables.New()).Run(ctx)
	require.True(t, res.Passed, describeFailure(res))
	logged := eps["UAC"].MessageLog()
	require.NotEmpty(t, logged)
	last := logged[len(logged)-1]
	assert.Equal(t, "outbound BYE", last.Direction+" "+last.Method, "cleanup's BYE follows the audit")
}

func TestWaitForSubscriptionTermination(t *testing.T) {
	t.Parallel()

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
