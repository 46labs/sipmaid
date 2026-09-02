package endpoint

import (
	"strings"

	"github.com/46labs/sipmaid/pkg/dialog"
)

// Cluster 2 F3: SDP offer/answer state machine per RFC 3264 + 5589 +
// 3262 + 3311. Implementing as a pure decision function so the table
// is unit-testable without wire setup.

// Direction is the message direction relative to THIS endpoint.
type Direction int

const (
	// DirectionOutbound — we are sending the message on the wire.
	DirectionOutbound Direction = iota
	// DirectionInbound — we received the message from the peer.
	DirectionInbound
)

// String renders the direction for logs and assertion-event matching.
func (d Direction) String() string {
	switch d {
	case DirectionOutbound:
		return "out"
	case DirectionInbound:
		return "in"
	default:
		return "unknown"
	}
}

// SDPRole describes the role of an SDP body attached to a (direction,
// method, statusCode, offerState) tuple. The runner consults this on
// every SDP-attach decision.
type SDPRole int

const (
	// SDPRoleNone — no SDP body expected or required. Bodyless
	// messages are wire-legal; an SDP attach here is a no-op warning.
	SDPRoleNone SDPRole = iota
	// SDPRoleOffer — body is a fresh offer. Sender transitions to
	// OfferLocal; receiver transitions to OfferRemote.
	SDPRoleOffer
	// SDPRoleAnswer — body answers the outstanding offer. Both
	// directions transition back to OfferNone on successful exchange.
	SDPRoleAnswer
	// SDPRoleInvalid — attaching an SDP body to this message in this
	// offer state is forbidden by RFC 3264 offer/answer rules. The
	// runner fails outbound steps that attempt it; inbound bodies
	// in this state fire EventSdpRoleViolation.
	//
	// Invalid is NOT a statement about the message itself — a no-body
	// UPDATE while OfferLocal is still a legal SIP request. Invalid
	// only forbids the SDP body.
	SDPRoleInvalid
)

// String renders the role for logs and event-history events.
func (r SDPRole) String() string {
	switch r {
	case SDPRoleNone:
		return "none"
	case SDPRoleOffer:
		return "offer"
	case SDPRoleAnswer:
		return "answer"
	case SDPRoleInvalid:
		return "invalid"
	default:
		return "unknown"
	}
}

// SDPRoleFor decides the SDP role for a message given its direction,
// SIP method, response status (0 for requests), and the dialog's
// current OfferState. Pure function; no side effects.
//
// Decision table (asymmetric — direction matters per cluster-2 v8
// codex review v4): offer state is read from THIS endpoint's
// perspective, so "Answer" goes outbound when WE owe the answer
// (offer=Remote) and inbound when the PEER owes us (offer=Local).
//
//	| Wire shape       | None (out/in) | Local (out/in)        | Remote (out/in)        |
//	|------------------|---------------|-----------------------|------------------------|
//	| INVITE request   | Offer / Offer | Invalid / Invalid     | Invalid / Invalid      |
//	| INVITE 2xx       | Offer / Offer | Invalid / Answer      | Answer / Invalid       |
//	| Reliable 18x     | Offer / Offer | Invalid / Answer      | Answer / Invalid       |
//	| ACK              | None  / None  | None    / Answer      | Answer  / None         |
//	| PRACK request    | Offer / Offer | None    / Answer      | Answer  / None         |
//	| PRACK 2xx        | None  / None  | None    / Answer      | Answer  / None         |
//	| UPDATE request   | Offer / Offer | Invalid / Invalid     | Invalid / Invalid      |
//	| UPDATE 2xx       | None  / None  | None    / Answer      | Answer  / None         |
//	| BYE / CANCEL etc | None  / None  | None    / None        | None    / None         |
//
// "Reliable 18x" applies when the response is 100 < status < 200 and
// the request is INVITE. Plain (non-reliable) 18x without SDP returns
// SDPRoleNone — only reliable responses CAN carry an offer answer
// per RFC 3262.
//
// Note (codex v3 BLOCKER): the OfferNone column for INVITE 2xx /
// Reliable 18x flips from "Offer" (delayed-offer) to "None" once the
// current INVITE transaction's O/A cycle has already closed in early
// dialog. SDPRoleForWithFlags(..., inviteOAClosed=true) carries that
// flag; the wire code consults it via dialog.State.InviteOACompleted().
//
// Note (codex v4 BLOCKER): the table classifies the role of a body
// IF ONE IS PRESENT. The decision to ATTACH a body is separate (see
// AutoAttachLocalSDP) — only INVITE auto-attaches LocalSDP; PRACK /
// UPDATE rely on explicit StructuredBody opt-in for the rare
// O/A-opening path. PRACK/UPDATE request with OfferNone returns
// Offer in the table because, if a body IS present, that body IS
// the new offer per RFC 3262 §5 / RFC 3311 §5.
func SDPRoleFor(dir Direction, method string, statusCode int, offer dialog.OfferState) SDPRole {
	return SDPRoleForWithFlags(dir, method, statusCode, offer, false)
}

// SDPRoleForWithFlags extends SDPRoleFor with an inviteOAClosed flag:
// when true, INVITE 2xx and Reliable 18x with OfferNone return
// SDPRoleNone instead of the (rare) delayed-offer SDPRoleOffer path.
// Codex v3 BLOCKER: after an early O/A cycle closes (e.g., reliable
// 18x answer to the INVITE offer), the final 200 OK to the original
// INVITE must be bodyless per RFC 3261 §13.2.1.
func SDPRoleForWithFlags(dir Direction, method string, statusCode int, offer dialog.OfferState, inviteOAClosed bool) SDPRole {
	method = strings.ToUpper(method)
	isResponse := statusCode > 0

	// Bodyless / SDP-irrelevant methods always return None.
	switch method {
	case "BYE", "CANCEL", "OPTIONS", "REGISTER", "MESSAGE", "INFO", "REFER", "NOTIFY", "SUBSCRIBE":
		return SDPRoleNone
	}

	// ACK is special: it carries the answer when the 2xx-to-INVITE
	// was a delayed offer (rare). Otherwise no body.
	if method == "ACK" {
		switch offer {
		case dialog.OfferNone:
			return SDPRoleNone
		case dialog.OfferLocal:
			// We have an outstanding offer; the ACK answers it
			// inbound (UAS received delayed-offer 2xx and acks with
			// answer? No — UAC originates ACK. UAC OfferLocal means
			// UAC sent offer, the ACK from UAC has no body. UAS
			// observing offer=Local? Not possible — UAS gets offer
			// from UAC's INVITE, so UAS sees offer=Remote.).
			//
			// Practically: OfferLocal at ACK time means we (the
			// answerer) await... this row reads on RECEIVE only.
			if dir == DirectionInbound {
				return SDPRoleAnswer
			}
			return SDPRoleNone
		case dialog.OfferRemote:
			// Peer owes us answer. UAC ACK-ing a delayed-offer 2xx
			// carries the answer outbound.
			if dir == DirectionOutbound {
				return SDPRoleAnswer
			}
			return SDPRoleNone
		}
	}

	// Requests (INVITE, PRACK, UPDATE) and responses.
	switch method {
	case "INVITE":
		if !isResponse {
			// INVITE request.
			switch offer {
			case dialog.OfferNone:
				return SDPRoleOffer
			default:
				return SDPRoleInvalid
			}
		}
		// INVITE response.
		switch {
		case statusCode >= 200 && statusCode < 300:
			// Codex v3 BLOCKER: 200-INVITE with OfferNone is a
			// delayed-offer 2xx ONLY when the early O/A cycle has
			// not already closed. Once closed (inviteOAClosed=true),
			// the final 200 MUST NOT carry a fresh offer per RFC
			// 3261 §13.2.1.
			if offer == dialog.OfferNone && inviteOAClosed {
				return SDPRoleNone
			}
			return inviteOrPrackResponseRole(dir, offer)
		case statusCode >= 100 && statusCode < 200:
			// Reliable 18x mirrors the 2xx semantics: delayed-offer
			// 18x only when the cycle isn't already closed.
			if offer == dialog.OfferNone && inviteOAClosed {
				return SDPRoleNone
			}
			return inviteOrPrackResponseRole(dir, offer)
		default:
			// 3xx-6xx final on INVITE — no SDP role.
			return SDPRoleNone
		}
	case "PRACK":
		if !isResponse {
			// PRACK request. RFC 3262 §5: PRACK CAN open its own
			// O/A cycle when offer=None (rare in practice). The
			// table classifies a body-IF-present as Offer; the
			// auto-attach decision is made separately in sendRequest
			// (PRACK does NOT auto-attach LocalSDP — canonical PRACK
			// is bodyless). Explicit StructuredBody opt-in is
			// honored via the role classification here (codex v4
			// BLOCKER fix: don't return None unconditionally; that
			// breaks the receiver's role recognition of the
			// explicit-offer path).
			switch offer {
			case dialog.OfferNone:
				return SDPRoleOffer
			default:
				return prackRequestRole(dir, offer)
			}
		}
		// PRACK 200.
		switch offer {
		case dialog.OfferNone:
			return SDPRoleNone
		default:
			return prackRequestRole(dir, offer)
		}
	case "UPDATE":
		if !isResponse {
			// UPDATE request. RFC 3311 §5: UPDATE MAY carry an
			// offer; it MAY also be bodyless. Same shape as PRACK
			// (codex v4 BLOCKER fix): table classifies the
			// body-IF-present as Offer for offer=None, and the
			// auto-attach decision is separate (UPDATE does NOT
			// auto-attach LocalSDP; explicit StructuredBody opts
			// in).
			switch offer {
			case dialog.OfferNone:
				return SDPRoleOffer
			default:
				return SDPRoleInvalid
			}
		}
		// UPDATE 200.
		switch offer {
		case dialog.OfferNone:
			return SDPRoleNone
		default:
			return prackRequestRole(dir, offer)
		}
	}
	return SDPRoleNone
}

// bodyForbidden reports whether attaching an SDP body to an INVITE
// 2xx / reliable 18x is forbidden by RFC 3261 §13.2.1
// because the current INVITE transaction's early O/A cycle has
// already closed. SDPRoleForWithFlags collapses this case to
// SDPRoleNone (the dial-tone "no body expected" semantics) for
// callers that only care about whether to auto-attach; this helper
// captures the stricter "if a body IS present it's illegal" sense
// used to fire EventSdpRoleViolation on receive and to warn on
// outbound explicit-body attaches.
func bodyForbidden(method string, statusCode int, offer dialog.OfferState, inviteOAClosed bool) bool {
	if !inviteOAClosed || offer != dialog.OfferNone {
		return false
	}
	if !strings.EqualFold(method, "INVITE") {
		return false
	}
	if statusCode >= 200 && statusCode < 300 {
		return true
	}
	if statusCode > 100 && statusCode < 200 {
		return true
	}
	return false
}

// AutoAttachLocalSDP reports whether sendRequest should auto-attach
// the local SDP body for an outbound request of the given method +
// role. The body-application decision is decoupled from the role
// classification (codex v4 BLOCKER): SDPRoleFor decides what a body
// MEANS if present; AutoAttachLocalSDP decides whether to ATTACH one
// when the scenario hasn't supplied an explicit StructuredBody.
//
//   - INVITE: auto-attaches on Offer or Answer (canonical INVITE
//     carries SDP).
//   - ACK: auto-attaches on Answer only — the delayed-offer flow of
//     RFC 3261 §13.2.1 (offer in the 2xx, answer in the ACK). The
//     CALLER additionally requires dialog.State.DelayedOfferOut: an
//     outbound ACK classifies as Answer whenever the dialog sits at
//     OfferRemote, which is reachable without any delayed offer having
//     been sent. See the gate in sendRequest.
//   - PRACK/UPDATE: never auto-attaches. Canonical PRACK is bodyless
//     (RFC 3262 §3 — PRACK exists to acknowledge a reliable 18x);
//     canonical UPDATE can be bodyless (session-timer refresh, RFC
//     3311 §5). When the rare "PRACK/UPDATE opens own O/A cycle"
//     path is needed, the scenario opts in via @body /
//     StructuredBody — the role classification still recognizes the
//     opt-in body as Offer/Answer, so the OfferState machine rolls
//     forward correctly.
//   - All other methods: never auto-attach.
func AutoAttachLocalSDP(method string, role SDPRole) bool {
	if role != SDPRoleOffer && role != SDPRoleAnswer {
		return false
	}
	if strings.EqualFold(method, "ACK") {
		return role == SDPRoleAnswer
	}
	return strings.EqualFold(method, "INVITE")
}

// inviteOrPrackResponseRole encodes the asymmetric Answer rows for
// INVITE 2xx / Reliable 18x. OfferLocal + inbound = Answer (peer
// answers our offer). OfferRemote + outbound = Answer (we answer
// their offer). Both other quadrants are Invalid.
func inviteOrPrackResponseRole(dir Direction, offer dialog.OfferState) SDPRole {
	switch offer {
	case dialog.OfferNone:
		// Delayed-offer 2xx or 18x — body is a fresh offer.
		return SDPRoleOffer
	case dialog.OfferLocal:
		if dir == DirectionInbound {
			return SDPRoleAnswer
		}
		return SDPRoleInvalid
	case dialog.OfferRemote:
		if dir == DirectionOutbound {
			return SDPRoleAnswer
		}
		return SDPRoleInvalid
	}
	return SDPRoleNone
}

// nextOfferStateAfter returns the OfferState the dialog should be in
// AFTER a message with the given SDPRole was processed (sent or
// received). Pure function; used by the wire path to roll the
// offer/answer cycle forward.
//
//	role=Offer  + outbound → OfferLocal  (we sent offer)
//	role=Offer  + inbound  → OfferRemote (peer sent us offer)
//	role=Answer + any dir  → OfferNone   (offer/answer cycle closed)
//	role=None / Invalid    → unchanged
//
// Rejected transactions (4xx-6xx) restore the pre-transaction state;
// that rollback is handled by the caller, not this function.
func nextOfferStateAfter(current dialog.OfferState, role SDPRole, dir Direction) dialog.OfferState {
	switch role {
	case SDPRoleOffer:
		if dir == DirectionOutbound {
			return dialog.OfferLocal
		}
		return dialog.OfferRemote
	case SDPRoleAnswer:
		return dialog.OfferNone
	}
	return current
}

// applyInboundSDPRole computes the SDP role for an inbound message on
// the scoped dialog, applies the resulting side-effects, and returns
// the computed role so callers can gate body-application against it:
//
//   - Invalid + body  → fire EventSdpRoleViolation on `ds`.
//   - Offer/Answer + body → transition `ds.OfferState()` via
//     nextOfferStateAfter.
//   - None / no body  → no-op.
//
// The role is computed against the PRE-transition OfferState so
// downstream code (e.g. RemoteSDP gating) can use the returned value
// without racing the mutation. Re-reading ds.OfferState() AFTER this
// returns will reflect the post-transition value — that's not what
// body-application gates want.
//
// The caller is responsible for passing the *correctly-scoped* dialog
// (originDialog at request-receipt time for inbound requests, the
// branch-resolved respDialog from the response goroutine for inbound
// responses). matchMsg does not call this — it would only have access
// to Active(), which may not be the dialog the message belongs to in
// multi-dialog or forked flows (codex cluster-2 v2 HIGH 5).
//
// statusCode is 0 for requests; non-zero for responses. Returns
// SDPRoleNone when ds is nil or body is empty (no role decision to
// make).
func applyInboundSDPRole(ds *dialog.State, dir Direction, method string, statusCode int, body []byte) SDPRole {
	if ds == nil || len(body) == 0 {
		return SDPRoleNone
	}
	offer := ds.OfferState()
	closed := ds.InviteOACompleted()
	role := SDPRoleForWithFlags(dir, method, statusCode, offer, closed)
	// Codex v5 BLOCKER: an SDP body on an INVITE 2xx / reliable 18x
	// AFTER the early O/A cycle closed is a protocol violation per
	// RFC 3261 §13.2.1. SDPRoleForWithFlags returns None
	// for the auto-attach decision, but a body-present-when-
	// forbidden is Invalid for the violation/event-firing decision.
	if role == SDPRoleNone && bodyForbidden(method, statusCode, offer, closed) {
		role = SDPRoleInvalid
	}
	switch role {
	case SDPRoleInvalid:
		ds.LogEvent(dialog.EventSdpRoleViolation)
	case SDPRoleOffer, SDPRoleAnswer:
		ds.SetOfferState(nextOfferStateAfter(offer, role, dir))
		// Codex v3 BLOCKER: latch inviteOACompleted on Answer that
		// closes the cycle during early dialog (statusCode < 200) or
		// via PRACK/UPDATE — so the next INVITE 2xx / Reliable 18x
		// with OfferNone does not generate a fresh offer.
		if role == SDPRoleAnswer {
			ds.SetInviteOACompleted(true)
		}
	}
	return role
}

// prackRequestRole — PRACK request body, PRACK 200, UPDATE 200 share
// the same answering shape: outbound Answer when offer=Remote (we owe
// the answer), inbound Answer when offer=Local (peer owes us). The
// OfferNone column for these is handled outside this helper (request
// = Offer, response = None).
func prackRequestRole(dir Direction, offer dialog.OfferState) SDPRole {
	switch offer {
	case dialog.OfferLocal:
		if dir == DirectionInbound {
			return SDPRoleAnswer
		}
		return SDPRoleNone
	case dialog.OfferRemote:
		if dir == DirectionOutbound {
			return SDPRoleAnswer
		}
		return SDPRoleNone
	}
	return SDPRoleNone
}
