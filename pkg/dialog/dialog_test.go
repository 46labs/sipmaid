package dialog

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewState(t *testing.T) {
	s := NewState("original")
	assert.Equal(t, "original", s.Name)
	assert.Equal(t, PhaseInit, s.Phase)
}

func TestNewStateAutoInitCallIDAndCSeq(t *testing.T) {
	s := NewState("original")
	assert.NotEmpty(t, s.CallID, "Call-ID must be auto-initialized so a fresh dialog can send immediately")
	assert.Equal(t, uint32(1), s.CSeq, "CSeq must start at 1 per RFC 3261 §8.1.1.5")
	assert.Equal(t, uint32(0), s.LastInviteCSeq, "LastInviteCSeq tracks INVITEs actually sent; 0 until first INVITE")
}

func TestNewStateUniqueCallIDs(t *testing.T) {
	// Two named dialogs created back-to-back must not share a Call-ID;
	// otherwise the proxy would treat them as the same dialog and reject
	// the second establishment.
	a := NewState("a")
	b := NewState("b")
	assert.NotEqual(t, a.CallID, b.CallID, "each new dialog must get a unique Call-ID")
}

// TestUASTransitions pins the Round 12 UAS-side path through the FSM:
// receiving an INVITE, sending a 2xx answer, then receiving a BYE and
// confirming with 2xx. Each step uses the receive-side event mirror of
// the UAC path tested in TestHappyPathTransitions.
func TestUASTransitions(t *testing.T) {
	s := NewState("incoming")
	require.NoError(t, s.Transition(EventInviteReceived))
	assert.Equal(t, PhaseRinging, s.Phase)

	require.NoError(t, s.Transition(EventAnswerSent))
	assert.Equal(t, PhaseAnswering, s.Phase, "2xx sent lands in Answering until ACK arrives")

	require.NoError(t, s.Transition(EventAckReceived))
	assert.Equal(t, PhaseAnswered, s.Phase, "ACK receipt completes the establishment")

	require.NoError(t, s.Transition(EventByeReceived))
	assert.Equal(t, PhaseEnding, s.Phase)

	require.NoError(t, s.Transition(EventByeOKSent))
	assert.Equal(t, PhaseTerminated, s.Phase)

	// PhaseHistory captures every step.
	assert.Equal(t,
		[]Phase{PhaseInit, PhaseRinging, PhaseAnswering, PhaseAnswered, PhaseEnding, PhaseTerminated},
		s.PhaseHistory,
	)
}

// TestUASRingingErrorTerminates pins the UAS rejecting an INVITE (sending
// a 3xx-6xx final): the dialog transitions Init → Ringing → Terminated
// without ever reaching Answered.
func TestUASRingingErrorTerminates(t *testing.T) {
	s := NewState("rejected")
	require.NoError(t, s.Transition(EventInviteReceived))
	assert.Equal(t, PhaseRinging, s.Phase)

	require.NoError(t, s.Transition(EventErrorResponse))
	assert.Equal(t, PhaseTerminated, s.Phase)
}

func TestManagerSetNamedDialogIsInitialized(t *testing.T) {
	// The original gap: parser's `%% @dialog name` calls Manager.Set(name)
	// which constructs the state via NewState. Verify the named dialog has
	// Call-ID and CSeq populated, matching the implicit "default" dialog's
	// behavior at endpoint Start time.
	m := NewManager()
	m.Set("call")
	ds := m.Active()
	assert.NotEmpty(t, ds.CallID, "named dialog created via Manager.Set must have Call-ID")
	assert.Equal(t, uint32(1), ds.CSeq, "named dialog created via Manager.Set must have CSeq=1")
}

func TestHappyPathTransitions(t *testing.T) {
	s := NewState("call")

	require.NoError(t, s.Transition(EventInviteSent))
	assert.Equal(t, PhaseDialing, s.Phase)

	require.NoError(t, s.Transition(EventProvisional))
	assert.Equal(t, PhaseEarly, s.Phase)

	require.NoError(t, s.Transition(EventAnswered))
	assert.Equal(t, PhaseAnswering, s.Phase, "2xx received lands in Answering until ACK is sent")

	require.NoError(t, s.Transition(EventAckSent))
	assert.Equal(t, PhaseAnswered, s.Phase, "ACK send completes the establishment")

	require.NoError(t, s.Transition(EventBye))
	assert.Equal(t, PhaseEnding, s.Phase)

	require.NoError(t, s.Transition(EventByeOK))
	assert.Equal(t, PhaseTerminated, s.Phase)
}

func TestHoldResumeTransitions(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseAnswered

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.Phase)

	require.NoError(t, s.Transition(EventHeld))
	assert.Equal(t, PhaseHeld, s.Phase)

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.Phase)

	require.NoError(t, s.Transition(EventResumed))
	assert.Equal(t, PhaseAnswered, s.Phase)
}

func TestDialingDirectToAnswered(t *testing.T) {
	s := NewState("call")

	require.NoError(t, s.Transition(EventInviteSent))
	assert.Equal(t, PhaseDialing, s.Phase)

	require.NoError(t, s.Transition(EventAnswered))
	assert.Equal(t, PhaseAnswering, s.Phase, "fast 2xx still goes through Answering")

	require.NoError(t, s.Transition(EventAckSent))
	assert.Equal(t, PhaseAnswered, s.Phase)
}

func TestCancelTransition(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseDialing

	// CANCEL is no longer instantly terminal — it goes to Cancelling
	// to allow the CANCEL/200 race resolution per RFC 3261 §15.1.2.
	require.NoError(t, s.Transition(EventCancelled))
	assert.Equal(t, PhaseCancelling, s.Phase)

	require.NoError(t, s.Transition(EventCancelConfirmed))
	assert.Equal(t, PhaseCancelled, s.Phase, "487 observed → terminal Cancelled")
}

func TestErrorResponseTransition(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseEarly

	require.NoError(t, s.Transition(EventErrorResponse))
	assert.Equal(t, PhaseTerminated, s.Phase)
}

func TestRejectedReInviteReverts(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseAnswered

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.Phase)

	require.NoError(t, s.Transition(EventReInviteRejected))
	assert.Equal(t, PhaseAnswered, s.Phase)
}

func TestInvalidTransition(t *testing.T) {
	s := NewState("call")
	assert.Equal(t, PhaseInit, s.Phase)

	err := s.Transition(EventBye)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid transition")
}

func TestTransportFailure(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseAnswered

	require.NoError(t, s.Transition(EventTransportFailure))
	assert.Equal(t, PhaseTerminated, s.Phase)
}

func TestTransportFailureFromTerminated(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseTerminated

	err := s.Transition(EventTransportFailure)
	assert.Error(t, err)
}

func TestRejectedReInviteFromHeld(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseHeld

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.Phase)

	require.NoError(t, s.Transition(EventReInviteRejected))
	assert.Equal(t, PhaseHeld, s.Phase)
}

func TestManagerSetAndActive(t *testing.T) {
	m := NewManager()

	m.Set("original")
	assert.Equal(t, "original", m.ActiveName())
	assert.NotNil(t, m.Active())
	assert.Equal(t, PhaseInit, m.Active().Phase)
}

func TestManagerSwitchDialog(t *testing.T) {
	m := NewManager()

	m.Set("original")
	m.Active().CallID = "call-1"

	m.Set("consult")
	m.Active().CallID = "call-2"

	assert.Equal(t, "consult", m.ActiveName())
	assert.Equal(t, "call-2", m.Active().CallID)

	m.Set("original")
	assert.Equal(t, "call-1", m.Active().CallID)
}

func TestManagerGet(t *testing.T) {
	m := NewManager()
	m.Set("original")
	m.Active().CallID = "abc"

	s := m.Get("original")
	require.NotNil(t, s)
	assert.Equal(t, "abc", s.CallID)

	assert.Nil(t, m.Get("nonexistent"))
}

func TestManagerNames(t *testing.T) {
	m := NewManager()
	m.Set("original")
	m.Set("consult")
	m.Set("merged")

	names := m.Names()
	assert.Len(t, names, 3)
	assert.Contains(t, names, "original")
	assert.Contains(t, names, "consult")
	assert.Contains(t, names, "merged")
}

func TestManagerResolve(t *testing.T) {
	m := NewManager()
	m.Set("original")
	m.Active().CallID = "abc-123"
	m.Active().LocalTag = "from-tag"
	m.Active().RemoteTag = "to-tag"

	assert.Equal(t, "abc-123", m.Resolve("dialog.original.call_id"))
	assert.Equal(t, "from-tag", m.Resolve("dialog.original.local_tag"))
	assert.Equal(t, "to-tag", m.Resolve("dialog.original.remote_tag"))
	assert.Equal(t, "", m.Resolve("dialog.original.unknown_field"))
	assert.Equal(t, "", m.Resolve("dialog.nonexistent.call_id"))
	assert.Equal(t, "", m.Resolve("not_a_dialog_ref"))
}

func TestManagerTrack(t *testing.T) {
	m := NewManager()
	m.Set("call")

	m.Track("call-123", "from-tag", "to-tag", "sip:bob@10.0.0.1:5060", []string{"sip:proxy@10.0.0.2:5060;lr"})

	s := m.Active()
	assert.Equal(t, "call-123", s.CallID)
	assert.Equal(t, "from-tag", s.LocalTag)
	assert.Equal(t, "to-tag", s.RemoteTag)
	assert.Equal(t, "sip:bob@10.0.0.1:5060", s.RemoteURI)
	assert.Equal(t, []string{"sip:proxy@10.0.0.2:5060;lr"}, s.RouteSet)
}

func TestManagerTrackPartialUpdate(t *testing.T) {
	m := NewManager()
	m.Set("call")
	m.Active().CallID = "original-id"
	m.Active().LocalTag = "original-tag"

	// Only update RemoteTag; other fields should stay.
	m.Track("", "", "new-to-tag", "", nil)

	s := m.Active()
	assert.Equal(t, "original-id", s.CallID)
	assert.Equal(t, "original-tag", s.LocalTag)
	assert.Equal(t, "new-to-tag", s.RemoteTag)
	assert.Equal(t, "", s.RemoteURI)
	assert.Nil(t, s.RouteSet)
}

func TestManagerTrackNoActiveDialog(t *testing.T) {
	m := NewManager()
	// Should not panic when no active dialog.
	m.Track("call-id", "tag", "", "", nil)
}

func TestStateNewFields(t *testing.T) {
	s := NewState("test")
	assert.Equal(t, "", s.RemoteURI)
	assert.Nil(t, s.RouteSet)
	assert.False(t, s.Established)
	assert.Equal(t, uint32(0), s.LastInviteCSeq)

	s.RemoteURI = "sip:alice@10.0.0.1"
	s.RouteSet = []string{"sip:proxy@10.0.0.2;lr"}
	s.Established = true
	s.LastInviteCSeq = 1

	assert.Equal(t, "sip:alice@10.0.0.1", s.RemoteURI)
	assert.Equal(t, []string{"sip:proxy@10.0.0.2;lr"}, s.RouteSet)
	assert.True(t, s.Established)
	assert.Equal(t, uint32(1), s.LastInviteCSeq)
}

func TestManagerResolveNewFields(t *testing.T) {
	m := NewManager()
	m.Set("call")
	m.Active().RemoteURI = "sip:bob@10.0.0.1"
	m.Active().Established = true

	assert.Equal(t, "sip:bob@10.0.0.1", m.Resolve("dialog.call.remote_uri"))
	assert.Equal(t, "true", m.Resolve("dialog.call.established"))

	m.Active().Established = false
	assert.Equal(t, "false", m.Resolve("dialog.call.established"))
}

func TestManagerDefaultDialog(t *testing.T) {
	m := NewManager()
	assert.Nil(t, m.Active())
	assert.Equal(t, "", m.ActiveName())
}

func TestPhaseHistory(t *testing.T) {
	s := NewState("call")
	assert.Equal(t, []Phase{PhaseInit}, s.PhaseHistory)

	require.NoError(t, s.Transition(EventInviteSent))
	assert.Equal(t, []Phase{PhaseInit, PhaseDialing}, s.PhaseHistory)

	require.NoError(t, s.Transition(EventAnswered))
	assert.Equal(t, []Phase{PhaseInit, PhaseDialing, PhaseAnswering}, s.PhaseHistory)

	require.NoError(t, s.Transition(EventAckSent))
	assert.Equal(t, []Phase{PhaseInit, PhaseDialing, PhaseAnswering, PhaseAnswered}, s.PhaseHistory)

	require.NoError(t, s.Transition(EventBye))
	require.NoError(t, s.Transition(EventByeOK))
	assert.Equal(t, []Phase{PhaseInit, PhaseDialing, PhaseAnswering, PhaseAnswered, PhaseEnding, PhaseTerminated}, s.PhaseHistory)
}

func TestPhaseHistoryReInviteRejected(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseAnswered
	s.PhaseHistory = []Phase{PhaseInit, PhaseDialing, PhaseAnswered}

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.Phase)

	require.NoError(t, s.Transition(EventReInviteRejected))
	assert.Equal(t, PhaseAnswered, s.Phase)
	// History should show: ... -> updating -> answered (reverted)
	assert.Contains(t, s.PhaseHistory, PhaseUpdating)
	last := s.PhaseHistory[len(s.PhaseHistory)-1]
	assert.Equal(t, PhaseAnswered, last)
}

func TestManagerTransitions(t *testing.T) {
	m := NewManager()
	m.Set("original")
	require.NoError(t, m.Active().Transition(EventInviteSent))
	require.NoError(t, m.Active().Transition(EventAnswered))
	require.NoError(t, m.Active().Transition(EventAckSent))

	m.Set("consult")
	require.NoError(t, m.Active().Transition(EventInviteSent))

	trans := m.Transitions()
	assert.Equal(t, "init -> dialing -> answering -> answered", trans["original"])
	assert.Equal(t, "init -> dialing", trans["consult"])
}

// --- Expanded FSM coverage (cluster 1 work) ---

// TestRoleSetOnDialogCreation pins the Role field: set on the first
// transition out of Init and never overwritten.
func TestRoleSetOnDialogCreation(t *testing.T) {
	t.Run("UAC role", func(t *testing.T) {
		s := NewState("uac")
		assert.Equal(t, RoleNone, s.CurrentRole())
		require.NoError(t, s.Transition(EventInviteSent))
		assert.Equal(t, RoleUAC, s.CurrentRole())
	})
	t.Run("UAS role", func(t *testing.T) {
		s := NewState("uas")
		require.NoError(t, s.Transition(EventInviteReceived))
		assert.Equal(t, RoleUAS, s.CurrentRole())
	})
	t.Run("Role immutable after set", func(t *testing.T) {
		s := NewState("uac")
		require.NoError(t, s.Transition(EventInviteSent))
		require.NoError(t, s.Transition(EventAnswered))
		require.NoError(t, s.Transition(EventAckSent))
		// Re-INVITE doesn't change role.
		require.NoError(t, s.Transition(EventReInviteSent))
		assert.Equal(t, RoleUAC, s.CurrentRole())
	})
}

// TestProvisionalRouting covers the specific 1xx events distinct from
// the coarse EventProvisional fallback.
func TestProvisionalRouting(t *testing.T) {
	t.Run("100 Trying", func(t *testing.T) {
		s := NewState("uac")
		require.NoError(t, s.Transition(EventInviteSent))
		require.NoError(t, FireProvisional(s, 100))
		assert.Equal(t, PhaseTrying, s.CurrentPhase())
	})
	t.Run("180 Ringing UAC view", func(t *testing.T) {
		s := NewState("uac")
		require.NoError(t, s.Transition(EventInviteSent))
		require.NoError(t, FireProvisional(s, 180))
		assert.Equal(t, PhaseRinging, s.CurrentPhase())
		assert.Equal(t, RoleUAC, s.CurrentRole(), "Role=UAC disambiguates from UAS-side Ringing")
	})
	t.Run("183 Session Progress", func(t *testing.T) {
		s := NewState("uac")
		require.NoError(t, s.Transition(EventInviteSent))
		require.NoError(t, FireProvisional(s, 183))
		assert.Equal(t, PhaseEarly, s.CurrentPhase())
	})
	t.Run("181 forwarded falls back to Early", func(t *testing.T) {
		s := NewState("uac")
		require.NoError(t, s.Transition(EventInviteSent))
		require.NoError(t, FireProvisional(s, 181))
		assert.Equal(t, PhaseEarly, s.CurrentPhase())
	})
	t.Run("100→180→183→200 progression", func(t *testing.T) {
		s := NewState("uac")
		require.NoError(t, s.Transition(EventInviteSent))
		require.NoError(t, FireProvisional(s, 100))
		require.NoError(t, FireProvisional(s, 180))
		require.NoError(t, FireProvisional(s, 183))
		require.NoError(t, s.Transition(EventAnswered))
		require.NoError(t, s.Transition(EventAckSent))
		assert.Equal(t, []Phase{
			PhaseInit, PhaseDialing, PhaseTrying, PhaseRinging,
			PhaseEarly, PhaseAnswering, PhaseAnswered,
		}, s.PhaseHistory)
	})
}

// TestCancelRaceUAC covers the RFC 3261 §15.1.2 race: UAC sent CANCEL
// but a late 200 OK beat it on the wire. The dialog is actually
// established and proceeds through ACK to Answered.
func TestCancelRaceUAC(t *testing.T) {
	s := NewState("uac")
	require.NoError(t, s.Transition(EventInviteSent))
	require.NoError(t, FireProvisional(s, 180))
	require.NoError(t, s.Transition(EventCancelled))
	assert.Equal(t, PhaseCancelling, s.CurrentPhase(), "CANCEL sent goes transient")

	// Late 2xx arrives — race lost; dialog actually established.
	require.NoError(t, s.Transition(EventAnswered))
	assert.Equal(t, PhaseAnswering, s.CurrentPhase())

	require.NoError(t, s.Transition(EventAckSent))
	assert.Equal(t, PhaseAnswered, s.CurrentPhase())
}

// TestCancelRaceUAS covers the symmetric UAS path: UAS already sent
// 2xx, then a CANCEL arrives. Phase enters Cancelling but the 2xx
// already committed → resolves to Answering.
func TestCancelRaceUAS(t *testing.T) {
	s := NewState("uas")
	require.NoError(t, s.Transition(EventInviteReceived))
	require.NoError(t, s.Transition(EventCancelReceived))
	assert.Equal(t, PhaseCancelling, s.CurrentPhase())

	// 2xx had already been committed — race lost.
	require.NoError(t, s.Transition(EventAnswerSent))
	assert.Equal(t, PhaseAnswering, s.CurrentPhase())
}

// TestCancelConfirmed covers the normal cancel-wins path.
func TestCancelConfirmed(t *testing.T) {
	s := NewState("uac")
	require.NoError(t, s.Transition(EventInviteSent))
	require.NoError(t, s.Transition(EventCancelled))
	require.NoError(t, s.Transition(EventCancelConfirmed))
	assert.Equal(t, PhaseCancelled, s.CurrentPhase())
}

// TestLateProvisionalInCancellingIsNoOp confirms 1xx events that
// arrive after the dialog entered Cancelling don't change phase
// (transitionOn-style swallow of invalid transitions).
func TestLateProvisionalInCancellingIsNoOp(t *testing.T) {
	s := NewState("uac")
	require.NoError(t, s.Transition(EventInviteSent))
	require.NoError(t, s.Transition(EventCancelled))
	assert.Equal(t, PhaseCancelling, s.CurrentPhase())

	// Late 180 — should error (no transition) but the FSM does not
	// move. Callers can swallow this error.
	err := s.Transition(EventRingingReceived)
	assert.Error(t, err, "no transition defined for late 180 in Cancelling")
	assert.Equal(t, PhaseCancelling, s.CurrentPhase(), "phase unchanged on invalid transition")
}

// TestReInviteReceivedAndAccepted covers the new UAS-side re-INVITE
// receive path that was missing from the FSM before this work.
func TestReInviteReceivedAndAccepted(t *testing.T) {
	s := NewState("uas")
	require.NoError(t, s.Transition(EventInviteReceived))
	require.NoError(t, s.Transition(EventAnswerSent))
	require.NoError(t, s.Transition(EventAckReceived))
	assert.Equal(t, PhaseAnswered, s.CurrentPhase())

	// Now a re-INVITE arrives.
	require.NoError(t, s.Transition(EventReInviteReceived))
	assert.Equal(t, PhaseUpdating, s.CurrentPhase())
	assert.Equal(t, RoleUAS, s.UpdatingDirection(),
		"updatingDirection should reflect inbound re-INVITE")

	// SDP-driven completion: hold path.
	require.NoError(t, s.Transition(EventHeld))
	assert.Equal(t, PhaseHeld, s.CurrentPhase())
	assert.Equal(t, RoleNone, s.UpdatingDirection(),
		"updatingDirection cleared on Updating exit")
}

// TestReInviteReceivedRejectedRestoresPreUpdatePhase pins the v6 fix:
// re-INVITE-received from Held, then rejected, must restore Held —
// not Answered (the default reject target).
func TestReInviteReceivedRejectedRestoresPreUpdatePhase(t *testing.T) {
	s := NewState("uas")
	require.NoError(t, s.Transition(EventInviteReceived))
	require.NoError(t, s.Transition(EventAnswerSent))
	require.NoError(t, s.Transition(EventAckReceived))
	// Get to Held via outbound re-INVITE.
	require.NoError(t, s.Transition(EventReInviteSent))
	require.NoError(t, s.Transition(EventHeld))
	assert.Equal(t, PhaseHeld, s.CurrentPhase())

	// Inbound re-INVITE on a held dialog.
	require.NoError(t, s.Transition(EventReInviteReceived))
	assert.Equal(t, PhaseUpdating, s.CurrentPhase())

	// Reject — should restore Held, not Answered.
	require.NoError(t, s.Transition(EventReInviteRejected))
	assert.Equal(t, PhaseHeld, s.CurrentPhase(), "reject must restore preUpdatePhase=Held")
}

// TestWaitForPhase covers the channel-based phase-change signal:
// callers block until the FSM reaches the requested phase, OR until
// the context is cancelled. No polling, no sleep loops.
func TestWaitForPhase(t *testing.T) {
	t.Run("immediate match returns nil without blocking", func(t *testing.T) {
		s := NewState("call")
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := s.WaitForPhase(ctx, PhaseInit); err != nil {
			t.Fatalf("WaitForPhase already-at-PhaseInit: %v", err)
		}
	})

	t.Run("waits until a concurrent Transition signals", func(t *testing.T) {
		// Sleep-free: WaitForPhase is correct whether the goroutine
		// subscribes before OR after Transition fires. If before,
		// close(phaseChanged) wakes it. If after, the snapshot at
		// the top of the WaitForPhase loop sees Phase==want and
		// returns immediately. The test doesn't need a sleep to
		// "let the waiter subscribe."
		s := NewState("call")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		done := make(chan error, 1)
		go func() {
			done <- s.WaitForPhase(ctx, PhaseDialing)
		}()
		require.NoError(t, s.Transition(EventInviteSent))
		if err := <-done; err != nil {
			t.Fatalf("WaitForPhase: %v", err)
		}
	})

	t.Run("context cancellation propagates", func(t *testing.T) {
		s := NewState("call")
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		err := s.WaitForPhase(ctx, PhaseDialing) // never going to happen
		if err == nil {
			t.Fatalf("expected context error, got nil")
		}
	})

	t.Run("multiple waiters all wake on one transition", func(t *testing.T) {
		// Sleep-free for the same reason as above: any waiter that
		// subscribed before Transition wakes via close(channel);
		// any waiter that subscribes after sees the new phase on
		// its first snapshot. Both paths converge on a successful
		// return.
		s := NewState("call")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		const n = 5
		done := make(chan error, n)
		for i := 0; i < n; i++ {
			go func() { done <- s.WaitForPhase(ctx, PhaseDialing) }()
		}
		require.NoError(t, s.Transition(EventInviteSent))
		for i := 0; i < n; i++ {
			if err := <-done; err != nil {
				t.Fatalf("waiter %d: %v", i, err)
			}
		}
	})
}

// TestGlareReInvite covers the RFC 3261 §14.2 glare:
// endpoint sends a re-INVITE (Updating from outbound, updatingDirection=UAC),
// then receives a crossing inbound re-INVITE. The 491 Request Pending
// it sends must NOT fire EventReInviteRejected. The reject gate in
// the endpoint code checks updatingDirection; here at the FSM layer,
// we verify the field is set correctly to support the gate.
func TestGlareReInvite(t *testing.T) {
	s := NewState("uac")
	require.NoError(t, s.Transition(EventInviteSent))
	require.NoError(t, s.Transition(EventAnswered))
	require.NoError(t, s.Transition(EventAckSent))
	assert.Equal(t, PhaseAnswered, s.CurrentPhase())

	// Send outbound re-INVITE. updatingDirection becomes UAC.
	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.CurrentPhase())
	assert.Equal(t, RoleUAC, s.UpdatingDirection(),
		"updatingDirection=UAC indicates own re-INVITE in flight")

	// In the real call site, the endpoint sees a crossing inbound
	// re-INVITE in this state and sends 491. The endpoint's reject
	// gate reads UpdatingDirection() and refuses to fire
	// EventReInviteRejected — so the FSM stays Updating until the
	// OWN outbound re-INVITE resolves. This test verifies the data
	// the gate relies on; the gate itself lives in pkg/endpoint.
}

func TestEnsureBranchParentAdoptFirstTag(t *testing.T) {
	m := NewManager()
	m.Set("call")
	parent := m.Get("call")

	// Untagged message routes to the parent.
	assert.Same(t, parent, m.EnsureBranch("call", ""), "untagged -> parent")

	// First distinct tag is adopted by the parent (branch-zero).
	assert.Same(t, parent, m.EnsureBranch("call", "tagA"), "first tag adopts parent")
	// Same tag again -> still parent.
	assert.Same(t, parent, m.EnsureBranch("call", "tagA"))

	// A second distinct tag forks a branch State.
	b := m.EnsureBranch("call", "tagB")
	assert.NotSame(t, parent, b, "distinct tag -> branch")
	assert.Equal(t, "call", b.ForkParent)
	assert.Equal(t, "tagB", b.BranchTag)
	assert.Equal(t, parent.CallID, b.CallID, "branch inherits Call-ID")

	// EnsureBranch is idempotent per tag.
	assert.Same(t, b, m.EnsureBranch("call", "tagB"))
}

func TestEnsureBranchUnknownParent(t *testing.T) {
	m := NewManager()
	assert.Nil(t, m.EnsureBranch("nope", "tag"))
}

func TestBranchLabelBinding(t *testing.T) {
	m := NewManager()
	m.Set("call")
	_, ok := m.BranchTagForLabel("call", "A")
	assert.False(t, ok, "unbound label")

	m.BindBranchLabel("call", "A", "tagA")
	tag, ok := m.BranchTagForLabel("call", "A")
	assert.True(t, ok)
	assert.Equal(t, "tagA", tag)
}

func TestBranchesCreationOrder(t *testing.T) {
	m := NewManager()
	m.Set("call")
	m.EnsureBranch("call", "p") // parent-adopted, not a sibling branch
	m.EnsureBranch("call", "b1")
	m.EnsureBranch("call", "b2")

	branches := m.Branches("call")
	require.Len(t, branches, 2, "parent-adopted tag is not a sibling branch")
	assert.Equal(t, "b1", branches[0].BranchTag)
	assert.Equal(t, "b2", branches[1].BranchTag)
}

func TestPromoteRebindsParentNameSurvivesSet(t *testing.T) {
	m := NewManager()
	m.Set("call")
	m.EnsureBranch("call", "p")  // parent adopts "p"
	b := m.EnsureBranch("call", "answered")
	b.RemoteTag = "answered"

	m.Promote("call", "answered")
	assert.Same(t, b, m.Get("call"), "parent name now resolves to the answered branch")

	// The runner re-Sets the dialog before each step; promotion must survive.
	m.Set("call")
	assert.Same(t, b, m.Active(), "Set(parent) after Promote returns the answered branch")
}

func TestResetForkGroupClearsState(t *testing.T) {
	m := NewManager()
	m.Set("call")
	m.EnsureBranch("call", "p")
	m.EnsureBranch("call", "b1")
	m.BindBranchLabel("call", "A", "b1")
	require.Len(t, m.Branches("call"), 1)

	m.ResetForkGroup("call")
	assert.Empty(t, m.Branches("call"), "siblings dropped")
	_, ok := m.BranchTagForLabel("call", "A")
	assert.False(t, ok, "label binding cleared")
	// primaryTag cleared: the next first-tag adopts the parent again.
	assert.Same(t, m.Get("call"), m.EnsureBranch("call", "freshTag"))
}

func TestForkBranchesExcludedFromNamesAndTransitions(t *testing.T) {
	m := NewManager()
	m.Set("call")
	m.EnsureBranch("call", "p")
	m.EnsureBranch("call", "b1")

	assert.Equal(t, []string{"call"}, m.Names(), "branch States not listed")
	_, hasBranch := m.Transitions()["call#b1"]
	assert.False(t, hasBranch, "branch States not in Transitions")
	_, hasParent := m.Transitions()["call"]
	assert.True(t, hasParent, "parent still present")
}

func TestNonForkedManagerUnchanged(t *testing.T) {
	// A dialog that never forks behaves exactly as before: one tag
	// adopted by the parent, no sibling branches, visible in Names.
	m := NewManager()
	m.Set("call")
	parent := m.Get("call")
	assert.Same(t, parent, m.EnsureBranch("call", "onlytag"))
	assert.Empty(t, m.Branches("call"))
	assert.Equal(t, []string{"call"}, m.Names())
}

// TestManagerConcurrentAccess deliberately exercises the
// SetDialog-vs-response-goroutine race shape that codex flagged on the
// Phase B implementation: lock-free callers (Set, Get, Active) racing
// with the new fork-group writers (EnsureBranch, Promote,
// ResetForkGroup, BindBranchLabel). Without the Manager's internal
// mutex this test trips the race detector. With it, all operations
// serialize cleanly.
func TestManagerConcurrentAccess(t *testing.T) {
	m := NewManager()
	m.Set("default")

	const goroutines = 9
	const iters = 200

	done := make(chan struct{}, goroutines)

	// Writer 1: simulate the runner's per-step SetDialog reset on
	// arbitrary names.
	go func() {
		defer func() { done <- struct{}{} }()
		for i := 0; i < iters; i++ {
			m.Set("default")
			m.Set("consult")
			m.Set("default")
		}
	}()

	// Writer 2: simulate the response goroutine arrival routing —
	// EnsureBranch with shifting tags creates and discovers siblings.
	go func() {
		defer func() { done <- struct{}{} }()
		for i := 0; i < iters; i++ {
			tag := "t" + strconv.Itoa(i%5)
			m.EnsureBranch("default", tag)
		}
	}()

	// Writer 3: simulate matchMsg branch-tag binding under the same
	// parent. Each MatchOrBindBranch is atomic; concurrent callers
	// must not corrupt the labelToTag map.
	go func() {
		defer func() { done <- struct{}{} }()
		for i := 0; i < iters; i++ {
			m.MatchOrBindBranch("default", "A", "t1")
			m.MatchOrBindBranch("default", "B", "t2")
		}
	}()

	// Writer 4: simulate the 2xx-arrival Promote rebinding the parent
	// name to a branch State.
	go func() {
		defer func() { done <- struct{}{} }()
		for i := 0; i < iters; i++ {
			m.Promote("default", "t1")
			m.Promote("default", "t2")
		}
	}()

	// Writer 5: simulate the initial-INVITE ResetForkGroup hook
	// running concurrently with the others on the same parent.
	go func() {
		defer func() { done <- struct{}{} }()
		for i := 0; i < iters; i++ {
			if i%10 == 0 {
				m.ResetForkGroup("default")
			}
		}
	}()

	// Writer 6: the compound ResolveOrCreateBranch helper. This is the
	// path sendResponse takes on emit-side forks (codex post-fix LOW —
	// the original race test missed it).
	go func() {
		defer func() { done <- struct{}{} }()
		var seq uint32
		for i := 0; i < iters; i++ {
			label := "L" + strconv.Itoa(i%3)
			m.ResolveOrCreateBranch("default", label, func() string {
				seq++
				return "mint-" + strconv.FormatUint(uint64(seq), 10)
			})
		}
	}()

	// Reader 1: simulate callIDMatchesStepDialog reading dialogs[name].
	go func() {
		defer func() { done <- struct{}{} }()
		for i := 0; i < iters; i++ {
			_ = m.Get("default")
			_ = m.Get("consult")
		}
	}()

	// Reader 2: simulate sendRequest reading the active dialog.
	go func() {
		defer func() { done <- struct{}{} }()
		for i := 0; i < iters; i++ {
			_ = m.Active()
			_ = m.ActiveName()
		}
	}()

	// Reader 3: simulate the runner / report walking Names+Transitions.
	go func() {
		defer func() { done <- struct{}{} }()
		for i := 0; i < iters; i++ {
			_ = m.Names()
			_ = m.Transitions()
		}
	}()

	for i := 0; i < goroutines; i++ {
		<-done
	}

	// Final state sanity check: the parent State is still reachable.
	assert.NotNil(t, m.Get("default"))
}
