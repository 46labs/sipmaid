//go:build integration

package endpoint

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestDiago_LocalNegotiatedSDP_StickyAcrossACK pins the cluster-5 #7
// followup fix: after a full INVITE/200-OK/ACK cycle, the endpoint's
// LocalNegotiatedSDP() must return the SDP body carried on the INVITE
// (offer, from UAC's POV) or 200 OK (answer, from UAS's POV) — NOT
// the empty ACK body. Same invariant for RemoteNegotiatedSDP() on the
// receive side.
//
// The pre-fix code used LastSentBody()/LastReceivedBody() in the
// runner, which are overwritten by ACK and cause rtcp_mux_negotiated
// to false-fail with `local_offered=false remote_answered=false`.
func TestDiago_LocalNegotiatedSDP_StickyAcrossACK(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	p := newPair(t, ctx, established())
	uac, uas := p.UAC, p.UAS

	// After ACK, LastSentBody on UAC is the ACK (no SDP); LastSentBody
	// on UAS is the 200 OK (has SDP). The sticky accessors below must
	// give us the SDP-bearing body regardless of the direction.
	uacLocal := uac.LocalNegotiatedSDP()
	assert.True(t, bytes.HasPrefix(uacLocal, []byte("v=0")),
		"UAC LocalNegotiatedSDP must be the offer (v=0 body), not ACK; got %q", uacLocal)

	uacRemote := uac.RemoteNegotiatedSDP()
	assert.True(t, bytes.HasPrefix(uacRemote, []byte("v=0")),
		"UAC RemoteNegotiatedSDP must be the peer's answer (v=0 body); got %q", uacRemote)

	uasLocal := uas.LocalNegotiatedSDP()
	assert.True(t, bytes.HasPrefix(uasLocal, []byte("v=0")),
		"UAS LocalNegotiatedSDP must be the answer body it sent (v=0); got %q", uasLocal)

	uasRemote := uas.RemoteNegotiatedSDP()
	assert.True(t, bytes.HasPrefix(uasRemote, []byte("v=0")),
		"UAS RemoteNegotiatedSDP must be the offer it received (v=0); got %q", uasRemote)
}
