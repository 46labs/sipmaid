package assert

import (
	"testing"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestEvaluateIdentityValues: origid and spc take equals, present, and
// matches as a glob, as header values do.
func TestEvaluateIdentityValues(t *testing.T) {
	result := &types.STIRResult{Verified: true, Origid: "ba9e2cdf-7d62-4a3a-9d5b-3d8b3f6c4a12", SPC: "709J"}
	for _, tc := range []struct {
		subject string
		op      types.AssertOp
		value   string
		pass    bool
	}{
		{"spc", types.AssertEquals, "709J", true},
		{"spc", types.AssertEquals, "1234", false},
		{"spc", types.AssertPresent, "", true},
		{"spc", types.AssertMatches, "70*", true},
		{"spc", types.AssertMatches, "70", false},
		{"origid", types.AssertMatches, "ba9e2cdf-*", true},
		{"origid", types.AssertMatches, "7d62", false},
		{"spc", types.AssertContains, "70", false},
	} {
		r := EvaluateIdentity(types.AssertRule{Domain: types.AssertIdentity, Subject: tc.subject, Operator: tc.op, Value: tc.value}, result)
		if r.Passed != tc.pass {
			t.Errorf("identity.%s %s %q: passed %v, want %v (%s)", tc.subject, tc.op, tc.value, r.Passed, tc.pass, r.Error)
		}
	}
	if r := EvaluateIdentity(types.AssertRule{Subject: "spc", Operator: types.AssertPresent}, &types.STIRResult{}); r.Passed {
		t.Error("spc present passed with no SPC")
	}
}
