package runner

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// TestEvaluateRURI: a controlled sender's last sent Request-URI, else the
// controlled receiver's last received, and none on a response.
func TestEvaluateRURI(t *testing.T) {
	uac, uas := endpoint.NewMock("UAC"), endpoint.NewMock("UAS")
	uac.SetLastRequestURI(true, "sip:target@dut")
	uas.SetLastRequestURI(false, "sip:+18005551234@uas")
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, variables.New())
	rule := func(op types.AssertOp, v string) types.AssertRule {
		return types.AssertRule{Domain: types.AssertRURI, Subject: "Request-URI", Operator: op, Value: v}
	}
	tests := []struct {
		name string
		step types.Step
		rule types.AssertRule
		pass bool
	}{
		{"received at a controlled receiver", types.Step{From: "DUT", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}, rule(types.AssertEquals, "sip:+18005551234@uas"), true},
		{"wrong value fails", types.Step{From: "DUT", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}, rule(types.AssertContains, "anonymous"), false},
		{"sent toward the DUT", types.Step{From: "UAC", To: "DUT", Method: "INVITE", Type: types.StepTypeSend}, rule(types.AssertEquals, "sip:target@dut"), true},
		{"both controlled reads the sender", types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}, rule(types.AssertEquals, "sip:target@dut"), true},
		{"a response has none", types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}, rule(types.AssertPresent, ""), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.pass, r.evaluateRURI(tc.step, tc.rule).Passed)
		})
	}
}
