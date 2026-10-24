package assert

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/types"
)

func TestSplitHeaderValues(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want []string
	}{
		{"", []string{}},
		{"<sip:a;lr>", []string{"<sip:a;lr>"}},
		{"<sip:a;lr>, <sip:b;lr>", []string{"<sip:a;lr>", "<sip:b;lr>"}},
		{`"Doe, John" <sip:j@x>, <sip:k@x>`, []string{`"Doe, John" <sip:j@x>`, "<sip:k@x>"}},
		{`"a \", b" <sip:j@x>`, []string{`"a \", b" <sip:j@x>`}},
		{"<sip:a@x;p=1,2>;index=1, <sip:b@x>", []string{"<sip:a@x;p=1,2>;index=1", "<sip:b@x>"}},
		{"INVITE, ACK,,BYE", []string{"INVITE", "ACK", "BYE"}},
	} {
		assert.Equal(t, tt.want, splitHeaderValues(tt.in), tt.in)
	}
}

func TestEvaluateHeaderCount(t *testing.T) {
	headers := map[string]string{
		"Record-Route":        "<sip:p1;lr>, <sip:p2;lr>",
		"Date":                "Sat, 13 Nov 2010 23:29:00 GMT",
		"WWW-Authenticate":    "Digest realm=\"a\", nonce=\"1\"\nDigest realm=\"b\", nonce=\"2\"",
		"X-Test":              "2",
		"X-Empty":             "",
		"P-Early-Media":       "sendrecv, inactive",
		"Authentication-Info": `nextnonce="n", qop=auth`,
	}
	for _, tt := range []struct {
		name, subject, value string
		pass                 bool
	}{
		{"two values", "Record-Route", "2", true},
		{"wrong count", "Record-Route", "1", false},
		{"case folds", "record-route", "2", true},
		{"absent counts zero", "History-Info", "0", true},
		{"absent is not one", "History-Info", "1", false},
		{"not an integer", "Record-Route", "two", false},
		{"non-list header's comma is not a separator", "Date", "1", true},
		{"non-list header counts rows", "WWW-Authenticate", "2", true},
		{"one value is not two", "X-Test", "2", false},
		{"an empty row is a value", "X-Empty", "1", true},
		{"extension list header splits", "P-Early-Media", "2", true},
		{"Authentication-Info is a list", "Authentication-Info", "2", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rule := types.AssertRule{Domain: types.AssertHeader, Subject: tt.subject, Operator: types.AssertCount, Value: tt.value}
			res := EvaluateHeader(rule, headers)
			assert.Equal(t, tt.pass, res.Passed, res.Error)
			if !res.Passed && res.Actual != "" {
				assert.NotEqual(t, tt.value, res.Actual, "Actual is the count observed")
			}
		})
	}
}

// TestEvaluateHeaderCaseInsensitive: a header sent in another case is found
// (RFC 3261 §7.3.1).
func TestEvaluateHeaderCaseInsensitive(t *testing.T) {
	headers := map[string]string{"x-ms-sbc": "46labs/PEE/1.0"}
	for _, op := range []types.AssertOp{types.AssertPresent, types.AssertEquals} {
		rule := types.AssertRule{Domain: types.AssertHeader, Subject: "X-MS-SBC", Operator: op, Value: "46labs/PEE/1.0"}
		assert.True(t, EvaluateHeader(rule, headers).Passed, op)
	}
	absent := types.AssertRule{Domain: types.AssertHeader, Subject: "X-MS-SBC", Operator: types.AssertAbsent}
	assert.False(t, EvaluateHeader(absent, headers).Passed)
}

// TestRURICount: count is a header operator, not a Request-URI one.
func TestRURICount(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertRURI, Subject: "Request-URI", Operator: types.AssertCount, Value: "1"}
	res := EvaluateHeader(rule, map[string]string{"Request-URI": "sip:a@b"})
	assert.False(t, res.Passed)
	assert.Contains(t, res.Error, "unsupported operator")
}

// TestHeaderOperators: each value operator passes on a match and fails on a
// miss.
func TestHeaderOperators(t *testing.T) {
	headers := map[string]string{"Server": "PEE/1.0"}
	for _, tt := range []struct {
		op    types.AssertOp
		value string
		pass  bool
	}{
		{types.AssertPresent, "", true},
		{types.AssertEquals, "PEE/1.0", true},
		{types.AssertEquals, "PEE", false},
		{types.AssertContains, "PEE", true},
		{types.AssertContains, "SBC", false},
		{types.AssertMatches, "PEE/*", true},
		{types.AssertMatches, "SBC/*", false},
		{types.AssertMatches, "[", false},
		{types.AssertFormat, `^PEE/[0-9.]+$`, true},
		{types.AssertFormat, `^SBC`, false},
		{types.AssertFormat, `(`, false},
		{types.AssertAbsent, "", false},
	} {
		rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Server", Operator: tt.op, Value: tt.value}
		res := EvaluateHeader(rule, headers)
		assert.Equal(t, tt.pass, res.Passed, "%s %q: %s", tt.op, tt.value, res.Error)
	}
}

func TestEvaluateHeaderExcludes(t *testing.T) {
	headers := map[string]string{
		"Supported":    "timer, 199,path",
		"Allow-Events": "talk, hold;x=1, conference",
		"Require":      "100rel",
		"X-Rows":       "a\nrefer",
		"Date":         "Sat, 13 Nov 2010 23:29:00 GMT",
	}
	for _, tt := range []struct {
		subject, token string
		pass           bool
	}{
		{"Supported", "100rel", true},
		{"supported", "199", false},
		{"Supported", "path", false},
		{"Allow-Events", "refer", true},
		{"Allow-Events", "hold", false},
		{"Allow-Events", "Hold", true},
		{"Require", "100rel", false},
		{"Require", "100", true},
		{"X-Rows", "refer", false},
		{"X-Missing", "refer", true},
		{"Date", "Sat", true},
	} {
		rule := types.AssertRule{Domain: types.AssertHeader, Subject: tt.subject, Operator: types.AssertExcludes, Value: tt.token}
		assert.Equal(t, tt.pass, EvaluateHeader(rule, headers).Passed, "%s excludes %s", tt.subject, tt.token)
	}
}

// TestEvaluateHeaderExcludesResolvedList: a value that resolved to a list
// fails instead of passing on anything.
func TestEvaluateHeaderExcludesResolvedList(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Supported", Operator: types.AssertExcludes, Value: "100rel, timer"}
	res := EvaluateHeader(rule, map[string]string{"Supported": "100rel"})
	assert.False(t, res.Passed)
	assert.Contains(t, res.Error, "one token")
	for _, v := range []string{`"100rel"`, "{tag}", "a=b"} {
		rule.Value = v
		assert.False(t, EvaluateHeader(rule, map[string]string{"Supported": "100rel"}).Passed, v)
	}
}

// TestExcludesTakesNoSelector: excludes reads every value, so a selector is
// refused rather than passing on an empty header.
func TestExcludesTakesNoSelector(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Supported[*]", Operator: types.AssertExcludes, Value: "100rel, timer"}
	assert.False(t, Supported(rule))
	assert.False(t, EvaluateHeader(rule, map[string]string{}).Passed)
}
