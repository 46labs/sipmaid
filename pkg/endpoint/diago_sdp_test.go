package endpoint

import (
	"testing"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/stretchr/testify/assert"
)

// Cluster 2 F3: SDPRoleFor is a pure decision table; unit-test every
// (direction, method, status, offerState) cell to lock the matrix
// against drift.

func TestSDPRoleForINVITERequest(t *testing.T) {
	// Fresh INVITE offer/answer cycle.
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionOutbound, "INVITE", 0, dialog.OfferNone))
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionInbound, "INVITE", 0, dialog.OfferNone))
	// INVITE while another offer is outstanding is Invalid both ways.
	for _, dir := range []Direction{DirectionOutbound, DirectionInbound} {
		assert.Equal(t, SDPRoleInvalid, SDPRoleFor(dir, "INVITE", 0, dialog.OfferLocal))
		assert.Equal(t, SDPRoleInvalid, SDPRoleFor(dir, "INVITE", 0, dialog.OfferRemote))
	}
}

func TestSDPRoleForINVITE2xx(t *testing.T) {
	// Delayed-offer 200 — body is a fresh offer.
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionOutbound, "INVITE", 200, dialog.OfferNone))
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionInbound, "INVITE", 200, dialog.OfferNone))
	// Standard offer/answer: we offered (Local), peer's 200 answers
	// inbound. Outbound 200 in OfferLocal is Invalid (would mean we
	// answered our own offer).
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "INVITE", 200, dialog.OfferLocal))
	assert.Equal(t, SDPRoleInvalid, SDPRoleFor(DirectionOutbound, "INVITE", 200, dialog.OfferLocal))
	// Inverse: peer offered (Remote), our 200 answers outbound.
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionOutbound, "INVITE", 200, dialog.OfferRemote))
	assert.Equal(t, SDPRoleInvalid, SDPRoleFor(DirectionInbound, "INVITE", 200, dialog.OfferRemote))
}

func TestSDPRoleForReliable18x(t *testing.T) {
	// Reliable 18x carries the same SDP role table as 2xx.
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "INVITE", 180, dialog.OfferLocal))
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionOutbound, "INVITE", 183, dialog.OfferRemote))
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionOutbound, "INVITE", 183, dialog.OfferNone))
}

func TestSDPRoleForINVITEFinalError(t *testing.T) {
	// 3xx-6xx — no SDP role.
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionInbound, "INVITE", 486, dialog.OfferLocal))
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionOutbound, "INVITE", 488, dialog.OfferRemote))
}

func TestSDPRoleForACK(t *testing.T) {
	// ACK without an outstanding offer carries no body.
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionOutbound, "ACK", 0, dialog.OfferNone))
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionInbound, "ACK", 0, dialog.OfferNone))
	// Delayed-offer 2xx → UAC ACK carries the answer outbound.
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionOutbound, "ACK", 0, dialog.OfferRemote))
	// Same path observed inbound on UAS — UAS sees inbound ACK
	// carrying answer when UAS sent delayed-offer 2xx.
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "ACK", 0, dialog.OfferLocal))
}

func TestSDPRoleForPRACK(t *testing.T) {
	// PRACK request answers a reliable 18x offer (the most common
	// shape).
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "PRACK", 0, dialog.OfferLocal))
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionOutbound, "PRACK", 0, dialog.OfferRemote))
	// PRACK can open its own offer/answer cycle (rare, RFC 3262 §5).
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionOutbound, "PRACK", 0, dialog.OfferNone))
	// PRACK 200 — answer if peer's PRACK opened an offer, else None.
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionOutbound, "PRACK", 200, dialog.OfferNone))
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "PRACK", 200, dialog.OfferLocal))
}

func TestSDPRoleForUPDATE(t *testing.T) {
	// UPDATE request — fresh offer when offer cycle is closed; else
	// Invalid (RFC 3311 §5.1 forbids interleaved offers).
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionOutbound, "UPDATE", 0, dialog.OfferNone))
	assert.Equal(t, SDPRoleInvalid, SDPRoleFor(DirectionInbound, "UPDATE", 0, dialog.OfferLocal))
	assert.Equal(t, SDPRoleInvalid, SDPRoleFor(DirectionOutbound, "UPDATE", 0, dialog.OfferRemote))
	// UPDATE 200 — answers if we have an outstanding offer cycle.
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "UPDATE", 200, dialog.OfferLocal))
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionOutbound, "UPDATE", 200, dialog.OfferRemote))
	// UPDATE 200 with no outstanding offer — no body expected.
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionInbound, "UPDATE", 200, dialog.OfferNone))
}

func TestSDPRoleForByeCancelOptions(t *testing.T) {
	// These methods never carry SDP regardless of offer state.
	for _, method := range []string{"BYE", "CANCEL", "OPTIONS", "REGISTER", "INFO", "REFER", "NOTIFY", "SUBSCRIBE", "MESSAGE"} {
		for _, offer := range []dialog.OfferState{dialog.OfferNone, dialog.OfferLocal, dialog.OfferRemote} {
			for _, dir := range []Direction{DirectionOutbound, DirectionInbound} {
				got := SDPRoleFor(dir, method, 0, offer)
				assert.Equal(t, SDPRoleNone, got, "method=%s offer=%s dir=%s", method, offer, dir)
			}
		}
	}
}

func TestSDPRoleForUnknownMethod(t *testing.T) {
	// Unknown methods default to None — sipmaid does not invent SDP
	// roles for arbitrary methods. Cluster 3's REFER + NOTIFY are
	// already in the bodyless-method list above; this guards future
	// additions.
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionOutbound, "PUBLISH", 0, dialog.OfferNone))
}

func TestDirectionString(t *testing.T) {
	assert.Equal(t, "out", DirectionOutbound.String())
	assert.Equal(t, "in", DirectionInbound.String())
}

func TestSDPRoleString(t *testing.T) {
	assert.Equal(t, "none", SDPRoleNone.String())
	assert.Equal(t, "offer", SDPRoleOffer.String())
	assert.Equal(t, "answer", SDPRoleAnswer.String())
	assert.Equal(t, "invalid", SDPRoleInvalid.String())
}
