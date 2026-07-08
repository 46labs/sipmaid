package endpoint_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/endpoint"
)

// Cluster-5 #7 followup: sticky-SDP-mux state.
//
// The rtcp_mux_negotiated evaluator reads LocalNegotiatedSDP and
// RemoteNegotiatedSDP from the endpoint at check time. Both accessors
// must return the SDP body observed on the most recent SDP-bearing
// message on that side — NOT the absolute-most-recent body, because
// the ACK that follows the INVITE/200 O/A cycle carries no SDP and
// would clobber the mux marker if the runner read `LastSentBody` or
// `LastReceivedBody` directly.
//
// These tests pin the Mock stubs. The Diago sticky-ness is verified
// by an integration test in diago_integration_test.go (guarded by
// -tags=integration).

func TestMock_LocalNegotiatedSDP_DefensiveCopy(t *testing.T) {
	t.Parallel()
	m := endpoint.NewMock("uac")
	orig := []byte("v=0\r\nm=audio 5000 RTP/AVP 0\r\na=rtcp-mux\r\n")
	m.SetLocalNegotiatedSDP(orig)

	got := m.LocalNegotiatedSDP()
	require.Equal(t, orig, got)

	got[0] = 'X' // mutate
	assert.NotEqual(t, "X", string(m.LocalNegotiatedSDP()[:1]),
		"LocalNegotiatedSDP must return a defensive copy")
}

func TestMock_RemoteNegotiatedSDP_DefensiveCopy(t *testing.T) {
	t.Parallel()
	m := endpoint.NewMock("uac")
	orig := []byte("v=0\r\nm=audio 5002 RTP/AVP 0\r\na=rtcp-mux\r\n")
	m.SetRemoteNegotiatedSDP(orig)

	got := m.RemoteNegotiatedSDP()
	require.Equal(t, orig, got)

	got[0] = 'X'
	assert.NotEqual(t, "X", string(m.RemoteNegotiatedSDP()[:1]),
		"RemoteNegotiatedSDP must return a defensive copy")
}

func TestMock_NegotiatedSDP_Alias_Of_Remote(t *testing.T) {
	t.Parallel()
	// Backwards-compat: NegotiatedSDP() has historically returned the
	// "most recent SDP exchange" body which is set on receive paths in
	// diago.go. It's the REMOTE SDP. Keep as an alias of
	// RemoteNegotiatedSDP() so existing external callers don't break.
	m := endpoint.NewMock("uac")
	remote := []byte("v=0\r\nm=audio 5002 RTP/AVP 0\r\n")
	m.SetRemoteNegotiatedSDP(remote)
	assert.Equal(t, remote, m.NegotiatedSDP(),
		"NegotiatedSDP must alias RemoteNegotiatedSDP for back-compat")
}

func TestMock_NegotiatedSDP_LegacySetter_Sets_Remote(t *testing.T) {
	t.Parallel()
	// The pre-existing SetNegotiatedSDP setter is used by runner tests
	// that inject a "peer answer" body. It must remain a legal way to
	// prime the remote-side sticky field.
	m := endpoint.NewMock("uac")
	body := []byte("v=0\r\nm=audio 5002 RTP/AVP 0\r\na=rtcp-mux\r\n")
	m.SetNegotiatedSDP(body) // legacy setter
	assert.Equal(t, body, m.RemoteNegotiatedSDP())
	assert.Equal(t, body, m.NegotiatedSDP())
}
