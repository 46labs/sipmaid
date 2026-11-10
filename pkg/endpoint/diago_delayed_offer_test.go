package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSDPModeOnOutboundINVITE covers the `@sdp.mode` gate on the wire:
// delayed suppresses the generated session description (RFC 3261
// §13.2.1 delayed offer), early keeps today's behavior. Both cases
// assert the resulting OfferState, which must stay OfferNone when no
// SDP went out so the delayed-offer rows of the role table apply to the
// peer's response.
func TestSDPModeOnOutboundINVITE(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		sdp          *types.SDPConfig
		wantBody     bool
		wantOffer    dialog.OfferState
		wantLatchOut bool
	}{
		{
			name:         "delayed suppresses the offer",
			sdp:          &types.SDPConfig{Mode: types.SDPModeDelayed},
			wantBody:     false,
			wantOffer:    dialog.OfferNone,
			wantLatchOut: true,
		},
		{
			name:         "early attaches the offer",
			sdp:          &types.SDPConfig{Mode: types.SDPModeEarly},
			wantBody:     true,
			wantOffer:    dialog.OfferLocal,
			wantLatchOut: false,
		},
		{
			name:         "no annotation behaves as early",
			sdp:          nil,
			wantBody:     true,
			wantOffer:    dialog.OfferLocal,
			wantLatchOut: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()

			uacAddr := freeUDPPort(t)
			uasAddr := freeUDPPort(t)

			uas := NewDiago("UAS")
			uas.SetTargetResolver(func(name string) string {
				if name == "UAC" {
					return uacAddr
				}
				return ""
			})
			require.NoError(t, uas.Start(ctx, types.Participant{
				Name: "UAS", Bind: uasAddr, Transport: "udp",
			}))
			defer func() { _ = uas.Stop() }()

			uac := NewDiago("UAC")
			uac.SetTargetResolver(func(name string) string {
				if name == "UAS" {
					return uasAddr
				}
				return ""
			})
			require.NoError(t, uac.Start(ctx, types.Participant{
				Name: "UAC", Bind: uacAddr, Transport: "udp",
			}))
			defer func() { _ = uac.Stop() }()

			require.NoError(t, uac.Send(ctx, types.Step{
				From: "UAC", To: "UAS", Method: "INVITE",
				Type: types.StepTypeSend, SDP: tc.sdp,
			}))
			_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err, "UAS expect INVITE")

			body := uas.LastReceivedBody()
			ctype := uas.LastReceivedHeaders()["Content-Type"]
			if tc.wantBody {
				assert.NotEmpty(t, body, "INVITE should carry SDP")
				assert.Contains(t, ctype, "application/sdp")
			} else {
				assert.Empty(t, body, "INVITE should be bodyless")
				assert.Empty(t, ctype, "bodyless INVITE must not advertise a Content-Type")
			}

			uacDialog := uac.DialogManager().Active()
			require.NotNil(t, uacDialog)
			assert.Equal(t, tc.wantOffer, uacDialog.OfferState(), "sender OfferState")
			assert.Equal(t, tc.wantLatchOut, uacDialog.DelayedOfferOut(), "sender delayed-offer latch")

			uasDialog := uas.DialogManager().Active()
			require.NotNil(t, uasDialog)
			wantRecv := dialog.OfferNone
			if tc.wantBody {
				wantRecv = dialog.OfferRemote
			}
			assert.Equal(t, wantRecv, uasDialog.OfferState(), "receiver OfferState")

			// Close the transaction so the server tx does not sit
			// waiting on a final response through the deferred Stop.
			require.NoError(t, uas.Send(ctx, types.Step{
				From: "UAS", To: "UAC", StatusCode: 486, Method: "Busy Here",
				Type: types.StepTypeResponse,
			}))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 486, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err, "UAC expect 486")
		})
	}
}

// TestSDPModeDelayedLatchResetsPerINVITE guards the latch lifetime: it
// describes one INVITE transaction, so a later early-offer INVITE on the
// same dialog must clear it. Without the reset a delayed first INVITE
// would keep arming answer-in-ACK for every subsequent re-INVITE.
func TestSDPModeDelayedLatchResetsPerINVITE(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Mode: types.SDPModeDelayed},
	}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.True(t, uac.DialogManager().Active().DelayedOfferOut())

	require.NoError(t, uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 486, Method: "Busy Here", Type: types.StepTypeResponse,
	}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 486, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)

	// A fresh INVITE with no annotation reopens the transaction in
	// early-offer mode and must clear the latch.
	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
	}))
	_, err = uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	assert.False(t, uac.DialogManager().Active().DelayedOfferOut(), "latch must not survive into an early-offer INVITE")
	assert.NotEmpty(t, uas.LastReceivedBody(), "second INVITE should carry SDP")

	require.NoError(t, uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 486, Method: "Busy Here", Type: types.StepTypeResponse,
	}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 486, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
}

// TestDelayedOfferINVITE is the full RFC 6337 §2.1 pattern-2 exchange:
// bodyless INVITE, offer in the 2xx, answer in the ACK. It asserts the
// wire shape at every hop, both dialogs' OfferState landing back at
// OfferNone, and an armed RTP session on BOTH legs — the answering side
// is the one that had no media at all before this change, because
// initRTP bails while Raddr.IP is nil.
func TestDelayedOfferINVITE(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	// 1. Bodyless INVITE.
	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Mode: types.SDPModeDelayed},
	}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err, "UAS expect INVITE")
	require.Empty(t, uas.LastReceivedBody(), "INVITE must be bodyless")
	require.Equal(t, dialog.OfferNone, uas.DialogManager().Active().OfferState())

	// 2. 200 OK carries the offer. The UAS auto-attaches it because the
	// dialog sits at OfferNone with the O/A cycle still open.
	require.NoError(t, uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}))
	require.Contains(t, string(uas.LastSentBody()), "v=0", "200 OK must carry the delayed offer")
	require.Equal(t, dialog.OfferLocal, uas.DialogManager().Active().OfferState(),
		"UAS owes an answer after offering in the 2xx")

	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err, "UAC expect 200")
	require.Contains(t, string(uac.LastReceivedBody()), "v=0", "UAC must see the offer in the 200")
	require.Equal(t, dialog.OfferRemote, uac.DialogManager().Active().OfferState(),
		"UAC owes the answer after receiving a delayed offer")

	// 3. ACK carries the answer.
	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend,
	}))
	ackBody := string(uac.LastSentBody())
	assert.Contains(t, ackBody, "v=0", "ACK must carry the answer")
	assert.Contains(t, ackBody, "m=audio", "ACK answer must describe the audio stream")
	assert.Contains(t, uac.LastSentHeaders()["Content-Type"], "application/sdp")

	// 4. Both sides closed the cycle and armed media.
	assert.Equal(t, dialog.OfferNone, uac.DialogManager().Active().OfferState(),
		"offer/answer cycle closed on the answering side")
	assert.True(t, uac.RTPReady(), "UAC RTP not armed")

	// The UAS applies the ACK answer in OnAck, which is not driven by an
	// Expect on a request step, so poll the observable end state rather
	// than racing the handler.
	require.Eventually(t, func() bool {
		return uas.RTPReady() &&
			uas.DialogManager().Active().OfferState() == dialog.OfferNone &&
			len(uas.RemoteNegotiatedSDP()) > 0
	}, 5*time.Second, 20*time.Millisecond,
		"UAS did not apply the ACK answer: rtpReady=%v offer=%v remoteSDP=%d bytes",
		uas.RTPReady(), uas.DialogManager().Active().OfferState(), len(uas.RemoteNegotiatedSDP()))

	assert.Contains(t, string(uas.RemoteNegotiatedSDP()), "v=0",
		"UAS must latch the ACK answer as the remote description")

	// 5. Teardown proves the dialog is intact after a delayed-offer setup.
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err, "UAS expect BYE")
	require.NoError(t, uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err, "UAC expect BYE 200")
}

// TestDelayedOfferACKWithoutAnswer: with @sdp.mode none (or delayed) the ACK
// goes out bodyless (an RFC 3264 §4 breach): the dialog records the
// unanswered offer, no RTP arms, and the far end's BYE still ends the call.
func TestDelayedOfferACKWithoutAnswer(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{types.SDPModeNone, types.SDPModeDelayed} {
		t.Run(mode, func(t *testing.T) { testDelayedOfferACKWithoutAnswer(t, mode) })
	}
}

func testDelayedOfferACKWithoutAnswer(t *testing.T, ackMode string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(string) string { return uacAddr })
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return uasAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Mode: types.SDPModeDelayed},
	}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.Contains(t, string(uac.LastReceivedBody()), "v=0", "the 200 carries the offer")
	require.True(t, uac.DialogManager().Active().DelayedOfferOut(), "the ACK owes the delayed offer's answer")

	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Mode: ackMode},
	}))
	assert.Empty(t, uac.LastSentBody(), "ACK carries no answer")
	assert.Empty(t, uac.LastSentHeaders()["Content-Type"])
	uacDialog := uac.DialogManager().Active()
	assert.Contains(t, uacDialog.EventHistory(), dialog.EventOfferUnanswered)
	assert.Equal(t, dialog.OfferRemote, uacDialog.OfferState(), "the offer stays unanswered")
	assert.False(t, uac.RTPReady(), "no RTP for an offer this side never answered")

	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	assert.Empty(t, uas.LastReceivedBody())
	assert.False(t, uas.RTPReady(), "the UAS has no answer to arm RTP from")

	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "BYE", Type: types.StepTypeSend}))
	_, err = uac.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uas.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
}

// An early-offer call must keep its bodyless ACK: OfferState is already
// OfferNone at ACK time, so the role table returns None and the latch is
// clear either way. Regression guard for the phase-2 gates.
func TestEarlyOfferACKStaysBodyless(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.Equal(t, dialog.OfferNone, uac.DialogManager().Active().OfferState(),
		"early-offer cycle closes on the 200")

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	assert.Empty(t, uac.LastSentBody(), "early-offer ACK must stay bodyless")
	assert.Empty(t, uac.LastSentHeaders()["Content-Type"], "bodyless ACK must not advertise a Content-Type")

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
}

// TestInboundInviteSDPAppliedWithoutExpect pins the receive-handler SDP
// application. The UAS never calls Expect on the INVITE — mirroring the
// runner, which sends from a controlled endpoint and returns — so the
// only path that can reach its media session is the receive handler. It
// must still learn the remote address and arm RTP on the ACK.
//
// Before this, matchMsg was the only place applying an inbound offer, so
// this flow left the UAS with no remote address and initRTP bailed:
// tests/media-call.md failed for exactly this reason.
func TestInboundInviteSDPAppliedWithoutExpect(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	// Early offer, and deliberately NO uas.Expect for the INVITE.
	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
	}))

	// The UAS answers from its pending transaction, which is published by
	// the same handler that applies the offer.
	require.NoError(t, uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}))
	_, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err, "UAC expect 200")

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))

	require.Eventually(t, func() bool {
		return uas.RTPReady() && len(uas.RemoteNegotiatedSDP()) > 0
	}, 5*time.Second, 20*time.Millisecond,
		"UAS never armed RTP from an INVITE it did not Expect: rtpReady=%v remoteSDP=%d bytes",
		uas.RTPReady(), len(uas.RemoteNegotiatedSDP()))

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
}

// TestRejectedInboundOfferIsNotLatched covers the negotiated-state gate:
// an offer the media session refuses must not surface through
// RemoteNegotiatedSDP, or media assertions would pass on an offer that
// was never accepted.
func TestRejectedInboundOfferIsNotLatched(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	// An SDP-typed body the media session cannot use: no media line, so
	// there is nothing to negotiate.
	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		StructuredBody: &types.BodyConfig{
			ContentType: "application/sdp",
			Content:     "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n",
		},
	}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err, "UAS expect INVITE")

	assert.Empty(t, uas.RemoteNegotiatedSDP(),
		"an offer the media session rejected must not be latched as negotiated state")

	require.NoError(t, uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 488, Method: "Not Acceptable Here", Type: types.StepTypeResponse,
	}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 488, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
}
