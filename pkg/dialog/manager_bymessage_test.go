package dialog

import "testing"

func TestByMessage_ResolvesByCallID(t *testing.T) {
	m := NewManager()
	m.Set("a")
	m.Get("a").SetCallID("call-A")
	m.Set("b")
	m.Get("b").SetCallID("call-B")

	got, ok := m.ByMessage("call-A", "", "")
	if !ok || got.Name != "a" {
		t.Fatalf("call-A: got %v ok=%v, want state a", stateName(got), ok)
	}
	got, ok = m.ByMessage("call-B", "", "")
	if !ok || got.Name != "b" {
		t.Fatalf("call-B: got %v ok=%v, want state b", stateName(got), ok)
	}
}

func TestByMessage_UnknownCallID(t *testing.T) {
	m := NewManager()
	m.Set("a")
	m.Get("a").SetCallID("call-A")

	if _, ok := m.ByMessage("nope", "", ""); ok {
		t.Error("unknown Call-ID must not resolve")
	}
	if _, ok := m.ByMessage("", "", ""); ok {
		t.Error("empty Call-ID must not resolve")
	}
}

func TestByMessage_DisambiguatesByRemoteTag(t *testing.T) {
	// Two states share a Call-ID (a parent and a forked sibling); the remote
	// tag selects the specific one.
	m := NewManager()
	m.Set("parent")
	p := m.Get("parent")
	p.SetCallID("call-X")
	p.SetRemoteTag("tag-1")
	m.Set("sibling")
	s := m.Get("sibling")
	s.SetCallID("call-X")
	s.SetRemoteTag("tag-2")

	got, ok := m.ByMessage("call-X", "", "tag-2")
	if !ok || got.Name != "sibling" {
		t.Fatalf("tag-2: got %v ok=%v, want sibling", stateName(got), ok)
	}
	got, ok = m.ByMessage("call-X", "", "tag-1")
	if !ok || got.Name != "parent" {
		t.Fatalf("tag-1: got %v ok=%v, want parent", stateName(got), ok)
	}
}

func TestByMessage_EarlyDialogMatchesOnCallID(t *testing.T) {
	// An early dialog that has not yet learned the remote tag still resolves on
	// Call-ID when a response carrying a to-tag arrives.
	m := NewManager()
	m.Set("early")
	m.Get("early").SetCallID("call-E")

	got, ok := m.ByMessage("call-E", "", "some-to-tag")
	if !ok || got.Name != "early" {
		t.Fatalf("early: got %v ok=%v, want early", stateName(got), ok)
	}
}

func TestByMessage_TieIsDeterministic(t *testing.T) {
	// Two states share a Call-ID with no distinguishing tag (a fork before
	// tags are known). Resolution must be stable across runs, not dependent on
	// map iteration order: the lexically-smallest name wins.
	m := NewManager()
	m.Set("zeta")
	m.Get("zeta").SetCallID("call-T")
	m.Set("alpha")
	m.Get("alpha").SetCallID("call-T")

	for i := 0; i < 50; i++ {
		got, ok := m.ByMessage("call-T", "", "")
		if !ok || got.Name != "alpha" {
			t.Fatalf("iteration %d: got %v ok=%v, want deterministic 'alpha'", i, stateName(got), ok)
		}
	}
}

func TestByMessage_NewForkTagFallsBackToCallID(t *testing.T) {
	// After the fork-owner learned one remote tag, a response from a new fork
	// leg (same Call-ID, a not-yet-seen tag) must still resolve to the owner by
	// Call-ID so the demux can create the branch — not return nothing.
	m := NewManager()
	m.Set("owner")
	o := m.Get("owner")
	o.SetCallID("cid")
	o.SetRemoteTag("t1")

	got, ok := m.ByMessage("cid", "", "t9-new")
	if !ok || got.Name != "owner" {
		t.Fatalf("new fork tag: got %v ok=%v, want owner (Call-ID fallback)", stateName(got), ok)
	}
}

func TestByMessage_IncludesForkRootStates(t *testing.T) {
	// Simulate a post-Promote fork group: the answered sibling occupies the
	// name in dialogs, while branch-zero (the primary) is reachable only via
	// forkRootState. A message for the primary tag must still resolve to it.
	m := NewManager()

	primary := NewState("primary")
	primary.SetCallID("cid")
	primary.SetRemoteTag("t0")

	m.Set("g")
	sib := m.Get("g")
	sib.SetCallID("cid")
	sib.SetRemoteTag("t1")

	// Pin branch-zero as fork-root (what Promote leaves behind). White-box
	// access: this test is in package dialog.
	m.forkRootState["g"] = primary

	if got, ok := m.ByMessage("cid", "", "t0"); !ok || got != primary {
		t.Fatalf("primary-tag message: got %v ok=%v, want branch-zero primary", stateName(got), ok)
	}
	if got, ok := m.ByMessage("cid", "", "t1"); !ok || got != sib {
		t.Fatalf("sibling-tag message: got %v ok=%v, want sibling", stateName(got), ok)
	}
}

func stateName(s *State) string {
	if s == nil {
		return "<nil>"
	}
	return s.Name
}
