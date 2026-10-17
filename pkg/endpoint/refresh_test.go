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
	committed := cnBody("m=audio 4000 RTP/AVP 0", "a=rtpmap:0 PCMU/8000")
	bumped := []byte(strings.Replace(string(committed), "o=- 1 1 ", "o=- 1 2 ", 1))
	idle := refreshCandidate{idle: true, origin: originLine(committed)}
	readdressed := []byte(strings.Replace(string(committed), "o=- 1 1 IN IP4 127.0.0.1", "o=sbc 1 1 IN IP4 192.0.2.7", 1))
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
		{"new o= version", idle, "INVITE", SDPRoleOffer, false, bumped, false},
		{"bodyless re-INVITE", idle, "INVITE", SDPRoleNone, true, nil, false},
		{"SDP that is not an offer", idle, "INVITE", SDPRoleAnswer, false, committed, false},
		{"nothing committed", refreshCandidate{idle: true}, "INVITE", SDPRoleOffer, false, committed, false},
		{"dialog not idle", refreshCandidate{origin: originLine(committed)}, "UPDATE", SDPRoleNone, true, nil, false},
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
