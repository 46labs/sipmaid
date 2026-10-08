package dialog

import "testing"

func TestChallengeTakenOnce(t *testing.T) {
	s := NewState("uac")
	if _, ok := s.TakeChallenge("INVITE"); ok {
		t.Fatal("fresh dialog holds a challenge")
	}
	s.SetChallenge("INVITE", true, `Digest realm="r", nonce="n1"`)
	s.SetChallenge("REGISTER", false, `Digest realm="r", nonce="n2"`)

	ch, ok := s.TakeChallenge("INVITE")
	if !ok || !ch.Proxy || ch.Value != `Digest realm="r", nonce="n1"` {
		t.Fatalf("INVITE challenge: got %+v, %v", ch, ok)
	}
	if _, ok := s.TakeChallenge("INVITE"); ok {
		t.Fatal("INVITE challenge survived TakeChallenge")
	}
	if ch, ok := s.TakeChallenge("REGISTER"); !ok || ch.Proxy {
		t.Fatalf("REGISTER challenge: got %+v, %v", ch, ok)
	}
}

func TestChallengeLatestWins(t *testing.T) {
	s := NewState("uac")
	s.SetChallenge("REGISTER", false, "first")
	s.SetChallenge("REGISTER", false, "second")
	if ch, _ := s.TakeChallenge("REGISTER"); ch.Value != "second" {
		t.Fatalf("got %q, want the later challenge", ch.Value)
	}
}

func TestAnswerNonceOnce(t *testing.T) {
	s := NewState("uac")
	if !s.AnswerNonce("REGISTER n1") {
		t.Fatal("first answer refused")
	}
	if s.AnswerNonce("REGISTER n1") {
		t.Fatal("same nonce answered twice")
	}
	if !s.AnswerNonce("INVITE n1") {
		t.Fatal("same nonce on another method is a new challenge")
	}
	if !s.AnswerNonce("REGISTER n2") {
		t.Fatal("new nonce refused")
	}
}
