package dialog

import (
	"context"
	"fmt"
	"sync"

	"github.com/google/uuid"
)

type Phase string

const (
	PhaseInit    Phase = "init"
	PhaseDialing Phase = "dialing" // UAC: INVITE sent, awaiting provisional/final

	// PhaseTrying is the UAC-side state after receiving a 100 Trying.
	// Distinct from PhaseEarly: 100 carries no SDP and no alerting
	// signal, only "the call is being processed". Per RFC 3261 §17.2.1
	// proxies may originate 100; we don't differentiate the origin.
	PhaseTrying Phase = "trying"

	// PhaseRinging is dual-meaning, disambiguated by State.Role:
	//   Role=UAS — INVITE received, awaiting local answer/reject
	//   Role=UAC — 180 Ringing received, peer is alerting
	PhaseRinging Phase = "ringing"

	// PhaseEarly is the UAC-side state after receiving 183 Session
	// Progress (early media may flow). 181/182/189 fall back here
	// via the coarse EventProvisional path.
	PhaseEarly Phase = "early"

	// PhaseAnswering is the in-between state after the 2xx final
	// response was sent (UAS) or received (UAC) but the ACK has not
	// yet completed. ACK-receipt (UAS) or ACK-send (UAC) moves the
	// dialog to PhaseAnswered.
	PhaseAnswering Phase = "answering"

	PhaseAnswered Phase = "answered"
	PhaseHeld     Phase = "held"
	PhaseUpdating Phase = "updating"

	// PhaseCancelling is the transient state after CANCEL was sent
	// (UAC, via EventCancelled) or received (UAS, via
	// EventCancelReceived). Resolves to PhaseCancelled on
	// EventCancelConfirmed (487 observed) or to PhaseAnswering if
	// a late 2xx beat the CANCEL (RFC 3261 §15.1.2 race).
	PhaseCancelling Phase = "cancelling"

	// PhaseCancelled is the terminal state for a dialog that was
	// cancelled and the 487 was observed. Distinct from
	// PhaseTerminated which is the post-BYE / error-response /
	// transport-failure terminal. Keeps the cause distinguishable
	// in audit reports.
	PhaseCancelled Phase = "cancelled"

	// PhaseEnding: BYE in flight, awaiting 2xx.
	PhaseEnding Phase = "ending"

	PhaseTerminated Phase = "terminated"
)

type Event string

const (
	// UAC-side events (this endpoint initiated the dialog).
	EventInviteSent    Event = "invite_sent"
	EventProvisional   Event = "provisional" // coarse 1xx; lands in PhaseEarly
	EventAnswered      Event = "answered"
	EventBye           Event = "bye"
	EventByeOK         Event = "bye_ok"
	EventCancelled     Event = "cancelled"
	EventErrorResponse Event = "error_response"
	// EventChallenged: a 401/407 ended the initial INVITE transaction without
	// forming a dialog (RFC 3261 §22). The dialog returns to PhaseInit so the
	// credentialed retry is a fresh initial INVITE on the same Call-ID.
	EventChallenged       Event = "challenged"
	EventReInviteSent     Event = "reinvite_sent"
	EventHeld             Event = "held"
	EventResumed          Event = "resumed"
	EventReInviteRejected Event = "reinvite_rejected"
	EventTransportFailure Event = "transport_failure"

	// UAS-side events (this endpoint accepted the dialog).
	EventInviteReceived Event = "invite_received"
	EventAnswerSent     Event = "answer_sent"
	EventByeReceived    Event = "bye_received"
	EventByeOKSent      Event = "bye_ok_sent"

	// Specific provisional events (preferred over EventProvisional
	// for endpoint code that knows the wire status code).
	EventTryingReceived  Event = "trying_received"  // UAC got 100
	EventRingingReceived Event = "ringing_received" // UAC got 180
	EventEarlyMedia      Event = "early_media"      // UAC got 183

	// ACK lifecycle events (initial-INVITE only — re-INVITE
	// completion is SDP-driven via EventResumed / EventHeld).
	EventAckSent     Event = "ack_sent"     // UAC sent ACK for 2xx
	EventAckReceived Event = "ack_received" // UAS got ACK for 2xx

	// Re-INVITE receive path (UAS gets a re-INVITE in an established dialog).
	EventReInviteReceived Event = "reinvite_received"

	// CANCEL race events (RFC 3261 §15.1.2).
	EventCancelReceived  Event = "cancel_received"  // UAS got CANCEL
	EventCancelConfirmed Event = "cancel_confirmed" // 487 observed

	// REFER and NOTIFY events. A REFER creates an implicit refer-event
	// subscription (RFC 3515 §2). None moves the phase; they are logged.
	EventReferSent              Event = "refer_sent"
	EventReferReceived          Event = "refer_received"
	EventReferAccepted          Event = "refer_accepted" // 2xx to REFER (observability — does NOT change subscription state per RFC 6665 §4.1.3)
	EventReferRejected          Event = "refer_rejected" // 4xx/5xx/6xx to REFER
	EventNotifySent             Event = "notify_sent"
	EventNotifyReceived         Event = "notify_received"
	EventNotifyFailed           Event = "notify_failed"   // 4xx/5xx/6xx response to a sent NOTIFY
	EventReferProgress          Event = "refer_progress"  // sipfrag 1xx
	EventReferSucceeded         Event = "refer_succeeded" // sipfrag 2xx
	EventReferFailed            Event = "refer_failed"    // sipfrag 3xx-6xx
	EventSubscriptionTerminated Event = "subscription_terminated"

	// PRACK (RFC 3262) and UPDATE (RFC 3311) events. None moves the
	// phase; they are logged.
	EventReliableProvisional Event = "reliable_provisional" // UAC observed reliable 1xx with RSeq
	EventPrackSent           Event = "prack_sent"           // UAC sent PRACK
	EventPrackReceived       Event = "prack_received"       // UAS got PRACK
	EventPrackAcked          Event = "prack_acked"          // 200 OK to PRACK
	EventUpdateSent          Event = "update_sent"
	EventUpdateReceived      Event = "update_received"
	EventUpdateAccepted      Event = "update_accepted"     // 2xx to UPDATE
	EventUpdateRejected      Event = "update_rejected"     // 4xx-6xx to UPDATE
	EventPrackRAckMismatch   Event = "prack_rack_mismatch" // inbound PRACK with RAck not matching outstanding RSeq (RFC 3262 §3 → 481)

	// SDP role enforcement event (peer-misbehavior observability).
	EventSdpRoleViolation Event = "sdp_role_violation" // inbound Invalid + body
	// EventOfferUnanswered: an ACK went out without the answer a delayed
	// offer's 2xx was owed (RFC 3264 §4 breach, scripted with @sdp.mode
	// none or delayed on the ACK).
	EventOfferUnanswered Event = "offer_unanswered"
)

// Role identifies whether this endpoint initiated the dialog (UAC)
// or accepted it (UAS). Set once at dialog creation and immutable
// thereafter. Disambiguates dual-meaning phases (notably Ringing).
type Role string

const (
	RoleNone Role = ""
	RoleUAC  Role = "uac"
	RoleUAS  Role = "uas"
)

type State struct {
	Name string

	// phaseMu serializes Phase / PhaseHistory / preUpdatePhase /
	// Role / updatingDirection access. Reads from sipgo handler
	// goroutines race with reads from the runner and tests when
	// Transition writes the next phase; a dedicated lock keeps
	// the FSM consistent without dragging the rest of State's
	// fields into the same critical section.
	//
	// Callers must use CurrentPhase() / History() / Role() /
	// UpdatingDirection() — direct field reads are NOT safe under
	// concurrent transitions.
	phaseMu        sync.RWMutex
	phase          Phase
	phaseHistory   []Phase // append-only log of phases this dialog has been in
	preUpdatePhase Phase
	// eventHistory records every dialog event: phase transitions
	// (Transition) and logged events (LogEvent: REFER, NOTIFY,
	// subscriptions, PRACK, UPDATE). Append-only, dropping the oldest past
	// EventLogCap. Guarded by phaseMu; read via EventHistory().
	eventHistory []Event

	// subscriptions are the dialog's SIP subscriptions, refer-event ones
	// today, looked up by (Event, ReferCSeq) to tell several REFERs on one
	// dialog apart. Guarded by phaseMu.
	subscriptions []*Subscription

	// earlyDialog is true once early-dialog identifiers have been
	// captured from a tagged provisional response (1xx with To-tag,
	// RFC 3261 §12.2). Distinct from Established which only flips on
	// the 2xx. PRACK and UPDATE in an early dialog use the
	// captured To-tag / RouteSet / RemoteURI before the dialog is
	// fully established. Guarded by identityMu (set alongside
	// RemoteTag/RemoteURI/RouteSet captures).
	earlyDialog bool

	// firstProvisional is set true when the FSM observes/sends the
	// first 1xx response on this dialog. It gates
	// RFC 3311 §5.1 (UPDATE legal only AFTER first 1xx, or in
	// established dialog). Guarded by phaseMu (set inside Transition
	// on first provisional event).
	firstProvisional bool

	// oa is the offer/answer state and the latches of the current INVITE
	// transaction (offer.go). Guarded by identityMu.
	oa offerAnswer

	// RSeq counters for 100rel (RFC 3262 §7.1).
	// outboundRSeq: per-dialog monotonic 31-bit value the UAS stamps
	//   on each reliable 1xx it sends. Initialized to a random
	//   31-bit number on first reliable send.
	// lastReceivedRSeq + lastReceivedRSeqCSeq + lastReceivedRSeqMethod:
	//   captured on the UAC side from inbound reliable 1xx so the
	//   PRACK builder can render RAck per RFC 3262 §7.2:
	//     RAck: <rseq> <cseq> <method>
	// All guarded by identityMu.
	outboundRSeq           uint32
	lastSentRSeqCSeq       uint32
	lastSentRSeqMethod     string
	lastReceivedRSeq       uint32
	lastReceivedRSeqCSeq   uint32
	lastReceivedRSeqMethod string

	// challenges holds the peer's unanswered 401/407 per request method;
	// answeredNonces lists every nonce credentials were computed for.
	// Both guarded by identityMu.
	challenges     map[string]Challenge
	answeredNonces map[string]bool

	// role is the dialog-lifetime identity (UAC = this endpoint
	// initiated, UAS = this endpoint accepted). Set on first
	// Transition out of Init. Exported for backwards-compatible
	// access through role(); direct writes bypass phaseMu and race.
	role Role
	// updatingDirection tracks who initiated the CURRENT re-INVITE
	// (cleared when leaving PhaseUpdating). Unexported to enforce
	// write-through-Transition discipline so RFC 3261 §14.2 glare
	// gating (UAS reject vs. UAC 491 send) reads a consistent value.
	updatingDirection Role
	// updatingCSeq is the CSeq of the re-INVITE that opened the current
	// PhaseUpdating, so an overlapping re-INVITE's final does not resolve
	// it. 0 when unknown (entered through Transition).
	updatingCSeq uint32

	// phaseChanged is closed (and replaced with a fresh open channel)
	// on every observable state change: phase transitions, subscription
	// create / state / last-NOTIFY-status updates. WaitForPhase and
	// WaitForCondition use it as the "something changed, re-read"
	// signal so tests and internal code can synchronize on state
	// evolution without polling. nil-checked at construction in
	// NewState.
	phaseChanged chan struct{}

	// identityMu serializes the SIP-identity fields below
	// (CallID through PeerName). Reads from the response goroutine
	// (captureDialogState), the runner sending in-dialog requests,
	// the response builder (sendResponse stable-To-tag), and the
	// fork-group manager (ensureBranchLocked seeding a sibling) all
	// race without it. Lock ordering relative to other mutexes in
	// the system: d.mu (endpoint) → Manager.mu → State.identityMu →
	// State.phaseMu. All identity fields are still EXPORTED for
	// backwards-compatible direct reads in tests and in code paths
	// that hold an exclusive lock by construction (NewState + the
	// branch-creation site in ensureBranchLocked while the State is
	// unshared); production code paths use the accessor methods
	// (Identity, Capture, NextCSeq, EnsureLocalTag, etc.) so the
	// lock discipline is enforced where it matters.
	identityMu     sync.RWMutex
	callID         string
	localTag       string
	remoteTag      string
	cseq           uint32
	routeSet       []string // Record-Route URIs as strings
	remoteURI      string   // Remote Contact URI as string
	established    bool     // true once the 2xx is captured
	lastInviteCSeq uint32   // CSeq of the last INVITE (for ACK reuse)
	// peerName is the participant name of the dialog peer (resolved
	// through the endpoint's target resolver). Captured at INVITE
	// send time on the UAC side. Used by runner cleanup to construct
	// a syntactically valid BYE that resolveTarget can actually route.
	peerName string
	// localFrom is the From the local side sent on the request that
	// created the dialog. In-dialog requests reuse it (RFC 3261 §12.2.1.1).
	localFrom FromIdentity
	// remoteParty is the remote URI and display name: the To the UAC
	// sent, the From the UAS received. In-dialog requests carry it as To.
	remoteParty FromIdentity

	// ForkParent is the parent dialog name when this State is a forked
	// branch within an INVITE fork group; empty for the parent State and
	// for non-forked dialogs. Set at branch creation, not mutated after.
	ForkParent string
	// BranchTag is the SIP tag that keys this branch within its fork
	// group (minted local-tag on the emit side, observed peer To-tag on
	// the receive side). Empty for the parent State. Set once before the
	// branch's first wire message.
	BranchTag string
}

// read returns get() under mu's read lock; update runs set under its write
// lock and modify returns fn() under it. State's accessors are these around
// a field, so no caller reads a field that Transition or a capture may be
// writing.
func read[T any](mu *sync.RWMutex, get func() T) T {
	mu.RLock()
	defer mu.RUnlock()
	return get()
}

func update(mu *sync.RWMutex, set func()) {
	mu.Lock()
	defer mu.Unlock()
	set()
}

func modify[T any](mu *sync.RWMutex, fn func() T) T {
	mu.Lock()
	defer mu.Unlock()
	return fn()
}

// CurrentPhase returns the dialog's current FSM phase. Safe for concurrent
// use against goroutines running Transition.
func (s *State) CurrentPhase() Phase { return read(&s.phaseMu, func() Phase { return s.phase }) }

// CurrentRole returns the dialog's role (UAC, UAS or none).
func (s *State) CurrentRole() Role { return read(&s.phaseMu, func() Role { return s.role }) }

// UpdatingDirection returns the role of whoever initiated the current
// re-INVITE (RoleUAC if this endpoint sent it, RoleUAS if it received one),
// RoleNone outside PhaseUpdating.
func (s *State) UpdatingDirection() Role {
	return read(&s.phaseMu, func() Role { return s.updatingDirection })
}

// History returns a copy of the phase history.
func (s *State) History() []Phase {
	return read(&s.phaseMu, func() []Phase {
		out := make([]Phase, len(s.phaseHistory))
		copy(out, s.phaseHistory)
		return out
	})
}

// EventLogCap bounds the dialog event log. When exceeded, the oldest
// entries are dropped (FIFO). Sized for typical cert scenarios with
// headroom for noisy multi-NOTIFY transfer flows.
const EventLogCap = 256

// LogEvent appends a non-phase observability event (PRACK, UPDATE, REFER,
// NOTIFY and subscription lifecycle) to the dialog's event log. Transition
// appends phase changes itself.
func (s *State) LogEvent(event Event) {
	update(&s.phaseMu, func() {
		s.appendEventLocked(event)
		s.signalPhaseChange()
	})
}

// appendEventLocked appends to eventHistory with drop-oldest at cap.
// Caller must hold phaseMu write lock.
func (s *State) appendEventLocked(event Event) {
	if len(s.eventHistory) >= EventLogCap {
		// Drop oldest. Copy is cheap relative to the underlying array
		// and keeps the slice header simple.
		s.eventHistory = append(s.eventHistory[:0], s.eventHistory[1:]...)
	}
	s.eventHistory = append(s.eventHistory, event)
}

// EventHistory returns a copy of the event log.
func (s *State) EventHistory() []Event {
	return read(&s.phaseMu, func() []Event {
		out := make([]Event, len(s.eventHistory))
		copy(out, s.eventHistory)
		return out
	})
}

// --- Subscription management ---

// CreateSubscription registers a new Subscription on the dialog in
// SubscriptionAwaitingFirstNotify, not Pending: the first NOTIFY sets the
// RFC state (RFC 6665 §4.1.3). An existing subscription with the same
// (event, referCSeq) is returned instead.
func (s *State) CreateSubscription(event string, referCSeq uint32) *Subscription {
	s.phaseMu.Lock()
	defer s.phaseMu.Unlock()
	if sub := s.findSubscriptionLocked(event, referCSeq); sub != nil {
		return sub
	}
	sub := &Subscription{
		Event:     event,
		ReferCSeq: referCSeq,
		State:     SubscriptionAwaitingFirstNotify,
	}
	s.subscriptions = append(s.subscriptions, sub)
	s.signalPhaseChange()
	return sub
}

// FindSubscription returns the subscription matching (event, referCSeq)
// or nil if none.
func (s *State) FindSubscription(event string, referCSeq uint32) *Subscription {
	s.phaseMu.RLock()
	defer s.phaseMu.RUnlock()
	return s.findSubscriptionLocked(event, referCSeq)
}

// findSubscriptionLocked walks s.subscriptions without locking; caller
// must hold phaseMu.
func (s *State) findSubscriptionLocked(event string, referCSeq uint32) *Subscription {
	for _, sub := range s.subscriptions {
		if sub.Event == event && sub.ReferCSeq == referCSeq {
			return sub
		}
	}
	return nil
}

// HasOpenSubscription reports whether the dialog has any non-terminated
// subscription of the given event package. Used by cleanup gating to
// decide whether to wait for transfer completion before issuing BYE.
func (s *State) HasOpenSubscription(event string) bool {
	s.phaseMu.RLock()
	defer s.phaseMu.RUnlock()
	for _, sub := range s.subscriptions {
		if sub.Event == event && sub.IsOpen() {
			return true
		}
	}
	return false
}

// SetSubscriptionState atomically updates a subscription's state. The
// caller passes the new state derived from the NOTIFY's
// Subscription-State header value ("pending" / "active" / "terminated").
// reason is recorded on terminated transitions; ignored otherwise.
// Returns the updated Subscription, or nil if no match.
func (s *State) SetSubscriptionState(event string, referCSeq uint32, next SubscriptionState, reason string) *Subscription {
	s.phaseMu.Lock()
	defer s.phaseMu.Unlock()
	sub := s.findSubscriptionLocked(event, referCSeq)
	if sub == nil {
		return nil
	}
	sub.State = next
	if next == SubscriptionTerminated {
		sub.TerminatedReason = reason
	}
	s.signalPhaseChange()
	return sub
}

// SetSubscriptionLastNotifyStatus records the sipfrag status from the
// most recent NOTIFY body on this subscription. Updated only from the
// NOTIFY request body's status-line, never from the 2xx-to-NOTIFY
// transport response.
func (s *State) SetSubscriptionLastNotifyStatus(event string, referCSeq uint32, status int) *Subscription {
	s.phaseMu.Lock()
	defer s.phaseMu.Unlock()
	sub := s.findSubscriptionLocked(event, referCSeq)
	if sub == nil {
		return nil
	}
	sub.LastNotifyStatus = status
	s.signalPhaseChange()
	return sub
}

// Subscriptions returns a value-copy snapshot of the dialog's
// subscriptions. Each entry is a struct copy so callers can read fields
// without holding any State lock. Use SetSubscriptionState /
// SetSubscriptionLastNotifyStatus to mutate; never write to the
// returned slice's fields.
func (s *State) Subscriptions() []Subscription {
	s.phaseMu.RLock()
	defer s.phaseMu.RUnlock()
	out := make([]Subscription, len(s.subscriptions))
	for i, sub := range s.subscriptions {
		out[i] = *sub
	}
	return out
}

// FromIdentity is a From header's display name and URI, the URI whole
// (scheme and URI parameters included) so in-dialog requests repeat it
// exactly. The zero value means no From has been recorded.
type FromIdentity struct {
	Display string
	URI     string
}

// Recorded reports whether a From was stored.
func (f FromIdentity) Recorded() bool { return f.URI != "" }

// IdentitySnapshot is a read-only atomic copy of a State's identity
// fields. Returned by Identity(). RouteSet is a fresh slice so callers
// can mutate it without affecting the State.
type IdentitySnapshot struct {
	CallID         string
	LocalTag       string
	RemoteTag      string
	CSeq           uint32
	RouteSet       []string
	RemoteURI      string
	Established    bool
	LastInviteCSeq uint32
	PeerName       string
	LocalFrom      FromIdentity
	RemoteParty    FromIdentity
}

// Identity returns an atomic snapshot of the dialog's identity fields, all
// from the same instant.
func (s *State) Identity() IdentitySnapshot {
	return read(&s.identityMu, func() IdentitySnapshot {
		var rs []string
		if len(s.routeSet) > 0 {
			rs = append(rs, s.routeSet...)
		}
		return IdentitySnapshot{
			CallID:         s.callID,
			LocalTag:       s.localTag,
			RemoteTag:      s.remoteTag,
			CSeq:           s.cseq,
			RouteSet:       rs,
			RemoteURI:      s.remoteURI,
			Established:    s.established,
			LastInviteCSeq: s.lastInviteCSeq,
			PeerName:       s.peerName,
			LocalFrom:      s.localFrom,
			RemoteParty:    s.remoteParty,
		}
	})
}

// CaptureFromResponse updates the dialog's identity from a 2xx to INVITE:
// empty values are skipped, and the dialog is established.
func (s *State) CaptureFromResponse(localTag, remoteTag, remoteURI string, routeSet []string) {
	update(&s.identityMu, func() {
		if localTag != "" {
			s.localTag = localTag
		}
		if remoteTag != "" {
			s.remoteTag = remoteTag
		}
		if remoteURI != "" {
			s.remoteURI = remoteURI
		}
		if len(routeSet) > 0 {
			s.routeSet = routeSet
		}
		s.established = true
	})
}

// CaptureFromRequest updates the request-derived identity on the UAS side
// at INVITE receipt. Empty values are skipped so a later capture cannot
// regress an earlier one; the dialog is established only on the 2xx send
// (SetEstablished).
func (s *State) CaptureFromRequest(callID, remoteTag, remoteURI string, routeSet []string) {
	update(&s.identityMu, func() {
		if callID != "" {
			s.callID = callID
		}
		if remoteTag != "" {
			s.remoteTag = remoteTag
		}
		if remoteURI != "" {
			s.remoteURI = remoteURI
		}
		if len(routeSet) > 0 {
			s.routeSet = routeSet
		}
	})
}

// SetEstablished sets the dialog's Established flag.
func (s *State) SetEstablished(established bool) {
	update(&s.identityMu, func() { s.established = established })
}

// SetEarlyDialog marks early-dialog identifiers captured from a tagged
// provisional (RFC 3261 §12.2); IsEarlyDialog reads the marker.
func (s *State) SetEarlyDialog(early bool) { update(&s.identityMu, func() { s.earlyDialog = early }) }

// IsEarlyDialog reports whether early-dialog identifiers have been captured.
func (s *State) IsEarlyDialog() bool {
	return read(&s.identityMu, func() bool { return s.earlyDialog })
}

// SetFirstProvisional marks the first 1xx seen or sent on this dialog, which
// gates UPDATE (RFC 3311 §5.1); HasFirstProvisional reads the marker.
func (s *State) SetFirstProvisional(seen bool) {
	update(&s.phaseMu, func() {
		s.firstProvisional = seen
		s.signalPhaseChange()
	})
}

// HasFirstProvisional reports whether a first 1xx has been seen or sent.
func (s *State) HasFirstProvisional() bool {
	return read(&s.phaseMu, func() bool { return s.firstProvisional })
}

// OfferState returns the dialog's outstanding SDP offer (RFC 3264).
func (s *State) OfferState() OfferState {
	return read(&s.identityMu, func() OfferState { return s.oa.state })
}

// SetOfferState records the offer state as offer/answer cycles open and
// close: an outbound offer gives OfferLocal, an inbound one OfferRemote, an
// answer either way OfferNone.
func (s *State) SetOfferState(next OfferState) { update(&s.identityMu, func() { s.oa.state = next }) }

// SnapshotOfferForTransaction records the offer state as the pre-transaction
// snapshot of the request (cseq, method), just before SetOfferState rolls it
// forward, so RollbackOfferIfPending can restore it when the transaction
// fails (RFC 3264 §5.6).
func (s *State) SnapshotOfferForTransaction(cseq uint32, method string) {
	update(&s.identityMu, func() { s.oa.snapshotFor(cseq, method) })
}

// RollbackOfferIfPending restores the snapshot when (cseq, method) is the
// pending transaction, on its 4xx-6xx final, and reports whether it did.
// The snapshot is then spent.
func (s *State) RollbackOfferIfPending(cseq uint32, method string) bool {
	return modify(&s.identityMu, func() bool { return s.oa.settle(cseq, method, true) })
}

// ClearOfferSnapshot discards the snapshot when (cseq, method) is the
// pending transaction, on its 2xx: the cycle closed. Keyed so a 2xx for an
// unrelated transaction cannot erase the snapshot of an in-flight one.
func (s *State) ClearOfferSnapshot(cseq uint32, method string) bool {
	return modify(&s.identityMu, func() bool { return s.oa.settle(cseq, method, false) })
}

// SetInviteOACompleted marks (or clears) that the current INVITE
// transaction's offer was answered in early dialog, so the final 2xx carries
// no new offer (RFC 3261 §13.2.1). Reset at the start of each INVITE.
func (s *State) SetInviteOACompleted(v bool) {
	update(&s.identityMu, func() { s.oa.inviteOACompleted = v })
}

// InviteOACompleted reports whether the current INVITE transaction's offer
// was answered in early dialog.
func (s *State) InviteOACompleted() bool {
	return read(&s.identityMu, func() bool { return s.oa.inviteOACompleted })
}

// SetDelayedOfferOut records that the outbound INVITE deliberately carried
// no description (`@sdp.mode delayed`), so the peer's offer arrives in a
// response and the answer rides the ACK. Reset at the start of each INVITE.
// The ACK answer gates on this rather than on OfferState alone: OfferState
// reaches OfferRemote without a delayed offer when an INVITE body holds
// other than exactly one SDP part, and those calls keep a bodyless ACK.
func (s *State) SetDelayedOfferOut(v bool) {
	update(&s.identityMu, func() { s.oa.delayedOfferOut = v })
}

// DelayedOfferOut reports whether the current INVITE withheld its offer.
func (s *State) DelayedOfferOut() bool {
	return read(&s.identityMu, func() bool { return s.oa.delayedOfferOut })
}

// SetOfferIn2xx records that the 2xx to INVITE cseq carried an offer its ACK
// owes the answer to; TakeOfferIn2xx clears it.
func (s *State) SetOfferIn2xx(cseq uint32) { update(&s.identityMu, func() { s.oa.offerIn2xx = cseq }) }

// OfferIn2xx reports whether the open offer is the one the 2xx to INVITE
// cseq carried, without clearing the record.
func (s *State) OfferIn2xx(cseq uint32) bool {
	return read(&s.identityMu, func() bool { return cseq != 0 && s.oa.offerIn2xx == cseq })
}

// TakeOfferIn2xx reports whether the open offer is the one the 2xx to INVITE
// cseq carried, and clears the record: the ACK for cseq settles it.
func (s *State) TakeOfferIn2xx(cseq uint32) bool {
	return modify(&s.identityMu, func() bool { return s.oa.takeOfferIn2xx(cseq) })
}

// NextOutboundRSeq returns the next RSeq for an outbound reliable 1xx (RFC
// 3262 §7.1): seed() on the first call, then one more each time.
func (s *State) NextOutboundRSeq(seed func() uint32) uint32 {
	return modify(&s.identityMu, func() uint32 {
		if s.outboundRSeq == 0 {
			s.outboundRSeq = seed()
		} else {
			s.outboundRSeq++
		}
		return s.outboundRSeq
	})
}

// LastSentRSeq returns the most recent outbound RSeq, 0 if none.
func (s *State) LastSentRSeq() uint32 {
	return read(&s.identityMu, func() uint32 { return s.outboundRSeq })
}

// RecordSentReliableProvisional captures the RSeq and the CSeq and method of
// the request a reliable 1xx answered, so an inbound PRACK is validated
// against the full RAck triplet (RFC 3262 §7.2).
func (s *State) RecordSentReliableProvisional(rseq, cseq uint32, method string) {
	update(&s.identityMu, func() {
		s.outboundRSeq, s.lastSentRSeqCSeq, s.lastSentRSeqMethod = rseq, cseq, method
	})
}

// LastSentReliableProvisional returns the triplet of the most recent
// reliable 1xx sent; a zero rseq means none.
func (s *State) LastSentReliableProvisional() (rseq, cseq uint32, method string) {
	s.identityMu.RLock()
	defer s.identityMu.RUnlock()
	return s.outboundRSeq, s.lastSentRSeqCSeq, s.lastSentRSeqMethod
}

// SetLastReceivedRSeq captures the RSeq, request CSeq and method of an
// inbound reliable 1xx, for the PRACK's RAck (RFC 3262 §7.2).
func (s *State) SetLastReceivedRSeq(rseq, cseq uint32, method string) {
	update(&s.identityMu, func() {
		s.lastReceivedRSeq, s.lastReceivedRSeqCSeq, s.lastReceivedRSeqMethod = rseq, cseq, method
	})
}

// LastReceivedRSeq returns the triplet of the most recent inbound reliable
// 1xx; zero values mean none.
func (s *State) LastReceivedRSeq() (rseq, cseq uint32, method string) {
	s.identityMu.RLock()
	defer s.identityMu.RUnlock()
	return s.lastReceivedRSeq, s.lastReceivedRSeqCSeq, s.lastReceivedRSeqMethod
}

// EnsureLocalTag returns the dialog's local tag, minting one with gen when
// it is empty, so every response to one INVITE shares a To-tag (RFC 3261
// §8.2.6.2).
func (s *State) EnsureLocalTag(gen func() string) string {
	return modify(&s.identityMu, func() string {
		if s.localTag == "" {
			s.localTag = gen()
		}
		return s.localTag
	})
}

// Challenge is a 401 or 407 the peer sent for a request on this dialog,
// held until the next request for that method answers it (RFC 3261 §22).
type Challenge struct {
	Proxy bool   // 407 with Proxy-Authenticate, else 401 with WWW-Authenticate
	Value string // the *-Authenticate header value
}

// SetChallenge records the peer's latest challenge for method, replacing
// any earlier one for the same method.
func (s *State) SetChallenge(method string, proxy bool, value string) {
	update(&s.identityMu, func() {
		if s.challenges == nil {
			s.challenges = make(map[string]Challenge)
		}
		s.challenges[method] = Challenge{Proxy: proxy, Value: value}
	})
}

// TakeChallenge returns and clears the pending challenge for method.
func (s *State) TakeChallenge(method string) (Challenge, bool) {
	s.identityMu.Lock()
	defer s.identityMu.Unlock()
	ch, ok := s.challenges[method]
	if ok {
		delete(s.challenges, method)
	}
	return ch, ok
}

// ResetChallenged drops what a challenged initial INVITE left behind: the
// early-dialog identity a tagged provisional captured (remote tag, remote
// target, route set) and the first-provisional marker. Without this the
// credentialed retry would build as an in-dialog request. Phase is handled
// by EventChallenged; Call-ID, local tag and CSeq stay.
func (s *State) ResetChallenged() {
	update(&s.identityMu, func() {
		s.earlyDialog = false
		s.remoteTag = ""
		s.remoteURI = ""
		s.routeSet = nil
	})
	update(&s.phaseMu, func() { s.firstProvisional = false })
}

// AnswerNonce records that credentials were computed for nonce and reports
// whether this is the first time, so one challenge is answered once. Keyed
// per method: the same nonce on a REGISTER and an INVITE challenge is two
// challenges.
func (s *State) AnswerNonce(nonce string) bool {
	return modify(&s.identityMu, func() bool {
		if s.answeredNonces == nil {
			s.answeredNonces = make(map[string]bool)
		}
		if s.answeredNonces[nonce] {
			return false
		}
		s.answeredNonces[nonce] = true
		return true
	})
}

// SetLocalTag overrides the local tag (the fork emit path stamps the
// per-branch tag).
func (s *State) SetLocalTag(tag string) { update(&s.identityMu, func() { s.localTag = tag }) }

// SetPeerName records the dialog peer's participant name; the first
// observation stays.
func (s *State) SetPeerName(name string) {
	update(&s.identityMu, func() {
		if s.peerName == "" {
			s.peerName = name
		}
	})
}

// SetLocalFrom records the From sent on the dialog-creating request,
// replacing any earlier one (a redial on the same dialog name).
func (s *State) SetLocalFrom(f FromIdentity) { update(&s.identityMu, func() { s.localFrom = f }) }

// SetRemoteParty records the dialog's remote URI.
func (s *State) SetRemoteParty(f FromIdentity) { update(&s.identityMu, func() { s.remoteParty = f }) }

// NextCSeq returns the current CSeq and increments the counter.
func (s *State) NextCSeq() uint32 {
	return modify(&s.identityMu, func() uint32 {
		v := s.cseq
		s.cseq++
		return v
	})
}

// SetLastInviteCSeq stores the CSeq of the most recent INVITE so a later ACK
// can mirror it.
func (s *State) SetLastInviteCSeq(v uint32) { update(&s.identityMu, func() { s.lastInviteCSeq = v }) }

// setCallID sets the dialog's Call-ID, overwriting an existing one. Test
// seam for Manager.ByMessage.
func (s *State) setCallID(callID string) { update(&s.identityMu, func() { s.callID = callID }) }

// setRemoteTag sets the dialog's remote tag.
func (s *State) setRemoteTag(tag string) { update(&s.identityMu, func() { s.remoteTag = tag }) }

// NewState returns a State initialized for a fresh SIP dialog. Every new
// dialog — whether the implicit "default" created at endpoint Start or one
// created from a `%% @dialog name` annotation — needs a Call-ID and CSeq
// counter from the moment it exists. Without this, a sender that switches
// to a fresh named dialog before establishment would send INVITE/REGISTER
// with empty Call-ID and CSeq=0, which proxies reject and which corrupts
// subsequent in-dialog request construction.
func NewState(name string) *State {
	return &State{
		Name:         name,
		phase:        PhaseInit,
		phaseHistory: []Phase{PhaseInit},
		callID:       uuid.New().String(),
		cseq:         1,
		phaseChanged: make(chan struct{}),
	}
}

// WaitForPhase blocks until the dialog reaches `want` or the context
// is cancelled. Returns nil on success, ctx.Err() on cancellation.
// Safe to call concurrently against goroutines running Transition.
//
// Implementation: snapshot the current phase + a closed-on-change
// channel under the read lock, return immediately on match,
// otherwise wait for the channel signal and retry. The channel is
// recreated by Transition under the write lock, so every transition
// wakes all waiters atomically with the phase update.
func (s *State) WaitForPhase(ctx context.Context, want Phase) error {
	for {
		s.phaseMu.RLock()
		if s.phase == want {
			s.phaseMu.RUnlock()
			return nil
		}
		ch := s.phaseChanged
		s.phaseMu.RUnlock()

		select {
		case <-ch:
			// Phase changed; loop to re-check.
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// WaitForCondition blocks until predicate(s) returns true or ctx is
// cancelled. Returns nil on success, ctx.Err() on cancellation. The
// predicate is invoked WITHOUT holding any State lock so it may call
// any public State method (Subscriptions, CurrentPhase, etc.) without
// risking re-entrant lock acquisition.
//
// Double-checked against the phaseChanged channel snapshot to close
// the window where a change lands between the predicate's first
// evaluation and the channel grab — without that, a state change
// could be missed and the call would block until ctx expires.
func (s *State) WaitForCondition(ctx context.Context, predicate func() bool) error {
	for {
		if predicate() {
			return nil
		}
		s.phaseMu.RLock()
		ch := s.phaseChanged
		s.phaseMu.RUnlock()
		if predicate() {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

var transitions = map[Phase]map[Event]Phase{
	PhaseInit: {
		EventInviteSent:     PhaseDialing, // UAC: we initiated
		EventInviteReceived: PhaseRinging, // UAS: we accepted an incoming INVITE
	},
	PhaseDialing: {
		EventProvisional:      PhaseEarly, // coarse fallback (181/182/189 + tests)
		EventTryingReceived:   PhaseTrying,
		EventRingingReceived:  PhaseRinging,
		EventEarlyMedia:       PhaseEarly,
		EventAnswered:         PhaseAnswering,
		EventCancelled:        PhaseCancelling,
		EventErrorResponse:    PhaseTerminated,
		EventChallenged:       PhaseInit,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseTrying: {
		EventRingingReceived:  PhaseRinging,
		EventEarlyMedia:       PhaseEarly,
		EventAnswered:         PhaseAnswering,
		EventCancelled:        PhaseCancelling,
		EventErrorResponse:    PhaseTerminated,
		EventChallenged:       PhaseInit,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseRinging: {
		// UAC-side (Role=UAC, 180 received)
		EventEarlyMedia: PhaseEarly,
		EventAnswered:   PhaseAnswering,
		EventCancelled:  PhaseCancelling,
		// UAS-side (Role=UAS, pre-answer)
		EventAnswerSent:       PhaseAnswering,
		EventCancelReceived:   PhaseCancelling,
		EventErrorResponse:    PhaseTerminated,
		EventChallenged:       PhaseInit,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseEarly: {
		EventAnswered:         PhaseAnswering,
		EventCancelled:        PhaseCancelling,
		EventErrorResponse:    PhaseTerminated,
		EventChallenged:       PhaseInit,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseAnswering: {
		EventAckSent:          PhaseAnswered, // UAC sent ACK for 2xx
		EventAckReceived:      PhaseAnswered, // UAS got ACK for 2xx
		EventTransportFailure: PhaseTerminated,
	},
	PhaseAnswered: {
		EventReInviteSent:     PhaseUpdating,
		EventReInviteReceived: PhaseUpdating,
		EventBye:              PhaseEnding,
		EventByeReceived:      PhaseEnding,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseUpdating: {
		EventResumed:          PhaseAnswered,
		EventHeld:             PhaseHeld,
		EventReInviteRejected: PhaseAnswered, // default target; Transition() uses preUpdatePhase
		EventTransportFailure: PhaseTerminated,
	},
	PhaseHeld: {
		EventReInviteSent:     PhaseUpdating,
		EventReInviteReceived: PhaseUpdating,
		EventBye:              PhaseEnding,
		EventByeReceived:      PhaseEnding,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseCancelling: {
		// Resolve the CANCEL/200 race (RFC 3261 §15.1.2).
		EventCancelConfirmed:  PhaseCancelled,  // 487 observed — cancel won
		EventAnswered:         PhaseAnswering,  // UAC: late 2xx beat the CANCEL
		EventAnswerSent:       PhaseAnswering,  // UAS: 2xx already committed before CANCEL arrived
		EventErrorResponse:    PhaseTerminated, // non-487 error
		EventTransportFailure: PhaseTerminated,
		// Late provisional responses (100/180/183) in Cancelling are
		// intentionally NOT listed — transitionOn swallows the
		// "no such transition" error so they are silent no-ops.
	},
	PhaseEnding: {
		EventByeOK:            PhaseTerminated, // UAC sent BYE, got 2xx
		EventByeOKSent:        PhaseTerminated, // UAS received BYE, sent 2xx
		EventTransportFailure: PhaseTerminated,
	},
	// PhaseCancelled and PhaseTerminated are TERMINAL — no outgoing
	// transitions. A transport failure on an already-terminal phase
	// is a silent no-op via transitionOn (same swallow behavior as
	// any other invalid transition).
}

// Transition advances the dialog FSM on the given event. Synchronized
// under phaseMu — also updates Role on Init exit and updatingDirection
// on Updating enter/exit.
func (s *State) Transition(event Event) error {
	return s.transition(event, 0)
}

// EnterUpdate fires EventReInviteSent or EventReInviteReceived for the
// re-INVITE with this CSeq, which then owns PhaseUpdating. A lower CSeq in
// the same direction takes ownership: handlers can run in either order.
func (s *State) EnterUpdate(event Event, cseq uint32) error {
	return s.transition(event, cseq)
}

// OwnsUpdate reports whether the re-INVITE with this CSeq (RoleUAC sent,
// RoleUAS received) owns PhaseUpdating: only its final resolves it (RFC
// 3261 §14.2). An update entered without a CSeq matches any.
func (s *State) OwnsUpdate(dir Role, cseq uint32) bool {
	if s == nil {
		return false
	}
	s.phaseMu.RLock()
	defer s.phaseMu.RUnlock()
	return s.phase == PhaseUpdating && s.updatingDirection == dir &&
		(s.updatingCSeq == 0 || s.updatingCSeq == cseq)
}

// UpdateOwner returns the direction and CSeq of the re-INVITE that owns
// the open PhaseUpdating: RoleNone outside it, CSeq 0 when unknown.
func (s *State) UpdateOwner() (Role, uint32) {
	s.phaseMu.RLock()
	defer s.phaseMu.RUnlock()
	if s.phase != PhaseUpdating {
		return RoleNone, 0
	}
	return s.updatingDirection, s.updatingCSeq
}

func (s *State) transition(event Event, cseq uint32) error {
	s.phaseMu.Lock()
	defer s.phaseMu.Unlock()

	// An earlier re-INVITE arriving after a later one opened the update
	// takes ownership, under the same lock as the opening transition.
	if cseq != 0 && s.phase == PhaseUpdating && s.updatingCSeq != 0 && cseq < s.updatingCSeq &&
		((event == EventReInviteReceived && s.updatingDirection == RoleUAS) ||
			(event == EventReInviteSent && s.updatingDirection == RoleUAC)) {
		s.updatingCSeq = cseq
		return nil
	}

	phaseMap, ok := transitions[s.phase]
	if !ok {
		return fmt.Errorf("dialog %q: invalid transition from %s on %s", s.Name, s.phase, event)
	}
	next, ok := phaseMap[event]
	if !ok {
		return fmt.Errorf("dialog %q: invalid transition from %s on %s", s.Name, s.phase, event)
	}

	// Record the event in the dialog event log alongside the phase
	// it triggered. The log surface (EventHistory) is what
	// @assert.events.contains reads against.
	s.appendEventLocked(event)

	// Any provisional-received event marks the first 1xx
	// (TryingReceived, RingingReceived, EarlyMedia, the coarse
	// Provisional). The UAS side marks it on sending one
	// (SetFirstProvisional).
	switch event {
	case EventTryingReceived, EventRingingReceived, EventEarlyMedia, EventProvisional:
		s.firstProvisional = true
	}

	// Track which side initiated the current re-INVITE so the reject
	// gate can distinguish "rejecting the inbound that put me in
	// Updating" from "rejecting a crossing inbound while my own
	// outbound is in flight" (RFC 3261 §14.2 glare).
	if event == EventReInviteSent {
		s.preUpdatePhase = s.phase
		s.updatingDirection = RoleUAC
		s.updatingCSeq = cseq
	}
	if event == EventReInviteReceived {
		s.preUpdatePhase = s.phase
		s.updatingDirection = RoleUAS
		s.updatingCSeq = cseq
	}

	if event == EventReInviteRejected && s.preUpdatePhase != "" {
		s.phase = s.preUpdatePhase
		s.phaseHistory = append(s.phaseHistory, s.preUpdatePhase)
		s.preUpdatePhase = ""
		// Cleared on the early-return path too.
		s.updatingDirection = RoleNone
		s.updatingCSeq = 0
		s.signalPhaseChange()
		return nil
	}

	// Role is dialog-lifetime identity. Set on first transition
	// out of Init; never overwritten thereafter.
	if s.phase == PhaseInit && s.role == RoleNone {
		switch event {
		case EventInviteSent:
			s.role = RoleUAC
		case EventInviteReceived:
			s.role = RoleUAS
		}
	}

	s.phase = next
	s.phaseHistory = append(s.phaseHistory, next)

	// Clear updatingDirection whenever we leave Updating (any path
	// other than the rejected early-return above).
	if s.phase != PhaseUpdating {
		s.updatingDirection = RoleNone
		s.updatingCSeq = 0
	}

	// Signal any WaitForPhase callers and re-arm the channel for
	// the next transition. Done under the write lock so callers
	// observe a consistent (channel, phase) pair.
	s.signalPhaseChange()
	return nil
}

// signalPhaseChange must be called with phaseMu held in write mode.
// Closes the current phaseChanged channel (waking all WaitForPhase /
// WaitForCondition callers) and replaces it with a fresh channel for
// subsequent state changes. Despite the name, this is the
// "state-changed" signal for the whole State: phase transitions,
// subscription create / state / last-NOTIFY-status updates, and
// LogEvent calls all fire it.
func (s *State) signalPhaseChange() {
	if s.phaseChanged != nil {
		close(s.phaseChanged)
	}
	s.phaseChanged = make(chan struct{})
}

// FireProvisional dispatches a wire-observed 1xx response to the
// specific event for its status code, then calls Transition. Used by
// endpoint code (which has the status code on hand) in preference to
// the coarse EventProvisional. Returns whatever Transition returns;
// callers typically swallow the error since invalid 1xx transitions
// from terminal phases are expected and harmless.
//
// 181/182/189 and unrecognized 1xx fall back to EventEarlyMedia
// (coarse PhaseEarly). This matches the v6 design and existing
// helper conventions; certification scenarios that need finer
// granularity can extend this dispatch later.
func FireProvisional(s *State, statusCode int) error {
	switch statusCode {
	case 100:
		return s.Transition(EventTryingReceived)
	case 180:
		return s.Transition(EventRingingReceived)
	case 183:
		return s.Transition(EventEarlyMedia)
	default:
		return s.Transition(EventEarlyMedia)
	}
}
