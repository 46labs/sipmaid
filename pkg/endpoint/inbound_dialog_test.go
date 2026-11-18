package endpoint

import (
	"testing"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/dialog"
)

// TestInboundDialogForkBranch: a request whose To-tag names another fork
// branch of the active dialog's call reaches that branch, not the active one.
func TestInboundDialogForkBranch(t *testing.T) {
	t.Parallel()

	m := dialog.NewManager()
	m.Set("call")
	m.Active().CaptureFromRequest("cid", "peer", "sip:peer@127.0.0.1", nil)
	a, _ := m.ResolveOrCreateBranch("call", "a", func() string { return "tagA" })
	a.SetLocalTag("tagA")
	b, _ := m.ResolveOrCreateBranch("call", "b", func() string { return "tagB" })
	b.SetLocalTag("tagB")
	m.Promote("call", "tagB")

	bye := func(toTag string) *sip.Request {
		req := sip.NewRequest(sip.BYE, sip.Uri{Scheme: "sip", Host: "127.0.0.1"})
		req.AppendHeader(sip.NewHeader("Call-ID", "cid"))
		req.AppendHeader(sip.NewHeader("From", "<sip:peer>;tag=peer"))
		req.AppendHeader(sip.NewHeader("To", "<sip:us>;tag="+toTag))
		return req
	}
	assert.Same(t, b, inboundDialog(m, bye("tagB")), "the active branch's own request")
	assert.Same(t, a, inboundDialog(m, bye("tagA")), "branch a's BYE while b is active")
}
