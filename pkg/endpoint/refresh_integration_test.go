//go:build integration

package endpoint

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// refreshFrom sends from uac an in-dialog method carrying body verbatim
// (nil: no body), as a session timer refresh does, and returns the 200's
// body; uas answers it without a step.
func refreshFrom(t *testing.T, ctx context.Context, uac *Diago, method string, body []byte) []byte {
	t.Helper()
	step := types.Step{From: "UAC", To: "UAS", Method: method, Type: types.StepTypeSend, SDP: &types.SDPConfig{Mode: types.SDPModeNone}}
	if body != nil {
		step.Body = string(body)
		step.Headers = map[string]string{"Content-Type": "application/sdp"}
	}
	require.NoError(t, uac.Send(ctx, step))
	_, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err, "the refresh is answered without a step")
	answer := uac.LastReceivedBody()
	if method == "INVITE" {
		require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	}
	return answer
}

// autoLog is d's logged messages marked Auto, as "dir method/status".
func autoLog(d *Diago) []string {
	var out []string
	for _, m := range d.MessageLog() {
		if !m.Auto {
			continue
		}
		what := m.Method
		if what == "" {
			what = strconv.Itoa(m.Status)
		}
		out = append(out, m.Direction+" "+what)
	}
	return out
}

// TestRefreshReInviteAnswered: a re-INVITE repeating the committed offer is
// answered 200 with an answer, its INVITE, 200 and ACK are kept from steps
// and the audit, and a later scripted re-INVITE still pairs by ordinal.
func TestRefreshReInviteAnswered(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})
	uas.AnswerRefreshes(true)
	offer := uas.RemoteNegotiatedSDP()

	answer := refreshFrom(t, ctx, uac, "INVITE", offer)
	require.Contains(t, string(answer), "m=audio ")
	require.Eventually(t, func() bool { return len(autoLog(uas)) == 3 }, 5*time.Second, 5*time.Millisecond)
	require.Equal(t, []string{"inbound INVITE", "outbound 200", "inbound ACK"}, autoLog(uas))
	require.Eventually(t, func() bool { return len(uas.AutoAnswered()) == 1 }, 5*time.Second, 5*time.Millisecond)
	require.NoError(t, uas.AutoAnswered()[0].Err)
	require.Equal(t, string(answer), string(uas.LocalNegotiatedSDP()), "the refresh's answer is the local description")

	// A repeated ACK is the refresh's too, never a step's.
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	require.Eventually(t, func() bool { return len(autoLog(uas)) == 4 }, 5*time.Second, 5*time.Millisecond)

	// A re-INVITE with a new o= version is the scenario's: published, and
	// the second INVITE by ordinal, the refresh not counted.
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, SDP: &types.SDPConfig{Direction: "sendonly"}}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE", ExpectedRequestOrdinal: 2, ExpectedRequestsSent: 2}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.Len(t, uas.AutoAnswered(), 1)
}

// TestRefreshUpdateAnswered: a bodyless UPDATE is answered 200 without a
// step and without a body.
func TestRefreshUpdateAnswered(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})
	uas.AnswerRefreshes(true)
	require.Empty(t, refreshFrom(t, ctx, uac, "UPDATE", nil))
	require.Equal(t, []string{"inbound UPDATE", "outbound 200"}, autoLog(uas))

	// An UPDATE whose body is not SDP is the scenario's.
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "UPDATE", Type: types.StepTypeSend,
		Body: "<presence/>", Headers: map[string]string{"Content-Type": "application/pidf+xml"}}))
	_, err := uas.Expect(ctx, types.Step{Method: "UPDATE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
}

// TestRefreshOffNotAnswered: without @session.refresh the request waits
// for a step.
func TestRefreshOffNotAnswered(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "UPDATE", Type: types.StepTypeSend}))
	_, err := uas.Expect(ctx, types.Step{Method: "UPDATE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.Empty(t, uas.AutoAnswered())
	// Unanswered, a bodyless UPDATE opens no offer; a re-INVITE does.
	require.Equal(t, 0, offersOut(uac))
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.Equal(t, 1, offersOut(uac))
}

func offersOut(d *Diago) int {
	d.currentCall.offerMu.Lock()
	defer d.currentCall.offerMu.Unlock()
	return d.currentCall.offersOut
}

// TestRefreshDuringSDESHold: a refresh of an a=inactive hold on an SDES
// call is answered inactive on the call's key.
func TestRefreshDuringSDESHold(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPairWith(t, ctx, types.Participant{SRTP: "sdes"}, types.Participant{SRTP: "sdes"})
	reInvite(t, ctx, uac, uas, types.Step{SDP: &types.SDPConfig{Direction: "inactive"}}, 200)
	held := uas.LastSentBody()
	uas.AnswerRefreshes(true)

	answer := refreshFrom(t, ctx, uac, "INVITE", uas.RemoteNegotiatedSDP())
	require.Contains(t, string(answer), "a=inactive")
	require.Equal(t, cryptoLine(held), cryptoLine(answer), "the hold's key")
	require.Eventually(t, func() bool { return len(uas.AutoAnswered()) == 1 }, 5*time.Second, 5*time.Millisecond)
}

func cryptoLine(body []byte) string {
	for _, l := range strings.Split(string(body), "\r\n") {
		if strings.HasPrefix(l, "a=crypto:") {
			return l
		}
	}
	return ""
}

// TestRefreshTowardUAC: the side that sent the INVITE answers a refresh
// from its peer, and a request whose tags are not the dialog's is left to
// the scenario.
func TestRefreshTowardUAC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})
	uac.AnswerRefreshes(true)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "UPDATE", Type: types.StepTypeSend}))
	_, err := uas.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.Equal(t, []string{"inbound UPDATE", "outbound 200"}, autoLog(uac))

	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "UPDATE", Type: types.StepTypeSend,
		Headers: map[string]string{"To": "<sip:UAC@127.0.0.1>;tag=stray"}}))
	_, err = uac.Expect(ctx, types.Step{Method: "UPDATE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err, "a request with stray tags is published")
}
