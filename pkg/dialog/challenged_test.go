package dialog

import "testing"

// A 401/407 to an initial INVITE returns the dialog to PhaseInit from every
// pre-answer phase, and the retry then proceeds as a fresh INVITE.
func TestChallengedReturnsToInit(t *testing.T) {
	tests := []struct {
		name  string
		setup []Event
	}{
		{"uac dialing", []Event{EventInviteSent}},
		{"uac trying", []Event{EventInviteSent, EventTryingReceived}},
		{"uac ringing", []Event{EventInviteSent, EventRingingReceived}},
		{"uac early", []Event{EventInviteSent, EventEarlyMedia}},
		{"uas ringing", []Event{EventInviteReceived}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewState("d")
			for _, e := range tt.setup {
				if err := s.Transition(e); err != nil {
					t.Fatalf("setup %s: %v", e, err)
				}
			}
			if err := s.Transition(EventChallenged); err != nil {
				t.Fatalf("challenged: %v", err)
			}
			if got := s.CurrentPhase(); got != PhaseInit {
				t.Fatalf("phase after challenge: %s, want %s", got, PhaseInit)
			}
			if err := s.Transition(EventInviteSent); err != nil {
				t.Fatalf("retry INVITE: %v", err)
			}
			if err := s.Transition(EventAnswered); err != nil {
				t.Fatalf("answer after retry: %v", err)
			}
			if err := s.Transition(EventAckSent); err != nil {
				t.Fatalf("ack after retry: %v", err)
			}
			if got := s.CurrentPhase(); got != PhaseAnswered {
				t.Fatalf("phase after retry: %s", got)
			}
		})
	}
	t.Run("reset drops early-dialog identity", func(t *testing.T) {
		s := NewState("d")
		if err := s.Transition(EventInviteSent); err != nil {
			t.Fatal(err)
		}
		if err := s.Transition(EventRingingReceived); err != nil {
			t.Fatal(err)
		}
		s.CaptureFromRequest("cid", "peer-tag", "sip:peer@host", []string{"<sip:proxy;lr>"})
		s.SetEarlyDialog(true)
		if !s.HasFirstProvisional() || !s.IsEarlyDialog() {
			t.Fatal("setup did not mark the early dialog")
		}
		if err := s.Transition(EventChallenged); err != nil {
			t.Fatal(err)
		}
		s.ResetChallenged()
		id := s.Identity()
		if s.IsEarlyDialog() || s.HasFirstProvisional() || id.RemoteTag != "" || id.RemoteURI != "" || len(id.RouteSet) != 0 {
			t.Fatalf("early-dialog state survived the challenge: early=%v first1xx=%v id=%+v", s.IsEarlyDialog(), s.HasFirstProvisional(), id)
		}
		if id.CallID != "cid" {
			t.Fatal("Call-ID must survive the challenge")
		}
	})
	t.Run("not from answered", func(t *testing.T) {
		s := NewState("d")
		for _, e := range []Event{EventInviteSent, EventAnswered, EventAckSent} {
			if err := s.Transition(e); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Transition(EventChallenged); err == nil {
			t.Fatal("challenge accepted on an established dialog")
		}
	})
}
