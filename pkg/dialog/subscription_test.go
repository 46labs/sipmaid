package dialog

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSubscriptionStateString(t *testing.T) {
	tests := []struct {
		state SubscriptionState
		want  string
	}{
		{SubscriptionAwaitingFirstNotify, "awaiting_first_notify"},
		{SubscriptionPending, "pending"},
		{SubscriptionActive, "active"},
		{SubscriptionTerminated, "terminated"},
		{SubscriptionState(99), "unknown"},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, tt.state.String())
	}
}

func TestSubscriptionIsOpen(t *testing.T) {
	open := []SubscriptionState{
		SubscriptionAwaitingFirstNotify,
		SubscriptionPending,
		SubscriptionActive,
	}
	for _, st := range open {
		s := &Subscription{State: st}
		assert.True(t, s.IsOpen(), "subscription in %s should be open", st)
	}
	s := &Subscription{State: SubscriptionTerminated}
	assert.False(t, s.IsOpen(), "terminated subscription is not open")
}

func TestSubscriptionInitialState(t *testing.T) {
	// The default SubscriptionState (zero value) is the local marker
	// AwaitingFirstNotify, not RFC "pending" — codex v1 BLOCKER on
	// activating-on-2xx-to-REFER. The zero value reflects that we
	// haven't yet learned the RFC state from a NOTIFY.
	s := Subscription{Event: "refer", ReferCSeq: 1}
	assert.Equal(t, SubscriptionAwaitingFirstNotify, s.State,
		"zero-value Subscription must start in AwaitingFirstNotify, not Pending")
}
