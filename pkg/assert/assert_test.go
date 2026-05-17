package assert

import (
	"testing"

	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
)

func TestHeaderPresent(t *testing.T) {
	headers := map[string]string{"Contact": "<sip:foo@bar.com>"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertPresent}
	r := EvaluateHeader(rule, headers)
	assert.True(t, r.Passed)
}

func TestHeaderAbsent(t *testing.T) {
	headers := map[string]string{"Contact": "<sip:foo@bar.com>"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "X-Custom", Operator: types.AssertAbsent}
	r := EvaluateHeader(rule, headers)
	assert.True(t, r.Passed)
}

func TestHeaderAbsentFails(t *testing.T) {
	headers := map[string]string{"Contact": "<sip:foo@bar.com>"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertAbsent}
	r := EvaluateHeader(rule, headers)
	assert.False(t, r.Passed)
}

func TestHeaderMatches(t *testing.T) {
	headers := map[string]string{"Contact": "<sip:foo@unprotected.dallas.sbc.peeredge.test:5061>"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertMatches, Value: "*.dallas.sbc.peeredge.test*"}
	r := EvaluateHeader(rule, headers)
	assert.True(t, r.Passed, "actual: %s, error: %s", r.Actual, r.Error)
}

func TestHeaderContains(t *testing.T) {
	headers := map[string]string{"Via": "SIP/2.0/TLS 10.0.0.1:5061;branch=z9hG4bK776"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Via", Operator: types.AssertContains, Value: "TLS"}
	r := EvaluateHeader(rule, headers)
	assert.True(t, r.Passed)
}

func TestHeaderEquals(t *testing.T) {
	headers := map[string]string{"X-MS-SBC": "46labs/PEE/1.0.0"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "X-MS-SBC", Operator: types.AssertEquals, Value: "46labs/PEE/1.0.0"}
	r := EvaluateHeader(rule, headers)
	assert.True(t, r.Passed)
}

func TestHeaderMissing(t *testing.T) {
	headers := map[string]string{}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertPresent}
	r := EvaluateHeader(rule, headers)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "not present")
}

func TestAllowContains(t *testing.T) {
	allow := "INVITE, ACK, BYE, CANCEL, REFER, NOTIFY"
	rule := types.AssertRule{Domain: types.AssertAllow, Operator: types.AssertContains, Value: "REFER, NOTIFY"}
	r := EvaluateAllow(rule, allow)
	assert.True(t, r.Passed)
}

func TestAllowAbsent(t *testing.T) {
	allow := "INVITE, ACK, BYE, CANCEL, NOTIFY"
	rule := types.AssertRule{Domain: types.AssertAllow, Operator: types.AssertAbsent, Value: "REFER"}
	r := EvaluateAllow(rule, allow)
	assert.True(t, r.Passed)
}

func TestAllowContainsFails(t *testing.T) {
	allow := "INVITE, ACK, BYE, CANCEL"
	rule := types.AssertRule{Domain: types.AssertAllow, Operator: types.AssertContains, Value: "REFER, NOTIFY"}
	r := EvaluateAllow(rule, allow)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "REFER")
}

func TestSDPCryptoPresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/SAVP 0\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:key\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "crypto", Operator: types.AssertEquals, Value: "AES_CM_128_HMAC_SHA1_80"}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPDirectionInactive(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=inactive\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "direction", Operator: types.AssertEquals, Value: "inactive"}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPRtcpMuxPresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtcp-mux\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "rtcp-mux", Operator: types.AssertPresent}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPCodecPresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0 8\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "codec", Operator: types.AssertContains, Value: "PCMU"}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPCodecAbsent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0 8\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "codec", Operator: types.AssertAbsent, Value: "G729"}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPTelephoneEvent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0 101\r\na=rtpmap:101 telephone-event/8000\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "telephone-event", Operator: types.AssertRange, Value: "96-127"}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s, actual: %s", r.Error, r.Actual)
}

func TestSDPProfile(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/SAVP 0\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "profile", Operator: types.AssertEquals, Value: "RTP/SAVP"}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPNoBody(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "crypto", Operator: types.AssertPresent}
	r := EvaluateSDP(rule, nil)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "no SDP body")
}

func TestSDPComfortNoisePresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0 13\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:13 CN/8000\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "cn", Operator: types.AssertPresent}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPIceUfragPresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=ice-ufrag:abcd1234\r\na=ice-pwd:secret\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "ice-ufrag", Operator: types.AssertPresent}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPIcePwdPresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=ice-ufrag:abcd1234\r\na=ice-pwd:secret\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "ice-pwd", Operator: types.AssertPresent}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPCandidatePresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=candidate:1 1 UDP 2130706431 10.0.0.1 49170 typ host\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "candidate", Operator: types.AssertPresent}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPCandidateAbsent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "candidate", Operator: types.AssertAbsent}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestBodyTypeEquals(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertBody, Subject: "type", Operator: types.AssertEquals, Value: "message/sipfrag"}
	r := EvaluateBody(rule, "message/sipfrag", "SIP/2.0 200 OK")
	assert.True(t, r.Passed)
}

func TestBodyContentContains(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertBody, Subject: "content", Operator: types.AssertContains, Value: "200 OK"}
	r := EvaluateBody(rule, "message/sipfrag", "SIP/2.0 200 OK")
	assert.True(t, r.Passed)
}

func TestBodyContentContainsFails(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertBody, Subject: "content", Operator: types.AssertContains, Value: "200 OK"}
	r := EvaluateBody(rule, "message/sipfrag", "SIP/2.0 100 Trying")
	assert.False(t, r.Passed)
}

func TestHeaderFormat(t *testing.T) {
	headers := map[string]string{"X-MS-SBC": "46labs/PEE/1.0.0"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "X-MS-SBC", Operator: types.AssertFormat, Value: `^[^/]+/[^/]+/[^/]+$`}
	r := EvaluateHeader(rule, headers)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestHeaderFormatFails(t *testing.T) {
	headers := map[string]string{"X-MS-SBC": "invalid"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "X-MS-SBC", Operator: types.AssertFormat, Value: `^[^/]+/[^/]+/[^/]+$`}
	r := EvaluateHeader(rule, headers)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "does not match format")
}

func TestHeaderFormatMissing(t *testing.T) {
	headers := map[string]string{}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "X-MS-SBC", Operator: types.AssertFormat, Value: `^[^/]+/[^/]+/[^/]+$`}
	r := EvaluateHeader(rule, headers)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "not present")
}
