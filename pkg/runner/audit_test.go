package runner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
)

// loggedEndpoint is a Mock with a fixed message log.
type loggedEndpoint struct {
	*endpoint.Mock
	log []endpoint.LoggedMessage
}

func (e loggedEndpoint) MessageLog() []endpoint.LoggedMessage { return e.log }

// TestAuditMessages: a 100 Trying no step scripts is the transaction's own
// (RFC 3261 §17.2.1) and passes the audit; an extra message is named by
// kind, not by its place in the log.
func TestAuditMessages(t *testing.T) {
	out := func(method string) endpoint.LoggedMessage {
		return endpoint.LoggedMessage{Direction: "outbound", Method: method}
	}
	in := func(status int, cseq string) endpoint.LoggedMessage {
		return endpoint.LoggedMessage{Direction: "inbound", Status: status, CSeq: cseq}
	}
	call := []types.Step{
		{Type: types.StepTypeSend, From: "UAC", To: "UAS", Method: "INVITE"},
		{Type: types.StepTypeResponse, From: "UAS", To: "UAC", StatusCode: 200},
		{Type: types.StepTypeSend, From: "UAC", To: "UAS", Method: "ACK"},
		{Type: types.StepTypeSend, From: "UAC", To: "UAS", Method: "BYE"},
		{Type: types.StepTypeResponse, From: "UAS", To: "UAC", StatusCode: 200},
	}
	trying := types.Step{Type: types.StepTypeResponse, From: "UAS", To: "UAC", StatusCode: 100}
	scripted := append([]types.Step{call[0], trying}, call[1:]...)

	for _, tc := range []struct {
		name  string
		steps []types.Step
		log   []endpoint.LoggedMessage
		err   string
	}{
		{name: "an unscripted 100 passes", steps: call,
			log: []endpoint.LoggedMessage{out("INVITE"), in(100, "1 INVITE"), in(200, "1 INVITE"), out("ACK"), out("BYE"), in(200, "2 BYE")}},
		{name: "a scripted 100 counts", steps: scripted,
			log: []endpoint.LoggedMessage{out("INVITE"), in(100, "1 INVITE"), in(200, "1 INVITE"), out("ACK"), out("BYE"), in(200, "2 BYE")}},
		{name: "a second 100 beyond the scripted one passes", steps: scripted,
			log: []endpoint.LoggedMessage{out("INVITE"), in(100, "1 INVITE"), in(100, "1 INVITE"), in(200, "1 INVITE"), out("ACK"), out("BYE"), in(200, "2 BYE")}},
		{name: "a scripted 100 that never came fails", steps: scripted,
			log: []endpoint.LoggedMessage{out("INVITE"), in(200, "1 INVITE"), out("ACK"), out("BYE"), in(200, "2 BYE")},
			err: "UAC: expected 6 messages, got 5 (unexpected: [])"},
		{name: "a 100 to a BYE is not the transaction's own", steps: call,
			log: []endpoint.LoggedMessage{out("INVITE"), in(200, "1 INVITE"), out("ACK"), out("BYE"), in(100, "2 BYE"), in(200, "2 BYE")},
			err: "UAC: expected 5 messages, got 6 (unexpected: [inbound 100 (CSeq 2 BYE)])"},
		{name: "an extra message does not stand in for a missing one", steps: call,
			log: []endpoint.LoggedMessage{out("INVITE"), in(100, "1 INVITE"), in(183, "1 INVITE"), out("ACK"), out("BYE"), in(200, "2 BYE")},
			err: "UAC: expected 5 messages, got 5 (unexpected: [inbound 183 (CSeq 1 INVITE)])"},
		{name: "an extra 180 is named, not the last message", steps: call,
			log: []endpoint.LoggedMessage{out("INVITE"), in(180, "1 INVITE"), in(200, "1 INVITE"), out("ACK"), out("BYE"), in(200, "2 BYE")},
			err: "UAC: expected 5 messages, got 6 (unexpected: [inbound 180 (CSeq 1 INVITE)])"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &Runner{
				td:        &types.TestDefinition{Steps: tc.steps},
				endpoints: map[string]endpoint.Endpoint{"UAC": loggedEndpoint{endpoint.NewMock("UAC"), tc.log}},
			}
			err := r.auditMessages()
			if tc.err == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.err)
		})
	}
}
