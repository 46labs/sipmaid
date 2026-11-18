package assert

import (
	"crypto/tls"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/types"
)

var allOps = []types.AssertOp{types.AssertPresent, types.AssertAbsent, types.AssertMatches, types.AssertContains,
	types.AssertEquals, types.AssertFormat, types.AssertStable, types.AssertRange, types.AssertCount, types.AssertExcludes,
	types.AssertSame, types.AssertNext}

const fullSDP = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n" +
	"m=audio 4000 RTP/SAVP 0 13 101\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:13 CN/8000\r\na=rtpmap:101 telephone-event/8000\r\n" +
	"a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:abc\r\na=rtcp-mux\r\na=ice-ufrag:u\r\na=ice-pwd:p\r\na=candidate:1 1 udp 1 127.0.0.1 4000 typ host\r\na=sendrecv\r\n" +
	"m=video 0 RTP/AVP 96\r\na=rtpmap:96 VP8/90000\r\n"

// bareSDP has none of the attributes the SDP subjects look for.
const bareSDP = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 0\r\n"

// TestSupportedAgreesWithEvaluators runs every covered subject against every
// operator, on an input where its target is there and one where it is not:
// the table must list exactly the operators its evaluator accepts on both.
func TestSupportedAgreesWithEvaluators(t *testing.T) {
	for _, full := range []bool{true, false} {
		sdpBody, headers, allow, body := fullSDP, map[string]string{"X-Test": "v"}, "INVITE, ACK", "x"
		tlsState := &tls.ConnectionState{Version: tls.VersionTLS13, CipherSuite: tls.TLS_AES_128_GCM_SHA256, ServerName: "dut"}
		stir := &types.STIRResult{Verified: true, Attest: "A", Origid: "id"}
		if !full {
			sdpBody, headers, allow, body = bareSDP, map[string]string{}, "", ""
			tlsState, stir = &tls.ConnectionState{}, &types.STIRResult{}
		}
		eval := map[types.AssertDomain]func(types.AssertRule) Result{
			types.AssertHeader:   func(r types.AssertRule) Result { return EvaluateHeader(r, headers) },
			types.AssertRURI:     func(r types.AssertRule) Result { return EvaluateHeader(r, headers) },
			types.AssertReason:   func(r types.AssertRule) Result { return EvaluateHeader(r, headers) },
			types.AssertAllow:    func(r types.AssertRule) Result { return EvaluateAllow(r, allow) },
			types.AssertBody:     func(r types.AssertRule) Result { return EvaluateBody(r, "application/sdp", body) },
			types.AssertSDP:      func(r types.AssertRule) Result { return EvaluateSDP(r, []byte(sdpBody)) },
			types.AssertTLS:      func(r types.AssertRule) Result { return EvaluateTLS(r, tlsState) },
			types.AssertIdentity: func(r types.AssertRule) Result { return EvaluateIdentity(r, stir) },
		}
		mpType := "multipart/mixed; boundary=b"
		mpBody := "--b\r\nContent-Type: application/sdp\r\nContent-ID: x\r\n\r\nv=0\r\n--b--\r\n"
		if !full {
			mpType, mpBody = "application/sdp", "v=0\r\n"
		}
		for _, shape := range []types.AssertRule{
			{Domain: types.AssertBody, Subject: "parts"},
			{Domain: types.AssertBody, Subject: "content", Selector: "application/sdp"},
			{Domain: types.AssertBody, Subject: "header:Content-ID", Selector: "application/sdp"},
		} {
			for _, op := range allOps {
				rule := shape
				rule.Operator, rule.Value = op, "1"
				res := EvaluateBody(rule, mpType, mpBody)
				unsupported := strings.Contains(res.Error, "unsupported operator")
				assert.Equal(t, !unsupported, Supported(rule), "full=%v body %s/%s %s: evaluator says %q", full, rule.Subject, rule.Selector, op, res.Error)
			}
		}
		for domain, subjects := range supportedOps {
			for subject := range subjects {
				if subject == "" {
					subject = "X-Test"
				}
				for _, op := range allOps {
					rule := types.AssertRule{Domain: domain, Subject: subject, Operator: op, Value: "1"}
					res := eval[domain](rule)
					unsupported := strings.Contains(res.Error, "unsupported operator")
					assert.Equal(t, !unsupported, Supported(rule), "full=%v %s.%s %s: evaluator says %q", full, domain, subject, op, res.Error)
				}
			}
		}
	}
}

// TestTelephoneEventAbsent: passes with no telephone-event mapped, fails as
// an assertion (not an unsupported operator) with one mapped.
func TestTelephoneEventAbsent(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "telephone-event", Operator: types.AssertAbsent}
	assert.True(t, EvaluateSDP(rule, []byte(bareSDP)).Passed)
	res := EvaluateSDP(rule, []byte(fullSDP))
	assert.False(t, res.Passed)
	assert.Equal(t, "telephone-event present but expected absent", res.Error)
}
