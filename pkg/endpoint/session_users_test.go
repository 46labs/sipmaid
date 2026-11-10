package endpoint

import (
	"testing"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newInviteWithUsers(fromUser, toUser, callID string) *sip.Request {
	req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", User: toUser, Host: "dut"})
	req.AppendHeader(&sip.FromHeader{Address: sip.Uri{Scheme: "sip", User: fromUser, Host: "caller"}, Params: sip.NewParams()})
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: toUser, Host: "dut"}, Params: sip.NewParams()})
	req.AppendHeader(sip.NewHeader("Call-ID", callID))
	return req
}

func TestServerCreateCallSeedsInviteUsers(t *testing.T) {
	t.Parallel()

	d := NewDiago("UAS")

	got := make(chan [2]string, 1)
	d.OnNewCall(func(s *Session) {
		from, to := s.InitialInviteUsers()
		got <- [2]string{from, to}
	})

	c := d.serverCreateCall(newInviteWithUsers("+15551234567", "+18005559999", "cid-seed"))
	require.NotNil(t, c)

	// The responder reads the same values through its Session as the call holds.
	assert.Equal(t, "+15551234567", c.initialFromUser)
	assert.Equal(t, "+18005559999", c.initialToUser)

	select {
	case users := <-got:
		assert.Equal(t, "+15551234567", users[0])
		assert.Equal(t, "+18005559999", users[1])
	case <-t.Context().Done():
		t.Fatal("new-call handler never ran")
	}
}

// sip.Uri.User is a plain string, empty for a URI with no userinfo part
// (sip:host). It must come back empty rather than be invented, so the caller can
// tell "no number here" from a real one.
func TestServerCreateCallUserlessURI(t *testing.T) {
	t.Parallel()

	d := NewDiago("UAS")
	req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", Host: "dut"})
	req.AppendHeader(&sip.FromHeader{Address: sip.Uri{Scheme: "sip", Host: "caller"}, Params: sip.NewParams()})
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", Host: "dut"}, Params: sip.NewParams()})
	req.AppendHeader(sip.NewHeader("Call-ID", "cid-userless"))

	c := d.serverCreateCall(req)
	require.NotNil(t, c)
	assert.Empty(t, c.initialFromUser)
	assert.Empty(t, c.initialToUser)
}

// A client-created call has no inbound INVITE to seed from, so both are empty
// and the benchmark's per-call vars (not these) supply the UAC's numbers.
func TestOpenCallHasNoInviteUsers(t *testing.T) {
	t.Parallel()

	d := NewDiago("UAC")
	from, to := d.OpenCall("default", false).InitialInviteUsers()
	assert.Empty(t, from)
	assert.Empty(t, to)
}
