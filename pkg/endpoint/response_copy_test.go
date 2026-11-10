package endpoint

import (
	"testing"

	"github.com/emiago/sipgo/sip"
)

// TestResponseKeyOf: a retransmission keys as its original; a response
// from another fork (To-tag) or a new reliable 1xx (RSeq) keys apart. Two
// unreliable 1xx with one status and To-tag share a key, the limit the
// README states.
func TestResponseKeyOf(t *testing.T) {
	t.Parallel()

	invite := sip.NewRequest(sip.INVITE, sip.Uri{User: "uas", Host: "127.0.0.1"})
	invite.AppendHeader(&sip.ViaHeader{ProtocolName: "SIP", ProtocolVersion: "2.0", Transport: "UDP", Host: "127.0.0.1", Port: 5060,
		Params: params("branch", "z9hG4bK.key")})
	invite.AppendHeader(&sip.FromHeader{Address: sip.Uri{User: "uac", Host: "127.0.0.1"}, Params: params("tag", "from")})
	invite.AppendHeader(&sip.ToHeader{Address: sip.Uri{User: "uas", Host: "127.0.0.1"}, Params: sip.NewParams()})
	invite.AppendHeader(sip.NewHeader("Call-ID", "key@test"))
	invite.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: sip.INVITE})

	response := func(status int, tag, rseq string, body []byte) *sip.Response {
		res := sip.NewResponseFromRequest(invite, status, "", body)
		if tag != "" {
			res.To().Params.Add("tag", tag)
		}
		if rseq != "" {
			res.AppendHeader(sip.NewHeader("Require", "100rel"))
			res.AppendHeader(sip.NewHeader("RSeq", rseq))
		}
		return res
	}
	sdp := []byte("v=0\r\n")
	for _, tc := range []struct {
		name string
		a, b *sip.Response
		same bool
	}{
		{"a 2xx retransmission", response(200, "a", "", sdp), response(200, "a", "", sdp), true},
		{"forked 2xx", response(200, "a", "", sdp), response(200, "b", "", sdp), false},
		{"1xx and final", response(183, "a", "", nil), response(200, "a", "", nil), false},
		{"a reliable 1xx retransmission", response(183, "a", "7", sdp), response(183, "a", "7", sdp), true},
		{"two reliable 1xx", response(183, "a", "7", nil), response(183, "a", "8", sdp), false},
		{"two unreliable 1xx", response(183, "a", "", nil), response(183, "a", "", sdp), true},
	} {
		if got := responseKeyOf(tc.a) == responseKeyOf(tc.b); got != tc.same {
			t.Errorf("%s: same key %v, want %v (%+v, %+v)", tc.name, got, tc.same, responseKeyOf(tc.a), responseKeyOf(tc.b))
		}
	}
}

func params(k, v string) sip.HeaderParams {
	p := sip.NewParams()
	p.Add(k, v)
	return p
}
