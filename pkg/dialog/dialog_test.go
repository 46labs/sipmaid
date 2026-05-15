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

func TestManagerDefaultDialog(t *testing.T) {
	m := NewManager()
	assert.Nil(t, m.Active())
	assert.Equal(t, "", m.ActiveName())
}
