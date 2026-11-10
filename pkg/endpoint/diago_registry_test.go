package endpoint

import (
	"net"
	"testing"
)

// TestOpenCall_MediaGating locks in the Phase-1 media-gating decision: an
// unsampled (withMedia=false) call binds NO per-call RTP socket, which is what
// keeps the benchmark's signaling-only bulk from exhausting ephemeral ports and
// from attaching an SDP offer (the SDP-attach path gates on mediaSess != nil).
// A sampled (withMedia=true) call still binds one.
func TestOpenCall_MediaGating(t *testing.T) {
	t.Parallel()

	d := NewDiago("t")
	d.mediaIP = net.ParseIP("127.0.0.1") // Start normally sets this; set directly for the unit test.

	if s := d.OpenCall("default", false); s.c.mediaSession() != nil {
		t.Error("withMedia=false must not bind a per-call media session")
	}

	s := d.OpenCall("default", true)
	if s.c.mediaSession() == nil {
		t.Fatal("withMedia=true must bind a per-call media session")
	}
	_ = s.c.mediaSession().Close()
}

func TestCallRegistry_RegisterResolveRemove(t *testing.T) {
	t.Parallel()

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
