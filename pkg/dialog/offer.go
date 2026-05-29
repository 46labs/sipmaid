package dialog

// OfferState tracks the outstanding SDP offer per RFC 3264 from THIS
// endpoint's perspective. Cluster 2 F3.
//
//   OfferNone   — no offer outstanding; the next SDP-bearing message
//                 in either direction is a fresh offer.
//   OfferLocal  — we sent an offer; we await the peer's answer.
//   OfferRemote — peer sent us an offer; we owe an answer.
//
// The state machine is governed by SDPRoleFor in pkg/endpoint. The
// transitions are:
//   Outbound Offer  → OfferLocal
//   Inbound  Offer  → OfferRemote
//   Outbound Answer → OfferNone
//   Inbound  Answer → OfferNone
//   4xx-6xx final on a transaction that carried an offer
//                  → restore pre-transaction state (offer rejected).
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
