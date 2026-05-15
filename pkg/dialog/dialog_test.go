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
