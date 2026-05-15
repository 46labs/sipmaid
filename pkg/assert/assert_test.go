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
