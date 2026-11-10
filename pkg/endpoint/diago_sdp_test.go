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
	t.Parallel()

	// Fresh INVITE offer/answer cycle.
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionOutbound, "INVITE", 0, dialog.OfferNone, false))
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionInbound, "INVITE", 0, dialog.OfferNone, false))
	// INVITE while another offer is outstanding is Invalid both ways.
	for _, dir := range []Direction{DirectionOutbound, DirectionInbound} {
		assert.Equal(t, SDPRoleInvalid, SDPRoleFor(dir, "INVITE", 0, dialog.OfferLocal, false))
		assert.Equal(t, SDPRoleInvalid, SDPRoleFor(dir, "INVITE", 0, dialog.OfferRemote, false))
	}
}

func TestSDPRoleForINVITE2xx(t *testing.T) {
	t.Parallel()

	// Delayed-offer 200 — body is a fresh offer.
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionOutbound, "INVITE", 200, dialog.OfferNone, false))
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionInbound, "INVITE", 200, dialog.OfferNone, false))
	// Standard offer/answer: we offered (Local), peer's 200 answers
	// inbound. Outbound 200 in OfferLocal is Invalid (would mean we
	// answered our own offer).
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "INVITE", 200, dialog.OfferLocal, false))
	assert.Equal(t, SDPRoleInvalid, SDPRoleFor(DirectionOutbound, "INVITE", 200, dialog.OfferLocal, false))
	// Inverse: peer offered (Remote), our 200 answers outbound.
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionOutbound, "INVITE", 200, dialog.OfferRemote, false))
	assert.Equal(t, SDPRoleInvalid, SDPRoleFor(DirectionInbound, "INVITE", 200, dialog.OfferRemote, false))
}

func TestSDPRoleForReliable18x(t *testing.T) {
	t.Parallel()

	// Reliable 18x carries the same SDP role table as 2xx.
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "INVITE", 180, dialog.OfferLocal, false))
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionOutbound, "INVITE", 183, dialog.OfferRemote, false))
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionOutbound, "INVITE", 183, dialog.OfferNone, false))
}

func TestSDPRoleForINVITEFinalError(t *testing.T) {
	t.Parallel()

	// 3xx-6xx — no SDP role.
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionInbound, "INVITE", 486, dialog.OfferLocal, false))
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionOutbound, "INVITE", 488, dialog.OfferRemote, false))
}

func TestSDPRoleForACK(t *testing.T) {
	t.Parallel()

	// ACK without an outstanding offer carries no body.
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionOutbound, "ACK", 0, dialog.OfferNone, false))
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionInbound, "ACK", 0, dialog.OfferNone, false))
	// Delayed-offer 2xx → UAC ACK carries the answer outbound.
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionOutbound, "ACK", 0, dialog.OfferRemote, false))
	// Same path observed inbound on UAS — UAS sees inbound ACK
	// carrying answer when UAS sent delayed-offer 2xx.
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "ACK", 0, dialog.OfferLocal, false))
}

func TestSDPRoleForPRACK(t *testing.T) {
	t.Parallel()

	// PRACK request answers a reliable 18x offer (the most common
	// shape).
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "PRACK", 0, dialog.OfferLocal, false))
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionOutbound, "PRACK", 0, dialog.OfferRemote, false))
	// PRACK request with offer=None classifies a body-IF-present as
	// Offer (RFC 3262 §5 — PRACK CAN open its own O/A cycle when no
	// outstanding offer exists). Auto-attach is OFF for PRACK (see
	// AutoAttachLocalSDP); explicit StructuredBody opts in, and the
	// table then correctly tracks the resulting body as Offer.
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionOutbound, "PRACK", 0, dialog.OfferNone, false))
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionInbound, "PRACK", 0, dialog.OfferNone, false))
	// PRACK 200 — answer if peer's PRACK opened an offer, else None.
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionOutbound, "PRACK", 200, dialog.OfferNone, false))
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "PRACK", 200, dialog.OfferLocal, false))
}

func TestSDPRoleForUPDATE(t *testing.T) {
	t.Parallel()

	// UPDATE request with offer=None classifies a body-IF-present
	// as Offer (RFC 3311 §5 — UPDATE MAY carry an offer). Auto-
	// attach is OFF for UPDATE; explicit StructuredBody opts in,
	// and the table correctly tracks the resulting body as Offer.
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionOutbound, "UPDATE", 0, dialog.OfferNone, false))
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionInbound, "UPDATE", 0, dialog.OfferNone, false))
	// UPDATE during an outstanding offer cycle is illegal per RFC
	// 3311 §5.1 — interleaved offers are forbidden.
	assert.Equal(t, SDPRoleInvalid, SDPRoleFor(DirectionInbound, "UPDATE", 0, dialog.OfferLocal, false))
	assert.Equal(t, SDPRoleInvalid, SDPRoleFor(DirectionOutbound, "UPDATE", 0, dialog.OfferRemote, false))
	// UPDATE 200 — answers if we have an outstanding offer cycle.
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "UPDATE", 200, dialog.OfferLocal, false))
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionOutbound, "UPDATE", 200, dialog.OfferRemote, false))
	// UPDATE 200 with no outstanding offer — no body expected.
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionInbound, "UPDATE", 200, dialog.OfferNone, false))
}

// TestAutoAttachLocalSDP guards the body-attach decision: only INVITE
// auto-attaches LocalSDP; PRACK/UPDATE require explicit body via
// StructuredBody when scenarios need the rare O/A-opening path.
func TestAutoAttachLocalSDP(t *testing.T) {
	t.Parallel()

	// INVITE auto-attaches on Offer / Answer.
	assert.True(t, AutoAttachLocalSDP("INVITE", SDPRoleOffer))
	assert.True(t, AutoAttachLocalSDP("invite", SDPRoleAnswer))
	// INVITE does NOT auto-attach on None / Invalid.
	assert.False(t, AutoAttachLocalSDP("INVITE", SDPRoleNone))
	assert.False(t, AutoAttachLocalSDP("INVITE", SDPRoleInvalid))
	// PRACK / UPDATE never auto-attach, even on Offer / Answer.
	for _, m := range []string{"PRACK", "UPDATE"} {
		for _, r := range []SDPRole{SDPRoleOffer, SDPRoleAnswer, SDPRoleNone, SDPRoleInvalid} {
			assert.False(t, AutoAttachLocalSDP(m, r), "method=%s role=%s", m, r)
		}
	}
	// Other methods don't auto-attach.
	assert.False(t, AutoAttachLocalSDP("BYE", SDPRoleOffer))
	assert.False(t, AutoAttachLocalSDP("REFER", SDPRoleOffer))
}

func TestSDPRoleForByeCancelOptions(t *testing.T) {
	t.Parallel()

	// These methods never carry SDP regardless of offer state.
	for _, method := range []string{"BYE", "CANCEL", "OPTIONS", "REGISTER", "INFO", "REFER", "NOTIFY", "SUBSCRIBE", "MESSAGE"} {
		for _, offer := range []dialog.OfferState{dialog.OfferNone, dialog.OfferLocal, dialog.OfferRemote} {
			for _, dir := range []Direction{DirectionOutbound, DirectionInbound} {
				got := SDPRoleFor(dir, method, 0, offer, false)
				assert.Equal(t, SDPRoleNone, got, "method=%s offer=%s dir=%d", method, offer, dir)
			}
		}
	}
}

func TestSDPRoleForUnknownMethod(t *testing.T) {
	t.Parallel()

	// Unknown methods default to None — sipmaid does not invent SDP
	// roles for arbitrary methods. Cluster 3's REFER + NOTIFY are
	// already in the bodyless-method list above; this guards future
	// additions.
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionOutbound, "PUBLISH", 0, dialog.OfferNone, false))
}

// TestBodyForbidden (codex v5 BLOCKER): an SDP body on INVITE 2xx /
// reliable 18x after the early O/A cycle has closed is a protocol
// violation per RFC 3261 §13.2.1. SDPRoleFor
// collapses this to None (no auto-attach); bodyForbidden detects the
// stricter "body-present-when-forbidden" case for violation firing.
func TestBodyForbidden(t *testing.T) {
	t.Parallel()

	// Forbidden cases — inviteOAClosed=true + OfferNone + INVITE
	// 2xx/reliable 18x.
	assert.True(t, bodyForbidden("INVITE", 200, dialog.OfferNone, true))
	assert.True(t, bodyForbidden("invite", 200, dialog.OfferNone, true))
	assert.True(t, bodyForbidden("INVITE", 183, dialog.OfferNone, true))
	assert.True(t, bodyForbidden("INVITE", 199, dialog.OfferNone, true))

	// Not forbidden — inviteOAClosed=false (the canonical first-cycle case).
	assert.False(t, bodyForbidden("INVITE", 200, dialog.OfferNone, false))
	// Not forbidden — outstanding offer cycle (Local or Remote).
	assert.False(t, bodyForbidden("INVITE", 200, dialog.OfferLocal, true))
	assert.False(t, bodyForbidden("INVITE", 200, dialog.OfferRemote, true))
	// Not forbidden — non-INVITE methods.
	assert.False(t, bodyForbidden("PRACK", 200, dialog.OfferNone, true))
	assert.False(t, bodyForbidden("UPDATE", 200, dialog.OfferNone, true))
	// Not forbidden — 100 Trying (hop-by-hop only, not eligible for SDP).
	assert.False(t, bodyForbidden("INVITE", 100, dialog.OfferNone, true))
	// Not forbidden — 3xx-6xx finals.
	assert.False(t, bodyForbidden("INVITE", 486, dialog.OfferNone, true))
}

// TestSDPRoleForInviteOAClosed (codex v3 BLOCKER): once the early O/A
// cycle has been closed on an INVITE transaction (reliable-18x answer
// or PRACK 2xx answer), the final 200 OK to the same INVITE MUST be
// bodyless per RFC 3261 §13.2.1. Same for the reliable-18x
// in the same transaction.
func TestSDPRoleForInviteOAClosed(t *testing.T) {
	t.Parallel()

	// Without the flag: 200-INVITE with OfferNone is a (rare)
	// delayed-offer 2xx.
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionOutbound, "INVITE", 200, dialog.OfferNone, false))
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionInbound, "INVITE", 200, dialog.OfferNone, false))
	// With the flag: the final 200 must be bodyless.
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionOutbound, "INVITE", 200, dialog.OfferNone, true))
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionInbound, "INVITE", 200, dialog.OfferNone, true))
	// Reliable 18x mirrors 2xx.
	assert.Equal(t, SDPRoleOffer, SDPRoleFor(DirectionOutbound, "INVITE", 183, dialog.OfferNone, false))
	assert.Equal(t, SDPRoleNone, SDPRoleFor(DirectionOutbound, "INVITE", 183, dialog.OfferNone, true))
	// Flag does not affect outstanding-offer rows.
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionOutbound, "INVITE", 200, dialog.OfferRemote, true))
	assert.Equal(t, SDPRoleAnswer, SDPRoleFor(DirectionInbound, "INVITE", 200, dialog.OfferLocal, true))
}

func TestSDPRoleString(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "none", SDPRoleNone.String())
	assert.Equal(t, "offer", SDPRoleOffer.String())
	assert.Equal(t, "answer", SDPRoleAnswer.String())
	assert.Equal(t, "invalid", SDPRoleInvalid.String())
}
