//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestNon2xxACKRequestURI: sipgo's transaction ACKs a rejected INVITE with
// the INVITE's Request-URI (RFC 3261 §17.1.1.3). The ACK step records that
// ACK, not the in-dialog URI a tagged provisional's Contact would give it,
// nor the step's own headers.
func TestNon2xxACKRequestURI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	uacAddr, uasAddr := freeUDPPort(t), freeUDPPort(t)
	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(string) string { return uacAddr })
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	t.Cleanup(func() { _ = uas.Stop() })
	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return uasAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	t.Cleanup(func() { _ = uac.Stop() })

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	invite := uac.LastRequestURI(true)
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE",
		Headers: map[string]string{"Contact": "<sip:elsewhere@" + uasAddr + ">"}}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 486, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 486, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend,
		Headers: map[string]string{"X-Scripted": "never sent"}}))
	require.Equal(t, invite, uac.LastRequestURI(true), "the ACK on the wire repeats the INVITE's Request-URI")

	// What the UAC records as sent is the ACK the UAS got, not the scripted one.
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.Equal(t, uas.LastReceivedHeaders(), uac.LastSentHeaders())
	require.NotContains(t, uac.LastSentHeaders(), "X-Scripted")
}
