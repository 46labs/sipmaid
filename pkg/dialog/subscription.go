package dialog

// SubscriptionState is the lifecycle state of a SIP subscription per
// RFC 6665 §4.1.3, with one local marker pre-state.
type SubscriptionState int

const (
	// SubscriptionAwaitingFirstNotify is a LOCAL marker: REFER was
	// sent (or received and 2xx-accepted), but no NOTIFY has arrived
	// yet. This is NOT the RFC "pending" state — RFC 6665 §4.1.3
	// derives subscription state from the Subscription-State header
	// in the first NOTIFY. v1 of cluster 3 incorrectly activated the
	// subscription on 2xx-to-REFER (codex v1 BLOCKER); v4 defers RFC
	// state transitions to the first NOTIFY.
	SubscriptionAwaitingFirstNotify SubscriptionState = iota
	// SubscriptionPending corresponds to RFC 6665 "pending":
	// subscription accepted, not yet processing.
	SubscriptionPending
	// SubscriptionActive corresponds to RFC 6665 "active": the
	// notifier is processing the subscription.
	SubscriptionActive
	// SubscriptionTerminated corresponds to RFC 6665 "terminated":
	// the subscription is over. No reopen path for refer-event
	// (RFC 6665 destroys the subscription on the terminating NOTIFY
	// transaction).
	SubscriptionTerminated
)

// String renders the state for logging and assertion-event messages.
func (s SubscriptionState) String() string {
	switch s {
	case SubscriptionAwaitingFirstNotify:
		return "awaiting_first_notify"
	case SubscriptionPending:
		return "pending"
	case SubscriptionActive:
		return "active"
	case SubscriptionTerminated:
		return "terminated"
	default:
		return "unknown"
	}
}

// Subscription tracks a SIP subscription on a dialog. Cluster 3 only
// creates refer-event subscriptions (RFC 3515 §2); future event
// packages would extend the type rather than duplicating it.
type Subscription struct {
	// Event is the event package, e.g. "refer".
	Event string
	// ReferCSeq is the CSeq number of the REFER that created the
	// subscription. Used as the `id` parameter in subsequent REFERs
	// on the same dialog (RFC 3515 §2.4.6) and to correlate inbound
	// NOTIFYs to this subscription.
	ReferCSeq uint32
	// State is the lifecycle state. AwaitingFirstNotify until the
	// first NOTIFY arrives; then driven by Subscription-State header.
	State SubscriptionState
	// LastNotifyStatus is the sipfrag status-line from the most
	// recent NOTIFY's body (NOT the transport 2xx response to the
	// NOTIFY). Used by audit (@assert.refer.succeeded reads this).
	LastNotifyStatus int
	// TerminatedReason captures the reason parameter from the
	// terminating Subscription-State header (RFC 6665 §4.1.3):
	// "noresource", "deactivated", "probation", "rejected",
	// "timeout", "giveup", "invariant", etc. Empty until terminated.
	TerminatedReason string
}

// IsOpen reports whether the subscription is still in flight. False
// once terminated. Used by cleanup gating. Value receiver so callers
// reading a snapshot from State.Subscriptions() can invoke it without
// taking an address.
func (s Subscription) IsOpen() bool {
	return s.State != SubscriptionTerminated
}
