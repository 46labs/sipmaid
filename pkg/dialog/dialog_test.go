package dialog

import (
	"testing"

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
	assert.Equal(t, PhaseAnswered, s.Phase)

	require.NoError(t, s.Transition(EventByeReceived))
	assert.Equal(t, PhaseTerminating, s.Phase)

	require.NoError(t, s.Transition(EventByeOKSent))
	assert.Equal(t, PhaseTerminated, s.Phase)

	// PhaseHistory captures every step.
	assert.Equal(t,
		[]Phase{PhaseInit, PhaseRinging, PhaseAnswered, PhaseTerminating, PhaseTerminated},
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
	assert.Equal(t, PhaseAnswered, s.Phase)

	require.NoError(t, s.Transition(EventBye))
	assert.Equal(t, PhaseTerminating, s.Phase)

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
	assert.Equal(t, PhaseAnswered, s.Phase)
}

func TestCancelTransition(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseDialing

	require.NoError(t, s.Transition(EventCancelled))
	assert.Equal(t, PhaseTerminated, s.Phase)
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
	assert.Equal(t, []Phase{PhaseInit, PhaseDialing, PhaseAnswered}, s.PhaseHistory)

	require.NoError(t, s.Transition(EventBye))
	require.NoError(t, s.Transition(EventByeOK))
	assert.Equal(t, []Phase{PhaseInit, PhaseDialing, PhaseAnswered, PhaseTerminating, PhaseTerminated}, s.PhaseHistory)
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

	m.Set("consult")
	require.NoError(t, m.Active().Transition(EventInviteSent))

	trans := m.Transitions()
	assert.Equal(t, "init -> dialing -> answered", trans["original"])
	assert.Equal(t, "init -> dialing", trans["consult"])
}
