package dialog

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewState(t *testing.T) {
	s := NewState("original")
	assert.Equal(t, "original", s.Name)
	assert.Equal(t, PhaseInit, s.phase)
}

func TestNewStateAutoInitCallIDAndCSeq(t *testing.T) {
	s := NewState("original")
	assert.NotEmpty(t, s.callID, "Call-ID must be auto-initialized so a fresh dialog can send immediately")
	assert.Equal(t, uint32(1), s.cseq, "CSeq must start at 1 per RFC 3261 §8.1.1.5")
	assert.Equal(t, uint32(0), s.lastInviteCSeq, "LastInviteCSeq tracks INVITEs actually sent; 0 until first INVITE")
}

func TestNewStateUniqueCallIDs(t *testing.T) {
	// Two named dialogs created back-to-back must not share a Call-ID;
	// otherwise the proxy would treat them as the same dialog and reject
	// the second establishment.
	a := NewState("a")
	b := NewState("b")
	assert.NotEqual(t, a.callID, b.callID, "each new dialog must get a unique Call-ID")
}

// TestUASTransitions pins the Round 12 UAS-side path through the FSM:
// receiving an INVITE, sending a 2xx answer, then receiving a BYE and
// confirming with 2xx. Each step uses the receive-side event mirror of
// the UAC path tested in TestHappyPathTransitions.
func TestUASTransitions(t *testing.T) {
	s := NewState("incoming")
	require.NoError(t, s.Transition(EventInviteReceived))
	assert.Equal(t, PhaseRinging, s.phase)

	require.NoError(t, s.Transition(EventAnswerSent))
	assert.Equal(t, PhaseAnswering, s.phase, "2xx sent lands in Answering until ACK arrives")

	require.NoError(t, s.Transition(EventAckReceived))
	assert.Equal(t, PhaseAnswered, s.phase, "ACK receipt completes the establishment")

	require.NoError(t, s.Transition(EventByeReceived))
	assert.Equal(t, PhaseEnding, s.phase)

	require.NoError(t, s.Transition(EventByeOKSent))
	assert.Equal(t, PhaseTerminated, s.phase)

	// PhaseHistory captures every step.
	assert.Equal(t,
		[]Phase{PhaseInit, PhaseRinging, PhaseAnswering, PhaseAnswered, PhaseEnding, PhaseTerminated},
		s.phaseHistory,
	)
}

// TestUASRingingErrorTerminates pins the UAS rejecting an INVITE (sending
// a 3xx-6xx final): the dialog transitions Init → Ringing → Terminated
// without ever reaching Answered.
func TestUASRingingErrorTerminates(t *testing.T) {
	s := NewState("rejected")
	require.NoError(t, s.Transition(EventInviteReceived))
	assert.Equal(t, PhaseRinging, s.phase)

	require.NoError(t, s.Transition(EventErrorResponse))
	assert.Equal(t, PhaseTerminated, s.phase)
}

func TestManagerSetNamedDialogIsInitialized(t *testing.T) {
	// The original gap: parser's `%% @dialog name` calls Manager.Set(name)
	// which constructs the state via NewState. Verify the named dialog has
	// Call-ID and CSeq populated, matching the implicit "default" dialog's
	// behavior at endpoint Start time.
	m := NewManager()
	m.Set("call")
	ds := m.Active()
	assert.NotEmpty(t, ds.callID, "named dialog created via Manager.Set must have Call-ID")
	assert.Equal(t, uint32(1), ds.cseq, "named dialog created via Manager.Set must have CSeq=1")
}

func TestHappyPathTransitions(t *testing.T) {
	s := NewState("call")

	require.NoError(t, s.Transition(EventInviteSent))
	assert.Equal(t, PhaseDialing, s.phase)

	require.NoError(t, s.Transition(EventProvisional))
	assert.Equal(t, PhaseEarly, s.phase)

	require.NoError(t, s.Transition(EventAnswered))
	assert.Equal(t, PhaseAnswering, s.phase, "2xx received lands in Answering until ACK is sent")

	require.NoError(t, s.Transition(EventAckSent))
	assert.Equal(t, PhaseAnswered, s.phase, "ACK send completes the establishment")

	require.NoError(t, s.Transition(EventBye))
	assert.Equal(t, PhaseEnding, s.phase)

	require.NoError(t, s.Transition(EventByeOK))
	assert.Equal(t, PhaseTerminated, s.phase)
}

func TestHoldResumeTransitions(t *testing.T) {
	s := NewState("call")
	s.phase = PhaseAnswered

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.phase)

	require.NoError(t, s.Transition(EventHeld))
	assert.Equal(t, PhaseHeld, s.phase)

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.phase)

	require.NoError(t, s.Transition(EventResumed))
	assert.Equal(t, PhaseAnswered, s.phase)
}

func TestDialingDirectToAnswered(t *testing.T) {
	s := NewState("call")

	require.NoError(t, s.Transition(EventInviteSent))
	assert.Equal(t, PhaseDialing, s.phase)

	require.NoError(t, s.Transition(EventAnswered))
	assert.Equal(t, PhaseAnswering, s.phase, "fast 2xx still goes through Answering")

	require.NoError(t, s.Transition(EventAckSent))
	assert.Equal(t, PhaseAnswered, s.phase)
}

func TestCancelTransition(t *testing.T) {
	s := NewState("call")
	s.phase = PhaseDialing

	// CANCEL is no longer instantly terminal — it goes to Cancelling
	// to allow the CANCEL/200 race resolution per RFC 3261 §15.1.2.
	require.NoError(t, s.Transition(EventCancelled))
	assert.Equal(t, PhaseCancelling, s.phase)

	require.NoError(t, s.Transition(EventCancelConfirmed))
	assert.Equal(t, PhaseCancelled, s.phase, "487 observed → terminal Cancelled")
}

func TestErrorResponseTransition(t *testing.T) {
	s := NewState("call")
	s.phase = PhaseEarly

	require.NoError(t, s.Transition(EventErrorResponse))
	assert.Equal(t, PhaseTerminated, s.phase)
}

func TestRejectedReInviteReverts(t *testing.T) {
	s := NewState("call")
	s.phase = PhaseAnswered

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.phase)

	require.NoError(t, s.Transition(EventReInviteRejected))
	assert.Equal(t, PhaseAnswered, s.phase)
}

func TestInvalidTransition(t *testing.T) {
	s := NewState("call")
	assert.Equal(t, PhaseInit, s.phase)

	err := s.Transition(EventBye)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid transition")
}

func TestTransportFailure(t *testing.T) {
	s := NewState("call")
	s.phase = PhaseAnswered

	require.NoError(t, s.Transition(EventTransportFailure))
	assert.Equal(t, PhaseTerminated, s.phase)
}

func TestTransportFailureFromTerminated(t *testing.T) {
	s := NewState("call")
	s.phase = PhaseTerminated

	err := s.Transition(EventTransportFailure)
	assert.Error(t, err)
}

func TestRejectedReInviteFromHeld(t *testing.T) {
	s := NewState("call")
	s.phase = PhaseHeld

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.phase)

	require.NoError(t, s.Transition(EventReInviteRejected))
	assert.Equal(t, PhaseHeld, s.phase)
}

func TestManagerSetAndActive(t *testing.T) {
	m := NewManager()

	m.Set("original")
	assert.Equal(t, "original", m.ActiveName())
	assert.NotNil(t, m.Active())
	assert.Equal(t, PhaseInit, m.Active().phase)
}

func TestManagerSwitchDialog(t *testing.T) {
	m := NewManager()

	m.Set("original")
	m.Active().callID = "call-1"

	m.Set("consult")
	m.Active().callID = "call-2"

	assert.Equal(t, "consult", m.ActiveName())
	assert.Equal(t, "call-2", m.Active().callID)

	m.Set("original")
	assert.Equal(t, "call-1", m.Active().callID)
}

func TestManagerGet(t *testing.T) {
	m := NewManager()
	m.Set("original")
	m.Active().callID = "abc"

	s := m.Get("original")
	require.NotNil(t, s)
	assert.Equal(t, "abc", s.callID)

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
	m.Active().callID = "abc-123"
	m.Active().localTag = "from-tag"
	m.Active().remoteTag = "to-tag"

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
	assert.Equal(t, "call-123", s.callID)
	assert.Equal(t, "from-tag", s.localTag)
	assert.Equal(t, "to-tag", s.remoteTag)
	assert.Equal(t, "sip:bob@10.0.0.1:5060", s.remoteURI)
	assert.Equal(t, []string{"sip:proxy@10.0.0.2:5060;lr"}, s.routeSet)
}

func TestManagerTrackPartialUpdate(t *testing.T) {
	m := NewManager()
	m.Set("call")
	m.Active().callID = "original-id"
	m.Active().localTag = "original-tag"

	// Only update RemoteTag; other fields should stay.
	m.Track("", "", "new-to-tag", "", nil)

	s := m.Active()
	assert.Equal(t, "original-id", s.callID)
	assert.Equal(t, "original-tag", s.localTag)
	assert.Equal(t, "new-to-tag", s.remoteTag)
	assert.Equal(t, "", s.remoteURI)
	assert.Nil(t, s.routeSet)
}

func TestManagerTrackNoActiveDialog(t *testing.T) {
	m := NewManager()
	// Should not panic when no active dialog.
	m.Track("call-id", "tag", "", "", nil)
}

func TestStateNewFields(t *testing.T) {
	s := NewState("test")
	assert.Equal(t, "", s.remoteURI)
	assert.Nil(t, s.routeSet)
	assert.False(t, s.established)
	assert.Equal(t, uint32(0), s.lastInviteCSeq)

	s.remoteURI = "sip:alice@10.0.0.1"
	s.routeSet = []string{"sip:proxy@10.0.0.2;lr"}
	s.established = true
	s.lastInviteCSeq = 1

	assert.Equal(t, "sip:alice@10.0.0.1", s.remoteURI)
	assert.Equal(t, []string{"sip:proxy@10.0.0.2;lr"}, s.routeSet)
	assert.True(t, s.established)
	assert.Equal(t, uint32(1), s.lastInviteCSeq)
}

func TestManagerResolveNewFields(t *testing.T) {
	m := NewManager()
	m.Set("call")
	m.Active().remoteURI = "sip:bob@10.0.0.1"
	m.Active().established = true

	assert.Equal(t, "sip:bob@10.0.0.1", m.Resolve("dialog.call.remote_uri"))
	assert.Equal(t, "true", m.Resolve("dialog.call.established"))

	m.Active().established = false
	assert.Equal(t, "false", m.Resolve("dialog.call.established"))
}

func TestManagerDefaultDialog(t *testing.T) {
	m := NewManager()
	assert.Nil(t, m.Active())
	assert.Equal(t, "", m.ActiveName())
}

func TestPhaseHistory(t *testing.T) {
	s := NewState("call")
	assert.Equal(t, []Phase{PhaseInit}, s.phaseHistory)

	require.NoError(t, s.Transition(EventInviteSent))
	assert.Equal(t, []Phase{PhaseInit, PhaseDialing}, s.phaseHistory)

	require.NoError(t, s.Transition(EventAnswered))
	assert.Equal(t, []Phase{PhaseInit, PhaseDialing, PhaseAnswering}, s.phaseHistory)

	require.NoError(t, s.Transition(EventAckSent))
	assert.Equal(t, []Phase{PhaseInit, PhaseDialing, PhaseAnswering, PhaseAnswered}, s.phaseHistory)

	require.NoError(t, s.Transition(EventBye))
	require.NoError(t, s.Transition(EventByeOK))
	assert.Equal(t, []Phase{PhaseInit, PhaseDialing, PhaseAnswering, PhaseAnswered, PhaseEnding, PhaseTerminated}, s.phaseHistory)
}

func TestPhaseHistoryReInviteRejected(t *testing.T) {
	s := NewState("call")
	s.phase = PhaseAnswered
	s.phaseHistory = []Phase{PhaseInit, PhaseDialing, PhaseAnswered}

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.phase)

	require.NoError(t, s.Transition(EventReInviteRejected))
	assert.Equal(t, PhaseAnswered, s.phase)
	// History should show: ... -> updating -> answered (reverted)
	assert.Contains(t, s.phaseHistory, PhaseUpdating)
	last := s.phaseHistory[len(s.phaseHistory)-1]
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
		}, s.phaseHistory)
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

// TestOwnsUpdate: the earliest re-INVITE of an overlapping set owns
// PhaseUpdating whatever order the handlers ran in; ownership ends with the
// update.
func TestOwnsUpdate(t *testing.T) {
	s := NewState("uas")
	require.NoError(t, s.Transition(EventInviteReceived))
	require.NoError(t, s.Transition(EventAnswerSent))
	require.NoError(t, s.Transition(EventAckReceived))
	assert.False(t, s.OwnsUpdate(RoleUAS, 2), "no update open")

	// The overlapping CSeq 3 reaches its handler first.
	require.NoError(t, s.EnterUpdate(EventReInviteReceived, 3))
	require.NoError(t, s.EnterUpdate(EventReInviteReceived, 2), "the earlier re-INVITE takes ownership")
	assert.Error(t, s.EnterUpdate(EventReInviteReceived, 4), "a later re-INVITE opens nothing")
	assert.True(t, s.OwnsUpdate(RoleUAS, 2))
	assert.False(t, s.OwnsUpdate(RoleUAS, 3), "overlapping re-INVITE")
	assert.False(t, s.OwnsUpdate(RoleUAS, 4), "overlapping re-INVITE")
	assert.False(t, s.OwnsUpdate(RoleUAC, 2), "other direction")

	require.NoError(t, s.Transition(EventReInviteRejected))
	assert.False(t, s.OwnsUpdate(RoleUAS, 2), "cleared when the update ends")

	require.NoError(t, s.Transition(EventReInviteReceived))
	assert.True(t, s.OwnsUpdate(RoleUAS, 9), "entered without a CSeq: any final resolves it")

	var nilState *State
	assert.False(t, nilState.OwnsUpdate(RoleUAS, 2))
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
		for range n {
			go func() { done <- s.WaitForPhase(ctx, PhaseDialing) }()
		}
		require.NoError(t, s.Transition(EventInviteSent))
		for i := range n {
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
	assert.Equal(t, parent.callID, b.callID, "branch inherits Call-ID")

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

	branches := m.branches("call")
	require.Len(t, branches, 2, "parent-adopted tag is not a sibling branch")
	assert.Equal(t, "b1", branches[0].BranchTag)
	assert.Equal(t, "b2", branches[1].BranchTag)
}

func TestPromoteRebindsParentNameSurvivesSet(t *testing.T) {
	m := NewManager()
	m.Set("call")
	m.EnsureBranch("call", "p") // parent adopts "p"
	b := m.EnsureBranch("call", "answered")
	b.remoteTag = "answered"

	m.Promote("call", "answered")
	assert.Same(t, b, m.Get("call"), "parent name now resolves to the answered branch")

	// The runner re-Sets the dialog before each step; promotion must survive.
	m.Set("call")
	assert.Same(t, b, m.Active(), "Set(parent) after Promote returns the answered branch")
}

func TestPromoteBackToBranchZero(t *testing.T) {
	m := NewManager()
	m.Set("call")
	root := m.EnsureBranch("call", "p") // parent adopts "p"
	b := m.EnsureBranch("call", "late")

	m.Promote("call", "late")
	require.Same(t, b, m.Get("call"))
	m.Promote("call", "p")
	assert.Same(t, root, m.Get("call"), "a request on branch-zero after a later 2xx builds from branch-zero")
}

func TestResetForkGroupClearsState(t *testing.T) {
	m := NewManager()
	m.Set("call")
	m.EnsureBranch("call", "p")
	m.EnsureBranch("call", "b1")
	m.BindBranchLabel("call", "A", "b1")
	require.Len(t, m.branches("call"), 1)

	m.ResetForkGroup("call")
	assert.Empty(t, m.branches("call"), "siblings dropped")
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
	assert.Empty(t, m.branches("call"))
	assert.Equal(t, []string{"call"}, m.Names())
}

// TestStateIdentityFieldsConcurrentReadWrite proves identityMu actually
// protects the State's SIP-identity fields end to end. The test
// concurrently runs Identity() readers + CaptureFromResponse writers
// + SetLocalTag/SetPeerName/NextCSeq writers on the same State. With
// the lock in place, -race passes; without it, it trips.
func TestStateIdentityFieldsConcurrentReadWrite(t *testing.T) {
	s := NewState("default")

	const iters = 500
	var wg sync.WaitGroup

	// Reader: snapshots Identity (RLock) repeatedly.
	wg.Go(func() {
		for range iters {
			_ = s.Identity()
		}
	})

	// Capture writer (response-goroutine pattern).
	wg.Go(func() {
		for i := range iters {
			s.CaptureFromResponse("local-"+strconv.Itoa(i), "remote-"+strconv.Itoa(i), "sip:peer", []string{"sip:proxy"})
		}
	})

	// SetLocalTag + SetPeerName (sendResponse / sendRequest patterns).
	wg.Go(func() {
		for i := range iters {
			s.SetLocalTag("tag-" + strconv.Itoa(i))
			s.SetPeerName("peer-name")
		}
	})

	// NextCSeq (nextCSeq pattern).
	wg.Go(func() {
		for range iters {
			_ = s.NextCSeq()
		}
	})

	// SetLocalFrom (INVITE send) against Identity readers.
	wg.Go(func() {
		for range iters {
			s.SetLocalFrom(FromIdentity{Display: "Anonymous", URI: "sip:anonymous@anonymous.invalid"})
		}
	})

	wg.Wait()
}

// TestLocalFromRecordedAndInherited covers the From the dialog-creating
// request sent: Identity reports it, and a sibling fork branch inherits it.
func TestLocalFromRecordedAndInherited(t *testing.T) {
	want := FromIdentity{Display: "Anonymous", URI: "sip:anonymous@anonymous.invalid:5080"}

	m := NewManager()
	m.Set("default")
	parent := m.Get("default")
	assert.False(t, parent.Identity().LocalFrom.Recorded(), "nothing recorded on a new dialog")
	parent.SetLocalFrom(want)
	assert.Equal(t, want, parent.Identity().LocalFrom)
	remote := FromIdentity{Display: "Bob", URI: "sip:+18005551234@carrier.example"}
	parent.SetRemoteParty(remote)

	m.ResolveOrCreateBranch("default", "A", func() string { return "tag-a" })
	sibling, _ := m.ResolveOrCreateBranch("default", "B", func() string { return "tag-b" })
	require.NotSame(t, parent, sibling)
	assert.Equal(t, want, sibling.Identity().LocalFrom)
	assert.Equal(t, remote, sibling.Identity().RemoteParty)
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
		for range iters {
			m.Set("default")
			m.Set("consult")
			m.Set("default")
		}
	}()

	// Writer 2: simulate the response goroutine arrival routing —
	// EnsureBranch with shifting tags creates and discovers siblings.
	go func() {
		defer func() { done <- struct{}{} }()
		for i := range iters {
			tag := "t" + strconv.Itoa(i%5)
			m.EnsureBranch("default", tag)
		}
	}()

	// Writer 3: simulate matchMsg branch-tag binding under the same
	// parent. Each MatchOrBindBranch is atomic; concurrent callers
	// must not corrupt the labelToTag map.
	go func() {
		defer func() { done <- struct{}{} }()
		for range iters {
			m.MatchOrBindBranch("default", "A", "t1")
			m.MatchOrBindBranch("default", "B", "t2")
		}
	}()

	// Writer 4: simulate the 2xx-arrival Promote rebinding the parent
	// name to a branch State.
	go func() {
		defer func() { done <- struct{}{} }()
		for range iters {
			m.Promote("default", "t1")
			m.Promote("default", "t2")
		}
	}()

	// Writer 5: simulate the initial-INVITE ResetForkGroup hook
	// running concurrently with the others on the same parent.
	go func() {
		defer func() { done <- struct{}{} }()
		for i := range iters {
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
		for i := range iters {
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
		for range iters {
			_ = m.Get("default")
			_ = m.Get("consult")
		}
	}()

	// Reader 2: simulate sendRequest reading the active dialog.
	go func() {
		defer func() { done <- struct{}{} }()
		for range iters {
			_ = m.Active()
			_ = m.ActiveName()
		}
	}()

	// Reader 3: simulate the runner / report walking Names+Transitions.
	go func() {
		defer func() { done <- struct{}{} }()
		for range iters {
			_ = m.Names()
			_ = m.Transitions()
		}
	}()

	for range goroutines {
		<-done
	}

	// Final state sanity check: the parent State is still reachable.
	assert.NotNil(t, m.Get("default"))
}

func TestResolveOrCreateBranchAtomic(t *testing.T) {
	m := NewManager()
	m.Set("default")
	parent := m.Get("default")

	mintCalls := 0
	mint := func() string {
		mintCalls++
		return "minted-" + strconv.Itoa(mintCalls)
	}

	// First call mints + binds + ensures.
	s1, tag1 := m.ResolveOrCreateBranch("default", "A", mint)
	assert.Equal(t, "minted-1", tag1)
	assert.Equal(t, 1, mintCalls)
	assert.Same(t, parent, s1, "first tag adopts parent (branch-zero)")

	bound, ok := m.BranchTagForLabel("default", "A")
	require.True(t, ok)
	assert.Equal(t, "minted-1", bound)

	// Second call on the SAME label MUST NOT re-mint; returns the same
	// State and tag.
	s2, tag2 := m.ResolveOrCreateBranch("default", "A", mint)
	assert.Equal(t, "minted-1", tag2)
	assert.Equal(t, 1, mintCalls, "mintFn not called again for bound label")
	assert.Same(t, s1, s2)

	// A different label mints again and forks a sibling.
	s3, tag3 := m.ResolveOrCreateBranch("default", "B", mint)
	assert.Equal(t, "minted-2", tag3)
	assert.Equal(t, 2, mintCalls)
	assert.NotSame(t, parent, s3, "second distinct label forks a sibling")
	assert.Equal(t, "default", s3.ForkParent)
	assert.Equal(t, "minted-2", s3.BranchTag)
}

func TestResolveOrCreateBranchUnknownParent(t *testing.T) {
	m := NewManager()
	s, tag := m.ResolveOrCreateBranch("nope", "A", func() string { return "x" })
	assert.Nil(t, s, "unknown parent returns nil State")
	// The mint+bind still happen because the lookup is per-parent; tag
	// is returned for symmetry. This is intentional: the caller (the
	// endpoint code path) is gated by step.Branch != "" AND pt.dialog
	// non-nil before reaching here in practice.
	assert.Equal(t, "x", tag)
}

func TestMatchOrBindBranchSemantics(t *testing.T) {
	m := NewManager()
	m.Set("default")

	// First observation binds and returns true.
	assert.True(t, m.MatchOrBindBranch("default", "A", "tag1"))
	bound, ok := m.BranchTagForLabel("default", "A")
	require.True(t, ok)
	assert.Equal(t, "tag1", bound)

	// Subsequent matching observation returns true and does not
	// change the binding.
	assert.True(t, m.MatchOrBindBranch("default", "A", "tag1"))
	bound, _ = m.BranchTagForLabel("default", "A")
	assert.Equal(t, "tag1", bound)

	// Mismatched observation returns false and leaves the binding.
	assert.False(t, m.MatchOrBindBranch("default", "A", "tag2"))
	bound, _ = m.BranchTagForLabel("default", "A")
	assert.Equal(t, "tag1", bound, "mismatch must not overwrite the binding")

	// A different label is independent.
	assert.True(t, m.MatchOrBindBranch("default", "B", "tag2"))
}

func TestEnsureBranchSiblingInheritsParentIdentity(t *testing.T) {
	// The sibling-state inheritance is load-bearing for emit-side
	// forking: without copying Phase/PhaseHistory/Role/PeerName/
	// LastInviteCSeq from the parent, the answered sibling cannot
	// reach Answered (EventAnswerSent needs Ringing) or build a
	// routable ACK (LastInviteCSeq must match the published key) or
	// be torn down via cleanup BYE (PeerName must be set).
	m := NewManager()
	m.Set("default")
	parent := m.Get("default")

	// Drive parent into a state that exercises every inherited field.
	require.NoError(t, parent.Transition(EventInviteReceived))
	parent.peerName = "peer-x"
	parent.lastInviteCSeq = 42
	parent.callID = "call-id-1"
	parent.cseq = 7

	// First tag adopts parent (branch-zero); siblings come from a
	// second distinct tag.
	_ = m.EnsureBranch("default", "primaryTagOnParent")
	sib := m.EnsureBranch("default", "siblingTag")
	require.NotSame(t, parent, sib)

	assert.Equal(t, "default", sib.ForkParent)
	assert.Equal(t, "siblingTag", sib.BranchTag)
	assert.Equal(t, parent.callID, sib.callID, "Call-ID inherited")
	assert.Equal(t, parent.cseq, sib.cseq, "CSeq counter inherited")
	assert.Equal(t, parent.lastInviteCSeq, sib.lastInviteCSeq, "LastInviteCSeq inherited (load-bearing for ACK)")
	assert.Equal(t, parent.peerName, sib.peerName, "PeerName inherited (load-bearing for cleanup BYE)")
	assert.Equal(t, parent.CurrentPhase(), sib.CurrentPhase(), "phase inherited (so EventAnswerSent works)")
	assert.Equal(t, parent.CurrentRole(), sib.CurrentRole(), "role inherited")
	assert.Equal(t, parent.History(), sib.phaseHistory, "history inherited")
}

func TestResetForkGroupClearsAllMaps(t *testing.T) {
	// Verify the contract: ResetForkGroup clears primaryTag,
	// labelToTag, branchOrder, AND drops sibling dialogs entries.
	m := NewManager()
	m.Set("default")

	m.EnsureBranch("default", "p")
	m.EnsureBranch("default", "b1")
	m.EnsureBranch("default", "b2")
	m.BindBranchLabel("default", "L", "p")
	require.Len(t, m.branches("default"), 2)

	// Cross-check internal map state via re-resolution before reset.
	if _, ok := m.BranchTagForLabel("default", "L"); !ok {
		t.Fatal("precondition: label L bound")
	}

	m.ResetForkGroup("default")

	assert.Empty(t, m.branches("default"), "siblings dropped from dialogs map")
	if _, ok := m.BranchTagForLabel("default", "L"); ok {
		t.Error("labelToTag NOT cleared")
	}
	// primaryTag cleared: the next first-tag adopts the parent again.
	parent := m.Get("default")
	assert.Same(t, parent, m.EnsureBranch("default", "freshTag"),
		"primaryTag cleared (next tag adopts parent)")
}

func TestResetForkGroupKeyingPostPromote(t *testing.T) {
	// Regression for the alias-vs-State.Name confusion: ResetForkGroup
	// must be called with the parent ALIAS ("default"), NOT with
	// dialogs["default"].Name. After Promote, the alias still points
	// at a sibling whose Name is "default#tagB"; calling
	// ResetForkGroup("default#tagB") leaves the alias's primaryTag /
	// labelToTag / branchOrder stale, so the NEXT initial INVITE
	// inherits old fork-group routing state.
	m := NewManager()
	m.Set("default")

	// Build a fork group: tagA primary, tagB sibling, label A bound.
	_ = m.EnsureBranch("default", "tagA")
	_ = m.EnsureBranch("default", "tagB")
	m.BindBranchLabel("default", "A", "tagA")
	require.Len(t, m.branches("default"), 1) // tagA is primary-adopted, tagB is sibling

	// Promote tagB. Now dialogs["default"] = branch B (Name "default#tagB"),
	// but the alias is still "default".
	m.Promote("default", "tagB")
	promoted := m.Get("default")
	require.NotNil(t, promoted)
	assert.Equal(t, "default#tagB", promoted.Name,
		"promoted state's Name is its branch key, not the alias")

	// BUG case: passing the promoted State's Name resets the wrong
	// fork group ("default#tagB" has no routing state of its own),
	// leaving the real "default" group's state stale.
	m.ResetForkGroup(promoted.Name)
	if _, ok := m.BranchTagForLabel("default", "A"); !ok {
		t.Fatal("test setup: pre-condition lost; reset-by-Name should NOT have touched alias state")
	}

	// FIX case: passing the alias resets the actual fork group.
	m.ResetForkGroup("default")
	if _, ok := m.BranchTagForLabel("default", "A"); ok {
		t.Error("ResetForkGroup(alias) failed to clear labelToTag under the alias")
	}
}

func TestPromoteDoesNotOrphanPrimaryBranch(t *testing.T) {
	// Regression test for the Promote-orphans-branch-zero bug:
	// without forkRoot pinning, after Promote(parent, tagB) a late
	// EnsureBranch(parent, primaryTag=tagA) would return dialogs[parent]
	// (now branch B) due to the primary-tag adoption rule. A subsequent
	// captureDialogState on that "branch A" lookup would overwrite
	// branch B's RemoteTag/RemoteURI/RouteSet with branch A's values.
	m := NewManager()
	m.Set("default")
	parent := m.Get("default")

	// Branch A binds as primary (parent-adopt).
	branchA := m.EnsureBranch("default", "tagA")
	assert.Same(t, parent, branchA, "primary tag adopts parent")

	// Branch B forks as a sibling.
	branchB := m.EnsureBranch("default", "tagB")
	assert.NotSame(t, parent, branchB, "second tag forks a sibling")
	assert.Equal(t, "default", branchB.ForkParent)
	assert.Equal(t, "tagB", branchB.BranchTag)

	// Promote branch B — rebinds dialogs["default"] to branch B.
	m.Promote("default", "tagB")
	assert.Same(t, branchB, m.Get("default"), "Promote rebinds default to branch B")

	// Now a late EnsureBranch for branchA's tag MUST return branch A,
	// NOT the (now-promoted) parent alias (= branch B).
	lateA := m.EnsureBranch("default", "tagA")
	assert.Same(t, branchA, lateA, "late primary-tag lookup must return original branch A, not promoted branch B")
	assert.NotSame(t, branchB, lateA, "primary-tag lookup must NOT route to promoted branch B")

	// And EnsureBranch for branchB's tag must still return branch B.
	lateB := m.EnsureBranch("default", "tagB")
	assert.Same(t, branchB, lateB, "branch B tag still resolves to branch B")
}

func TestEnsureBranchSeedIsImmutableUnderBranchZeroMutation(t *testing.T) {
	// Regression for the "forkRoot is a live pointer" hole codex
	// flagged: if branch-zero itself answers (e.g., primary tag is
	// the answered branch), captureDialogState + EventAnswered mutate
	// it to Answering/Answered. A late new sibling that inherits from
	// a live forkRoot would start in that post-early-dialog phase and
	// its own FSM events would be invalid. The seed must be a snapshot
	// frozen at first-tag binding.
	m := NewManager()
	m.Set("default")
	parent := m.Get("default")

	require.NoError(t, parent.Transition(EventInviteSent))
	require.NoError(t, parent.Transition(EventRingingReceived))
	earlyPhase := parent.CurrentPhase() // "ringing"
	earlyHistoryLen := len(parent.History())

	// Bind branch-zero (primary).
	_ = m.EnsureBranch("default", "tagA")

	// Branch-zero itself "answers" — primary tag is the answered branch
	// (the answered-branch promotion is a no-op since primary adopts
	// the parent, so dialogs[parent] is still branch-zero).
	require.NoError(t, parent.Transition(EventAnswered))
	assert.Equal(t, PhaseAnswering, parent.CurrentPhase(),
		"branch-zero advanced past Ringing on its own answer")

	// Late new sibling arrives (e.g., retransmitted 1xx with a fresh
	// tag, or a misbehaving proxy forking after answer).
	branchC := m.EnsureBranch("default", "tagC")
	assert.Equal(t, earlyPhase, branchC.CurrentPhase(),
		"sibling inherits from FROZEN seed (early-dialog phase), not live branch-zero (Answering)")
	assert.Len(t, branchC.History(), earlyHistoryLen,
		"sibling phase history matches the seed, not the post-answer branch-zero")
}

func TestEnsureBranchPostPromoteSiblingInheritsFromForkRoot(t *testing.T) {
	// When a new branch tag arrives AFTER Promote, its identity
	// inheritance must come from the original fork root (branch-zero
	// at its early-dialog phase), NOT from the (post-Answered) promoted
	// branch. Otherwise the new branch starts in Answered phase and
	// its FSM is invalid.
	m := NewManager()
	m.Set("default")
	parent := m.Get("default")

	// Drive the parent through pre-fork events that the runner would
	// fire on the active dialog: INVITE sent, then 180 received.
	require.NoError(t, parent.Transition(EventInviteSent))
	require.NoError(t, parent.Transition(EventRingingReceived))
	wantPhase := parent.CurrentPhase()
	wantHistoryLen := len(parent.History())

	_ = m.EnsureBranch("default", "tagA") // primary-adopt
	branchB := m.EnsureBranch("default", "tagB")

	// Simulate branch B being answered: advance its phase past Ringing.
	require.NoError(t, branchB.Transition(EventAnswered))
	assert.Equal(t, PhaseAnswering, branchB.CurrentPhase(), "branch B advanced past Ringing")

	m.Promote("default", "tagB")

	// New branch C arrives AFTER Promote.
	branchC := m.EnsureBranch("default", "tagC")
	assert.NotSame(t, branchB, branchC, "new branch is distinct from promoted branch")
	assert.Equal(t, wantPhase, branchC.CurrentPhase(),
		"new branch inherits the FORK ROOT phase (early-dialog), not the promoted branch's Answered phase")
	assert.Len(t, branchC.History(), wantHistoryLen,
		"new branch inherits the FORK ROOT phase history, not the promoted branch's")
}

// --- Event log tests (cluster 3 F5) ---

func TestEventHistoryEmptyOnFreshState(t *testing.T) {
	s := NewState("x")
	assert.Empty(t, s.EventHistory(), "fresh state has no events logged")
}

func TestTransitionAppendsToEventLog(t *testing.T) {
	s := NewState("x")
	require.NoError(t, s.Transition(EventInviteSent))
	require.NoError(t, s.Transition(EventAnswered))
	hist := s.EventHistory()
	assert.Equal(t, []Event{EventInviteSent, EventAnswered}, hist,
		"Transition must append the event to the log")
}

func TestLogEventAppendsNonPhaseEvent(t *testing.T) {
	s := NewState("x")
	// Use a string literal so this test does not depend on a specific
	// REFER/NOTIFY event constant existing yet.
	s.LogEvent(Event("refer_sent"))
	s.LogEvent(Event("notify_received"))
	hist := s.EventHistory()
	assert.Equal(t, []Event{"refer_sent", "notify_received"}, hist)
}

func TestEventHistoryReturnsCopy(t *testing.T) {
	s := NewState("x")
	s.LogEvent(Event("a"))
	hist := s.EventHistory()
	hist[0] = Event("MUTATED")
	assert.Equal(t, []Event{"a"}, s.EventHistory(),
		"EventHistory must return a defensive copy")
}

func TestEventHistoryDropsOldestAtCap(t *testing.T) {
	s := NewState("x")
	// Fill to cap, then push one more — the first entry should drop.
	for i := range EventLogCap {
		s.LogEvent(Event("e" + strconv.Itoa(i)))
	}
	assert.Len(t, s.EventHistory(), EventLogCap)
	s.LogEvent(Event("overflow"))
	hist := s.EventHistory()
	assert.Len(t, hist, EventLogCap, "log size capped at EventLogCap")
	assert.Equal(t, Event("e1"), hist[0], "oldest entry dropped")
	assert.Equal(t, Event("overflow"), hist[EventLogCap-1], "newest entry retained")
}

func TestEventLogRaceFreeConcurrentReadWrite(t *testing.T) {
	// Concurrent LogEvent + EventHistory must be race-free under -race.
	s := NewState("x")
	var wg sync.WaitGroup
	const n = 200
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range n {
			s.LogEvent(Event("w" + strconv.Itoa(i)))
		}
	}()
	go func() {
		defer wg.Done()
		for range n {
			_ = s.EventHistory()
		}
	}()
	wg.Wait()
}

// --- Subscription management tests (cluster 3 M1+B) ---

func TestCreateSubscriptionStartsAwaitingFirstNotify(t *testing.T) {
	s := NewState("x")
	sub := s.CreateSubscription("refer", 42)
	require.NotNil(t, sub)
	assert.Equal(t, "refer", sub.Event)
	assert.Equal(t, uint32(42), sub.ReferCSeq)
	assert.Equal(t, SubscriptionAwaitingFirstNotify, sub.State,
		"new subscription must start in AwaitingFirstNotify, not Pending (codex v1 BLOCKER)")
	assert.True(t, s.HasOpenSubscription("refer"))
}

func TestCreateSubscriptionIdempotent(t *testing.T) {
	s := NewState("x")
	first := s.CreateSubscription("refer", 1)
	second := s.CreateSubscription("refer", 1)
	assert.Same(t, first, second, "duplicate create returns existing subscription")
}

func TestFindSubscriptionMisses(t *testing.T) {
	s := NewState("x")
	_ = s.CreateSubscription("refer", 1)
	assert.Nil(t, s.FindSubscription("refer", 2))
	assert.Nil(t, s.FindSubscription("dialog", 1))
}

func TestSubscriptionStateNotifyDriven(t *testing.T) {
	s := NewState("x")
	s.CreateSubscription("refer", 1)
	// Simulate first NOTIFY carrying Subscription-State: pending.
	sub := s.SetSubscriptionState("refer", 1, SubscriptionPending, "")
	require.NotNil(t, sub)
	assert.Equal(t, SubscriptionPending, sub.State)
	// Second NOTIFY: active.
	sub = s.SetSubscriptionState("refer", 1, SubscriptionActive, "")
	require.NotNil(t, sub)
	assert.Equal(t, SubscriptionActive, sub.State)
	// Final NOTIFY: terminated;reason=noresource.
	sub = s.SetSubscriptionState("refer", 1, SubscriptionTerminated, "noresource")
	require.NotNil(t, sub)
	assert.Equal(t, SubscriptionTerminated, sub.State)
	assert.Equal(t, "noresource", sub.TerminatedReason)
	assert.False(t, s.HasOpenSubscription("refer"))
}

func TestSubscriptionInitialNotifyMayTerminate(t *testing.T) {
	// RFC 3515 §2.4.5: the initial NOTIFY MAY be a terminating one.
	// The state machine must accept AwaitingFirstNotify → Terminated
	// directly without going through Pending or Active.
	s := NewState("x")
	s.CreateSubscription("refer", 1)
	sub := s.SetSubscriptionState("refer", 1, SubscriptionTerminated, "rejected")
	require.NotNil(t, sub)
	assert.Equal(t, SubscriptionTerminated, sub.State)
	assert.Equal(t, "rejected", sub.TerminatedReason)
}

func TestSetSubscriptionLastNotifyStatus(t *testing.T) {
	s := NewState("x")
	s.CreateSubscription("refer", 1)
	sub := s.SetSubscriptionLastNotifyStatus("refer", 1, 200)
	require.NotNil(t, sub)
	assert.Equal(t, 200, sub.LastNotifyStatus,
		"LastNotifyStatus carries sipfrag body status, NOT transport 2xx (codex v3 HIGH)")
}

func TestHasOpenSubscriptionPerEvent(t *testing.T) {
	s := NewState("x")
	s.CreateSubscription("refer", 1)
	s.CreateSubscription("refer", 2)
	s.SetSubscriptionState("refer", 1, SubscriptionTerminated, "deactivated")
	assert.True(t, s.HasOpenSubscription("refer"),
		"second refer subscription still open keeps HasOpenSubscription(refer)=true")
	s.SetSubscriptionState("refer", 2, SubscriptionTerminated, "noresource")
	assert.False(t, s.HasOpenSubscription("refer"))
}

func TestSubscriptionsRaceFreeReadWrite(t *testing.T) {
	s := NewState("x")
	s.CreateSubscription("refer", 1)
	var wg sync.WaitGroup
	const n = 200
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range n {
			s.SetSubscriptionLastNotifyStatus("refer", 1, 100+i)
		}
	}()
	go func() {
		defer wg.Done()
		for range n {
			_ = s.Subscriptions()
			_ = s.HasOpenSubscription("refer")
		}
	}()
	wg.Wait()
}

// --- Phase D tests (cluster 3) ---

func TestManagerAllDialogsExcludesForkBranches(t *testing.T) {
	m := NewManager()
	m.Set("d1")
	m.Set("d2")
	m.Set("d3")
	// Create a fork branch under d1; AllDialogs must skip it.
	_ = m.EnsureBranch("d1", "tagA")

	all := m.AllDialogs()
	got := make([]string, len(all))
	for i, s := range all {
		got[i] = s.Name
	}
	assert.Equal(t, []string{"d1", "d2", "d3"}, got, "fork branches excluded")
}

func TestResolveReplacesFields(t *testing.T) {
	m := NewManager()
	m.Set("d2")
	s := m.Get("d2")
	require.NotNil(t, s)
	s.callID = "abc-123"
	s.localTag = "lt-aaa"
	s.remoteTag = "rt-bbb"
	s.established = true

	assert.Equal(t, "abc-123;to-tag=rt-bbb;from-tag=lt-aaa", m.Resolve("dialog.d2.replaces"),
		"replaces tuple uses RFC 3891 order: call-id; to-tag=<peer>; from-tag=<us>")

	// URI-escaped form for embedding in Refer-To URI ?Replaces= param.
	escaped := m.Resolve("dialog.d2.replaces_uri_escaped")
	assert.Contains(t, escaped, "abc-123")
	assert.Contains(t, escaped, "%3B", "; must be URI-encoded")
	assert.Contains(t, escaped, "%3D", "= must be URI-encoded")
}

func TestResolveReplacesEmptyWhenIncomplete(t *testing.T) {
	m := NewManager()
	m.Set("d2")
	// CallID auto-populated by NewState; tags empty until INVITE flow.
	assert.Equal(t, "", m.Resolve("dialog.d2.replaces"),
		"missing LocalTag/RemoteTag must yield empty (don't emit half-tuples)")
	assert.Equal(t, "", m.Resolve("dialog.d2.replaces_uri_escaped"))
}

// TestClearOfferSnapshotKeyed (codex v3 HIGH 2): ClearOfferSnapshot
// only clears the snapshot when (cseq, method) match the value
// captured by SnapshotOfferForTransaction. A 2xx for an unrelated
// transaction must NOT erase the rollback snapshot held by a
// concurrently in-flight INVITE/PRACK/UPDATE.
func TestClearOfferSnapshotKeyed(t *testing.T) {
	s := NewState("test")
	s.SetOfferState(OfferLocal)

	// Snapshot for CSeq=5 method=INVITE.
	s.SnapshotOfferForTransaction(5, "INVITE")

	// Try to clear with a different transaction — must return false
	// and leave the snapshot intact.
	cleared := s.ClearOfferSnapshot(4, "UPDATE")
	assert.False(t, cleared, "ClearOfferSnapshot must NOT clear when (cseq, method) don't match")

	// Rollback still works for the original transaction.
	rolled := s.RollbackOfferIfPending(5, "INVITE")
	assert.True(t, rolled, "RollbackOfferIfPending must succeed for the original (cseq, method)")
	assert.Equal(t, OfferLocal, s.OfferState(), "OfferState restored to snapshot value")

	// Now a clear with the right key DOES work after another snapshot.
	s.SnapshotOfferForTransaction(7, "INVITE")
	cleared = s.ClearOfferSnapshot(7, "INVITE")
	assert.True(t, cleared, "ClearOfferSnapshot must clear when (cseq, method) match")
	// Second clear is a no-op (snapshot already gone).
	cleared = s.ClearOfferSnapshot(7, "INVITE")
	assert.False(t, cleared, "second ClearOfferSnapshot is a no-op")
}

// TestEnsureBranchInheritsOfferState (codex v3 HIGH 1): forked
// sibling branches inherit the parent's OfferState + inviteOACompleted
// so a response on the new branch starts from the correct early-
// dialog state rather than the default OfferNone.
func TestEnsureBranchInheritsOfferState(t *testing.T) {
	m := NewManager()
	m.Set("default")
	parent := m.Get("default")
	require.NoError(t, parent.Transition(EventInviteReceived))
	parent.SetOfferState(OfferLocal)
	parent.SetInviteOACompleted(true)

	// First tag adopts parent (branch-zero); a distinct second tag
	// creates a sibling that should inherit the parent's offer state.
	_ = m.EnsureBranch("default", "primaryTagOnParent")
	sib := m.EnsureBranch("default", "siblingTag")
	require.NotSame(t, parent, sib)

	assert.Equal(t, OfferLocal, sib.OfferState(), "sibling inherits parent OfferState")
	assert.True(t, sib.InviteOACompleted(), "sibling inherits parent inviteOACompleted")
}

func TestDelayedOfferOutLatch(t *testing.T) {
	s := NewState("original")
	if s.DelayedOfferOut() {
		t.Fatal("new dialog must default to early offer")
	}
	s.SetDelayedOfferOut(true)
	if !s.DelayedOfferOut() {
		t.Fatal("latch not recorded")
	}
	// The latch is per-INVITE-transaction, so clearing must be possible
	// without touching OfferState.
	s.SetOfferState(OfferRemote)
	s.SetDelayedOfferOut(false)
	if s.DelayedOfferOut() {
		t.Fatal("latch not cleared")
	}
	if got := s.OfferState(); got != OfferRemote {
		t.Fatalf("OfferState changed by latch write: got %v", got)
	}
}

// A forked sibling must inherit the delayed-offer latch from the seed
// for the same reason it inherits OfferState: each branch answers the
// offer in its own 2xx, and its ACK carries that answer only when the
// branch knows the parent INVITE went out without a description.
func TestEnsureBranchInheritsDelayedOfferLatch(t *testing.T) {
	m := NewManager()
	m.Set("call")
	parent := m.Get("call")
	parent.SetDelayedOfferOut(true)

	// First tag adopts the parent, which snapshots the seed.
	assert.Same(t, parent, m.EnsureBranch("call", "tagA"))

	b := m.EnsureBranch("call", "tagB")
	require.NotNil(t, b)
	assert.True(t, b.DelayedOfferOut(), "sibling branch lost the delayed-offer latch")

	// The seed is immutable: clearing the latch on branch-zero after
	// binding must not retroactively change a late sibling.
	parent.SetDelayedOfferOut(false)
	c := m.EnsureBranch("call", "tagC")
	require.NotNil(t, c)
	assert.True(t, c.DelayedOfferOut(), "late sibling must inherit the seed, not live branch-zero")
}

// The mirror case: an early-offer fork must not acquire the latch.
func TestEnsureBranchEarlyOfferHasNoLatch(t *testing.T) {
	m := NewManager()
	m.Set("call")
	parent := m.Get("call")
	parent.SetOfferState(OfferLocal)

	assert.Same(t, parent, m.EnsureBranch("call", "tagA"))
	b := m.EnsureBranch("call", "tagB")
	require.NotNil(t, b)
	assert.False(t, b.DelayedOfferOut())
	assert.Equal(t, OfferLocal, b.OfferState(), "branch still inherits OfferState")
}

// TestVisible: each named dialog once; a fork group under its parent's
// name, the answered branch once promoted, its sibling branches hidden.
func TestVisible(t *testing.T) {
	m := NewManager()
	m.Set("call")
	m.Set("other")
	m.EnsureBranch("call", "p")
	b := m.EnsureBranch("call", "answered")
	m.EnsureBranch("call", "lost")

	v := m.Visible()
	assert.Len(t, v, 2)
	assert.Same(t, m.Get("other"), v["other"])

	m.Promote("call", "answered")
	v = m.Visible()
	assert.Len(t, v, 2, "the promoted branch shows under its parent's name only")
	assert.Same(t, b, v["call"])
}
