package endpoint

import "testing"

func TestCallRegistry_RegisterResolveRemove(t *testing.T) {
	d := NewDiago("t")

	// Unknown Call-ID falls back to currentCall.
	if got := d.resolveInboundCall("cid-A"); got != d.currentCall {
		t.Fatal("unregistered Call-ID must fall back to currentCall")
	}

	// Register a distinct call and resolve to it.
	other := newCall()
	d.registerCall("cid-A", other)
	if got := d.resolveInboundCall("cid-A"); got != other {
		t.Fatal("registered Call-ID must resolve to its call")
	}
	if _, ok := d.callByID("cid-A"); !ok {
		t.Fatal("callByID must find a registered call")
	}

	// Empty Call-ID is a no-op.
	d.registerCall("", other)
	if _, ok := d.callByID(""); ok {
		t.Fatal("empty Call-ID must not be registered")
	}

	// Remove drops the mapping; resolution falls back again.
	d.removeCall("cid-A")
	if _, ok := d.callByID("cid-A"); ok {
		t.Fatal("removeCall must drop the mapping")
	}
	if got := d.resolveInboundCall("cid-A"); got != d.currentCall {
		t.Fatal("after removal, resolution falls back to currentCall")
	}
}
