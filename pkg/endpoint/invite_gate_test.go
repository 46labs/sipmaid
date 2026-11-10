package endpoint

import "testing"

// Gates are indexed by Call-ID, so removing a call drops its gates alone
// without walking the others, and a superseded gate is never dropped by its
// predecessor's owner.
func TestInviteGatesByCall(t *testing.T) {
	t.Parallel()

	d := NewDiago("UAC")
	put := func(callID string, cseq uint32) *inviteGate {
		g := &inviteGate{done: make(chan struct{})}
		if d.inviteFinals[callID] == nil {
			d.inviteFinals[callID] = map[uint32]*inviteGate{}
		}
		d.inviteFinals[callID][cseq] = g
		return g
	}
	put("a", 1)
	put("a", 2)
	b := put("b", 1)

	d.removeCall("a")
	if _, ok := d.inviteFinals["a"]; ok {
		t.Fatal("removeCall left call a's gates")
	}
	if d.inviteFinals["b"][1] != b {
		t.Fatal("removeCall dropped call b's gate")
	}

	if d.dropGate(inviteFinalKey{"b", 1}, &inviteGate{}) != nil || d.inviteFinals["b"][1] != b {
		t.Fatal("dropGate removed a gate it does not own")
	}
	if d.dropGate(inviteFinalKey{"b", 1}, b) != b {
		t.Fatal("dropGate did not return the owned gate")
	}
	if _, ok := d.inviteFinals["b"]; ok {
		t.Fatal("dropGate left an empty Call-ID entry")
	}
}
