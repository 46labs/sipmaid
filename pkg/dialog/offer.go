package dialog

// OfferState tracks the outstanding SDP offer per RFC 3264 from THIS
// endpoint's perspective.
//
//	OfferNone   — no offer outstanding; the next SDP-bearing message
//	              in either direction is a fresh offer.
//	OfferLocal  — we sent an offer; we await the peer's answer.
//	OfferRemote — peer sent us an offer; we owe an answer.
//
// The state machine is governed by SDPRoleFor in pkg/endpoint. The
// transitions are:
//
//	Outbound Offer  → OfferLocal
//	Inbound  Offer  → OfferRemote
//	Outbound Answer → OfferNone
//	Inbound  Answer → OfferNone
//	4xx-6xx final on a transaction that carried an offer
//	               → restore pre-transaction state (offer rejected).
type OfferState int

const (
	OfferNone OfferState = iota
	OfferLocal
	OfferRemote
)

// String returns a stable label for logs and event-history matching.
func (o OfferState) String() string {
	switch o {
	case OfferNone:
		return "none"
	case OfferLocal:
		return "local"
	case OfferRemote:
		return "remote"
	default:
		return "unknown"
	}
}

// offerAnswer is a dialog's RFC 3264 offer/answer state and the latches of
// its current INVITE transaction. Guarded by State.identityMu; the methods
// are pure and run under it.
type offerAnswer struct {
	// state is the outstanding offer: none, ours (local) or the peer's
	// (remote). SDPRoleFor in pkg/endpoint reads it to decide whether a
	// message carries an offer, an answer or no SDP.
	state OfferState
	// snapshot is state as it was when the request (pendingCSeq,
	// pendingMethod) went out with an offer or answer, so its 4xx-6xx final
	// can roll the cycle back (RFC 3264 §5.6). One cycle is in flight at a
	// time, so one snapshot.
	snapshot      OfferState
	snapshotValid bool
	pendingCSeq   uint32
	pendingMethod string
	// inviteOACompleted: the current INVITE transaction's offer was answered
	// in early dialog (a reliable 18x, PRACK 2xx or UPDATE 2xx), so the final
	// 2xx carries no new offer (RFC 3261 §13.2.1). Reset at the start of
	// each INVITE transaction, as delayedOfferOut is.
	inviteOACompleted bool
	// delayedOfferOut: the outbound INVITE deliberately carried no
	// description (`@sdp.mode delayed`); the peer offers in a response and
	// the ACK answers (RFC 3261 §13.2.1, RFC 6337 §2.1 pattern 2).
	delayedOfferOut bool
	// offerIn2xx is the CSeq of the INVITE whose 2xx carried an offer its
	// ACK has yet to answer, in either direction; zero when none.
	offerIn2xx uint32
}

// snapshotFor records state as the pre-transaction snapshot of (cseq,
// method). A snapshot of an earlier transaction is discarded: that cycle has
// completed, as cycles never overlap (RFC 3264 §6). One of the same
// transaction stays: it was taken before the transaction moved the state.
func (o *offerAnswer) snapshotFor(cseq uint32, method string) {
	if o.snapshotValid && o.pendingCSeq == cseq && o.pendingMethod == method {
		return
	}
	o.snapshot, o.snapshotValid, o.pendingCSeq, o.pendingMethod = o.state, true, cseq, method
}

// settle spends the snapshot when (cseq, method) is the pending transaction,
// restoring state from it when rollback is set, and reports whether it
// matched.
func (o *offerAnswer) settle(cseq uint32, method string, rollback bool) bool {
	if !o.snapshotValid || o.pendingCSeq != cseq || o.pendingMethod != method {
		return false
	}
	if rollback {
		o.state = o.snapshot
	}
	o.snapshotValid, o.pendingCSeq, o.pendingMethod = false, 0, ""
	return true
}

// takeOfferIn2xx reports whether the open offer is the one the 2xx to INVITE
// cseq carried, and clears it: that INVITE's ACK settles it.
func (o *offerAnswer) takeOfferIn2xx(cseq uint32) bool {
	if cseq == 0 || o.offerIn2xx != cseq {
		return false
	}
	o.offerIn2xx = 0
	return true
}
