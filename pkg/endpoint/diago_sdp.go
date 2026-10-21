package endpoint

import (
	"strings"

	"github.com/46labs/sipmaid/pkg/dialog"
)

// The SDP offer/answer state machine (RFC 3264, 3262, 3311, 5589), a pure
// decision function so its table is tested without the wire.

// Direction is the message direction relative to THIS endpoint.
type Direction int

const (
	// DirectionOutbound — we are sending the message on the wire.
	DirectionOutbound Direction = iota
	// DirectionInbound — we received the message from the peer.
	DirectionInbound
)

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
// SIP method, response status (0 for requests), the dialog's current
// OfferState and whether the INVITE's offer/answer cycle has already
// closed. Pure function; no side effects.
//
// The offer state is read from this endpoint's side, so an Answer goes out
// when we owe it (offer=Remote) and comes in when the peer does
// (offer=Local):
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
// With inviteOAClosed (dialog.State.InviteOACompleted), the OfferNone column
// of INVITE 2xx and reliable 18x reads None, not Offer: once an early O/A
// cycle closed, the final 2xx gets no generated body (RFC 3261 §13.2.1); an
// explicit one still goes out and is logged as a violation.
//
// The table says what a body means if present; AutoAttachLocalSDP decides
// whether one goes out. A PRACK or UPDATE body at OfferNone is a new offer
// (RFC 3262 §5, RFC 3311 §5).
func SDPRoleFor(dir Direction, method string, statusCode int, offer dialog.OfferState, inviteOAClosed bool) SDPRole {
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
			// At OfferNone a 2xx is a delayed offer only while the
			// early O/A cycle is open; after it closed, the final 2xx
			// carries no offer (RFC 3261 §13.2.1).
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
			// RFC 3262 §5: a PRACK can open its own O/A cycle at
			// OfferNone, so a body there is an Offer the receiver must
			// recognize. A PRACK attaches none on its own
			// (AutoAttachLocalSDP).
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
			// RFC 3311 §5: an UPDATE may carry an offer or no body. As
			// for PRACK, a body at OfferNone is an Offer, and an
			// UPDATE attaches none on its own.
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
// already closed. SDPRoleFor collapses this case to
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

// AutoAttachLocalSDP reports whether an outbound request of this method and
// role carries the local SDP when the scenario supplied no body. SDPRoleFor
// says what a body means; this decides whether one goes out:
//
//   - INVITE: on Offer or Answer.
//   - ACK: on Answer, the delayed-offer flow (RFC 3261 §13.2.1). The caller
//     also requires dialog.State.DelayedOfferOut: an outbound ACK
//     classifies as Answer whenever the dialog sits at OfferRemote.
//   - PRACK, UPDATE: never (RFC 3262 §3 and RFC 3311 §5 allow them
//     bodyless); a scenario's own body still classifies as Offer or
//     Answer.
//   - Anything else: never.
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
// their offer). Both other quadrants are Invalid; with no offer open the
// body is a fresh offer (delayed-offer 2xx or 18x).
func inviteOrPrackResponseRole(dir Direction, offer dialog.OfferState) SDPRole {
	return answerRole(dir, offer, SDPRoleOffer, SDPRoleInvalid)
}

// answerRole is the role of a body answering an open offer: Answer when the
// other side opened it (OfferLocal inbound, OfferRemote outbound), mismatch
// in the two other quadrants, and none with no offer open.
func answerRole(dir Direction, offer dialog.OfferState, none, mismatch SDPRole) SDPRole {
	switch offer {
	case dialog.OfferLocal:
		if dir == DirectionInbound {
			return SDPRoleAnswer
		}
		return mismatch
	case dialog.OfferRemote:
		if dir == DirectionOutbound {
			return SDPRoleAnswer
		}
		return mismatch
	}
	return none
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

// applyInboundSDPRole decides an inbound message's SDP role on the scoped
// dialog and applies it: an invalid role with a body logs
// EventSdpRoleViolation, an offer or answer with a body moves the O/A state
// (nextOfferStateAfter), and anything else changes nothing. The role is
// decided against the state before that move, so RemoteSDP gating can use
// it. The caller passes the dialog the message belongs to: originDialog for
// a request, the branch-resolved respDialog for a response, since Active()
// can be another dialog in multi-dialog or forked flows. statusCode is 0
// for requests. SDPRoleNone when ds is nil or the body is empty.
func applyInboundSDPRole(ds *dialog.State, dir Direction, method string, statusCode int, body []byte) SDPRole {
	if ds == nil || len(body) == 0 {
		return SDPRoleNone
	}
	offer := ds.OfferState()
	closed := ds.InviteOACompleted()
	role := SDPRoleFor(dir, method, statusCode, offer, closed)
	// SDP on an INVITE 2xx or reliable 18x after the early O/A cycle
	// closed violates RFC 3261 §13.2.1: SDPRoleFor says None, for
	// attaching, but a body there is Invalid.
	if role == SDPRoleNone && bodyForbidden(method, statusCode, offer, closed) {
		role = SDPRoleInvalid
	}
	switch role {
	case SDPRoleInvalid:
		ds.LogEvent(dialog.EventSdpRoleViolation)
	case SDPRoleOffer, SDPRoleAnswer:
		ds.SetOfferState(nextOfferStateAfter(offer, role, dir))
		// An answer closing the cycle early (in a 1xx, a PRACK or an
		// UPDATE) latches inviteOACompleted, so the INVITE's next 2xx
		// or reliable 18x at OfferNone is no fresh offer.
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
	return answerRole(dir, offer, SDPRoleNone, SDPRoleNone)
}
