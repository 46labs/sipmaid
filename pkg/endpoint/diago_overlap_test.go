package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestOverlappingReInvite: a re-INVITE sent while another is open (RFC 3261
// §14.2), answered by paired ordinal as the runner does. The 500 reaches the
// newer, the 200 the older, whose ACK (and delayed-offer answer) follows.
func TestOverlappingReInvite(t *testing.T) {
	t.Parallel()

	for _, delayed := range []bool{false, true} {
		t.Run(map[bool]string{false: "early offer", true: "delayed offer"}[delayed], func(t *testing.T) {
			testOverlappingReInvite(t, delayed)
		})
	}
}

func testOverlappingReInvite(t *testing.T, delayed bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(string) string { return uacAddr })
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return uasAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	send := func(method string, sdp *types.SDPConfig) {
		t.Helper()
		require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: method, Type: types.StepTypeSend, SDP: sdp}))
	}
	respond := func(status, ordinal, sent int, wantCSeq string) {
		t.Helper()
		require.NoError(t, uas.Send(ctx, types.Step{
			From: "UAS", To: "UAC", StatusCode: status, Type: types.StepTypeResponse,
			ExpectedCSeqMethod: "INVITE", ExpectedRequestOrdinal: ordinal, ExpectedRequestsSent: sent,
		}))
		_, err := uac.Expect(ctx, types.Step{StatusCode: status, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"}, 5*time.Second)
		require.NoError(t, err)
		require.Equal(t, wantCSeq, uac.LastReceivedHeaders()["CSeq"])
	}

	send("INVITE", nil)
	respond(200, 1, 1, "1 INVITE")
	send("ACK", nil)

	var first *types.SDPConfig
	if delayed {
		first = &types.SDPConfig{Mode: types.SDPModeDelayed}
	}
	send("INVITE", first)
	send("INVITE", nil)
	respond(500, 3, 3, "3 INVITE")
	send("ACK", nil)
	for name, d := range map[string]*Diago{"UAC": uac, "UAS": uas} {
		require.Equal(t, dialog.PhaseUpdating, d.DialogManager().Active().CurrentPhase(),
			"%s: the overlapping re-INVITE's 500 must not resolve the open update", name)
	}

	respond(200, 2, 3, "2 INVITE")
	if delayed {
		require.NotEmpty(t, uac.LastReceivedBody(), "the 200 to the bodyless re-INVITE carries the offer")
	}
	send("ACK", nil)
	require.Equal(t, "2 ACK", uac.LastSentHeaders()["CSeq"])
	if delayed {
		require.NotEmpty(t, uac.LastSentBody(), "the ACK carries the answer")
	}
	for name, d := range map[string]*Diago{"UAC": uac, "UAS": uas} {
		require.Equal(t, dialog.PhaseAnswered, d.DialogManager().Active().CurrentPhase(), name)
	}
}

// TestCancelAfterOverlappingReInvite: once the overlapping re-INVITE has its
// final, a CANCEL targets the re-INVITE still open, not the one answered.
func TestCancelAfterOverlappingReInvite(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(string) string { return uacAddr })
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return uasAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	send := func(method string) {
		t.Helper()
		require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: method, Type: types.StepTypeSend}))
	}
	respond := func(status int, method string, ordinal, sent int) {
		t.Helper()
		require.NoError(t, uas.Send(ctx, types.Step{
			From: "UAS", To: "UAC", StatusCode: status, Type: types.StepTypeResponse,
			ExpectedCSeqMethod: method, ExpectedRequestOrdinal: ordinal, ExpectedRequestsSent: sent,
		}))
		_, err := uac.Expect(ctx, types.Step{StatusCode: status, Type: types.StepTypeResponse, ExpectedCSeqMethod: method}, 5*time.Second)
		require.NoError(t, err)
	}

	send("INVITE")
	respond(200, "INVITE", 1, 1)
	send("ACK")

	send("INVITE")
	respond(180, "INVITE", 2, 2)
	send("INVITE")
	respond(500, "INVITE", 3, 3)
	send("ACK")

	send("CANCEL")
	require.Equal(t, "2 CANCEL", uac.LastSentHeaders()["CSeq"], "CANCEL targets the open re-INVITE")
	respond(200, "CANCEL", 1, 1)
	respond(487, "INVITE", 2, 3)
	require.Equal(t, "2 INVITE", uac.LastReceivedHeaders()["CSeq"])
	send("ACK")
}

// TestOverlapRejectedAfterOwner: the open re-INVITE gets its 200 before the
// overlapping one gets its 500. The 500 must leave both dialogs established.
func TestOverlapRejectedAfterOwner(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(string) string { return uacAddr })
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return uasAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	send := func(method string) {
		t.Helper()
		require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: method, Type: types.StepTypeSend}))
	}
	respond := func(status, ordinal, sent int, wantCSeq string) {
		t.Helper()
		require.NoError(t, uas.Send(ctx, types.Step{
			From: "UAS", To: "UAC", StatusCode: status, Type: types.StepTypeResponse,
			ExpectedCSeqMethod: "INVITE", ExpectedRequestOrdinal: ordinal, ExpectedRequestsSent: sent,
		}))
		_, err := uac.Expect(ctx, types.Step{StatusCode: status, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"}, 5*time.Second)
		require.NoError(t, err)
		require.Equal(t, wantCSeq, uac.LastReceivedHeaders()["CSeq"])
	}

	send("INVITE")
	respond(200, 1, 1, "1 INVITE")
	send("ACK")

	send("INVITE")
	send("INVITE")
	respond(200, 2, 3, "2 INVITE")
	respond(500, 3, 3, "3 INVITE")
	send("ACK")
	send("ACK")
	for name, d := range map[string]*Diago{"UAC": uac, "UAS": uas} {
		require.Equal(t, dialog.PhaseAnswered, d.DialogManager().Active().CurrentPhase(), name)
	}
}
