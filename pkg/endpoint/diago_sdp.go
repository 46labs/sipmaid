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
func SDPRoleFor(dir Direction, method string, statusCode int, offer dialog.OfferState) SDPRole {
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
			return inviteOrPrackResponseRole(dir, offer)
		case statusCode >= 100 && statusCode < 200:
			// Reliable 18x carries the same SDP role table as 2xx.
			// Non-reliable 18x callers won't attach a body; this is
			// the table for "if a body is here, what is it?"
			return inviteOrPrackResponseRole(dir, offer)
		default:
			// 3xx-6xx final on INVITE — no SDP role.
			return SDPRoleNone
		}
	case "PRACK":
		if !isResponse {
			// PRACK request — usually answers a reliable 18x offer
			// inbound (offer=Local for the answering side). Rarely
			// opens its own offer/answer cycle when offer=None.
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
			// UPDATE request.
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
