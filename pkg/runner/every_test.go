package runner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

type loggedMock struct {
	*endpoint.Mock
	log []endpoint.LoggedMessage
}

func (m loggedMock) MessageLog() []endpoint.LoggedMessage { return m.log }

func TestMatchesEvery(t *testing.T) {
	t.Parallel()

	invite := endpoint.LoggedMessage{Direction: "inbound", Method: "INVITE"}
	ok200 := endpoint.LoggedMessage{Direction: "inbound", Status: 200}
	ringing := endpoint.LoggedMessage{Direction: "inbound", Status: 180}
	for _, tt := range []struct {
		filter []string
		m      endpoint.LoggedMessage
		want   bool
	}{
		{[]string{"invite"}, invite, true},
		{[]string{"BYE"}, invite, false},
		{[]string{"requests"}, invite, true},
		{[]string{"requests"}, ok200, false},
		{[]string{"responses"}, ok200, true},
		{[]string{"2xx"}, ok200, true},
		{[]string{"2xx"}, ringing, false},
		{[]string{"180"}, ringing, true},
		{[]string{"BYE", "1xx"}, ringing, true},
	} {
		assert.Equal(t, tt.want, matchesEvery(tt.filter, tt.m), "%v %+v", tt.filter, tt.m)
	}
}

func TestEvaluateEvery(t *testing.T) {
	t.Parallel()

	msg := func(method string, status int, contact string) endpoint.LoggedMessage {
		return endpoint.LoggedMessage{Direction: "inbound", Method: method, Status: status, RequestURI: "sip:+15551234567@sbc.example.com",
			Headers: map[string]string{"Contact": contact, "X-MS-SBC": "46labs/PEE/1"}}
	}
	uac := loggedMock{Mock: endpoint.NewMock("UAC"), log: []endpoint.LoggedMessage{
		msg("", 100, ""), msg("", 200, "<sip:a@sbc.example.com>"),
		{Direction: "outbound", Method: "ACK"},
	}}
	uas := loggedMock{Mock: endpoint.NewMock("UAS"), log: []endpoint.LoggedMessage{
		msg("INVITE", 0, "<sip:b@10.0.0.1>"), msg("BYE", 0, "<sip:b@sbc.example.com>"),
	}}
	run := func(rule types.EveryAssertion) report.AssertionResult {
		r := New(&types.TestDefinition{Every: []types.EveryAssertion{rule}}, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil)
		out := r.evaluateEvery()
		require.Len(t, out, 1)
		return out[0]
	}
	host := types.AssertRule{Domain: types.AssertHeader, Subject: "Contact[*].host", Operator: types.AssertEquals, Value: "sbc.example.com"}

	res := run(types.EveryAssertion{Filter: []string{"responses"}, Rule: host}).Result
	assert.True(t, res.Passed, res.Error)
	assert.Equal(t, "2 message(s)", res.Actual)

	res = run(types.EveryAssertion{Filter: []string{"requests"}, Rule: host}).Result
	assert.False(t, res.Passed)
	assert.Contains(t, res.Error, "UAS message 1 (INVITE)")

	res = run(types.EveryAssertion{At: "UAC", Filter: []string{"requests"}, Rule: host}).Result
	assert.False(t, res.Passed, "at= limits the messages: UAC received no request")
	assert.Contains(t, res.Error, "no received message matched")

	ruri := types.AssertRule{Domain: types.AssertRURI, Subject: "Request-URI.user", Operator: types.AssertFormat, Value: `^\+1`}
	assert.True(t, run(types.EveryAssertion{Filter: []string{"INVITE"}, Rule: ruri}).Result.Passed)
	assert.False(t, run(types.EveryAssertion{Filter: []string{"200"}, Rule: ruri}).Result.Passed, "a response has no Request-URI")

	vars := variables.New()
	vars.Set("sbc", "sbc.example.com")
	r := New(&types.TestDefinition{Every: []types.EveryAssertion{{Filter: []string{"responses"},
		Rule: types.AssertRule{Domain: types.AssertHeader, Subject: "Contact[*].host", Operator: types.AssertEquals, Value: "{sbc}"}}}},
		map[string]endpoint.Endpoint{"UAC": uac}, vars)
	assert.True(t, r.evaluateEvery()[0].Result.Passed, "scenario variables resolve")

	unlogged := loggedMock{Mock: endpoint.NewMock("UAC"), log: []endpoint.LoggedMessage{{Direction: "inbound", Status: 200}}}
	r = New(&types.TestDefinition{Every: []types.EveryAssertion{{Filter: []string{"200"},
		Rule: types.AssertRule{Domain: types.AssertHeader, Subject: "X-A", Operator: types.AssertAbsent}}}},
		map[string]endpoint.Endpoint{"UAC": unlogged}, nil)
	assert.False(t, r.evaluateEvery()[0].Result.Passed, "a message without logged headers is not judged")

	ref := types.AssertRule{Domain: types.AssertHeader, Subject: "X-MS-SBC", Operator: types.AssertEquals, Value: "{msg.X-MS-SBC}"}
	assert.True(t, run(types.EveryAssertion{Filter: []string{"requests"}, Rule: ref}).Result.Passed, "references resolve per message")
	assert.Equal(t, -1, run(types.EveryAssertion{Filter: []string{"requests"}, Rule: ref}).StepIndex)
}
