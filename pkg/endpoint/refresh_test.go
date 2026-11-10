package endpoint

import (
	"strings"
	"testing"

	"github.com/46labs/sipmaid/pkg/dialog"
)

func answeredDialog(t *testing.T) *dialog.State {
	t.Helper()
	ds := dialog.NewState("call")
	for _, e := range []dialog.Event{dialog.EventInviteReceived, dialog.EventAnswerSent, dialog.EventAckReceived} {
		if err := ds.Transition(e); err != nil {
			t.Fatal(err)
		}
	}
	return ds
}

func TestRefreshCandidate(t *testing.T) {
	t.Parallel()

	committed := cnBody("m=audio 4000 RTP/AVP 0", "a=rtpmap:0 PCMU/8000")
	multi := cnBody("m=audio 4000 RTP/AVP 0 8 9 101", "a=rtpmap:0 PCMU/8000", "a=rtpmap:8 PCMA/8000", "a=rtpmap:9 G722/8000", "a=rtpmap:101 telephone-event/8000")
	multiIdle := refreshCandidate{idle: true, origin: originKey(multi), committed: multi}
	reordered := []byte(strings.Replace(strings.Replace(string(multi), "o=- 1 1 ", "o=- 1 2 ", 1), "RTP/AVP 0 8 9 101", "RTP/AVP 0 8 101 9", 1))
	dropped := []byte(strings.Replace(strings.Replace(string(multi), "o=- 1 1 ", "o=- 1 2 ", 1), "RTP/AVP 0 8 9 101", "RTP/AVP 0 8 101", 1))
	bumped := []byte(strings.Replace(string(committed), "o=- 1 1 ", "o=- 1 2 ", 1))
	idle := refreshCandidate{idle: true, origin: originKey(committed), committed: committed}
	rewound := []byte(strings.Replace(string(committed), "o=- 1 1 ", "o=- 1 0 ", 1))
	rekeyed := []byte(strings.Replace(string(bumped), "o=- 1 2 ", "o=- 9 2 ", 1))
	moved := []byte(strings.Replace(string(bumped), "m=audio 4000", "m=audio 5000", 1))
	held := []byte(strings.Replace(string(bumped), "a=rtpmap:0 PCMU/8000", "a=rtpmap:0 PCMU/8000\r\na=sendonly", 1))
	readdressed := []byte(strings.Replace(string(committed), "o=- 1 1 IN IP4 127.0.0.1", "o=sbc 1 1 IN IP4 192.0.2.7", 1))
	noMux := refreshCandidate{idle: true, origin: originKey(committed), committed: committed, noMux: true}
	addsMux := []byte(strings.Replace(string(bumped), "a=rtpmap:0 PCMU/8000", "a=rtpmap:0 PCMU/8000\r\na=rtcp-mux", 1))
	heldAddsMux := []byte(strings.Replace(string(held), "a=sendonly", "a=rtcp-mux\r\na=sendonly", 1))
	recvonly := []byte(strings.Replace(string(committed), "a=rtpmap:0 PCMU/8000", "a=rtpmap:0 PCMU/8000\r\na=recvonly", 1))
	recvonlyAddsMux := []byte(strings.Replace(strings.Replace(string(recvonly), "o=- 1 1 ", "o=- 1 2 ", 1), "a=recvonly", "a=rtcp-mux\r\na=recvonly", 1))
	heldNoMux := refreshCandidate{idle: true, origin: originKey(recvonly), committed: recvonly, noMux: true}
	tests := []struct {
		name     string
		c        refreshCandidate
		method   string
		role     SDPRole
		bodyless bool
		offer    []byte
		want     bool
	}{
		{"re-INVITE repeating the committed o=", idle, "INVITE", SDPRoleOffer, false, committed, true},
		{"o= address rewritten, id and version kept", idle, "INVITE", SDPRoleOffer, false, readdressed, true},
		{"bodyless UPDATE", idle, "UPDATE", SDPRoleNone, true, nil, true},
		{"UPDATE repeating the committed o=", idle, "UPDATE", SDPRoleOffer, false, committed, true},
		{"UPDATE with a body that is not SDP", idle, "UPDATE", SDPRoleNone, false, nil, false},
		{"new o= version, same media (#65)", idle, "INVITE", SDPRoleOffer, false, bumped, true},
		{"new o= version, payload types reordered", multiIdle, "INVITE", SDPRoleOffer, false, reordered, true},
		{"new o= version, a payload type dropped", multiIdle, "INVITE", SDPRoleOffer, false, dropped, false},
		{"new o= version, media moved", idle, "INVITE", SDPRoleOffer, false, moved, false},
		{"new o= version, put on hold", idle, "INVITE", SDPRoleOffer, false, held, false},
		{"new o= version, a=rtcp-mux added, rtcp_mux off", noMux, "INVITE", SDPRoleOffer, false, addsMux, true},
		{"new o= version, a=rtcp-mux added during a hold, rtcp_mux off", heldNoMux, "INVITE", SDPRoleOffer, false, recvonlyAddsMux, true},
		{"new o= version, a=rtcp-mux added, rtcp_mux on", idle, "INVITE", SDPRoleOffer, false, addsMux, false},
		{"new o= version, a=rtcp-mux added and put on hold", noMux, "INVITE", SDPRoleOffer, false, heldAddsMux, false},
		{"older o= version", idle, "INVITE", SDPRoleOffer, false, rewound, false},
		{"new o= session id", idle, "INVITE", SDPRoleOffer, false, rekeyed, false},
		{"bodyless re-INVITE", idle, "INVITE", SDPRoleNone, true, nil, false},
		{"SDP that is not an offer", idle, "INVITE", SDPRoleAnswer, false, committed, false},
		{"nothing committed", refreshCandidate{idle: true}, "INVITE", SDPRoleOffer, false, committed, false},
		{"dialog not idle", refreshCandidate{origin: originKey(committed), committed: committed}, "UPDATE", SDPRoleNone, true, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.c.refresh(tt.method, tt.role, tt.bodyless, tt.offer); got != tt.want {
				t.Errorf("refresh = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestRefreshSnapshot: only a confirmed dialog with no offer open either
// way, this side's in-flight ones included, is idle.
func TestRefreshSnapshot(t *testing.T) {
	t.Parallel()

	c := newCall()
	defer c.media.stop(func() {})
	ds := answeredDialog(t)
	if !refreshSnapshot(c, ds).idle {
		t.Fatal("answered dialog is not idle")
	}
	end := c.outboundOffer()
	if refreshSnapshot(c, ds).idle {
		t.Error("idle with an outbound offer in flight")
	}
	end()
	end()
	if !refreshSnapshot(c, ds).idle {
		t.Error("not idle once the outbound offer ended (ending twice counts once)")
	}
	ds.SetOfferState(dialog.OfferRemote)
	if refreshSnapshot(c, ds).idle {
		t.Error("idle with an offer open")
	}
	if refreshSnapshot(c, dialog.NewState("early")).idle {
		t.Error("an unconfirmed dialog is idle")
	}
}
