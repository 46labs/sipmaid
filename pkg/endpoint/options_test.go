package endpoint

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

var optionsStep = types.Step{From: "UAC", To: "UAS", Method: "OPTIONS", Type: types.StepTypeSend}

// TestOptionsAnswered: with @options.answer an unclaimed OPTIONS is answered
// with the status and its reason, a 2xx with Contact, Allow and Supported;
// it and its reply are Auto and Probe, so the quiet wait does not see them.
func TestOptionsAnswered(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		status int
		reason string
		allow  bool
	}{
		{200, "OK", true},
		{503, "Service Unavailable", false},
		{405, "Method Not Allowed", false},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p := newPair(t, ctx, beforeStart(func(d *Diago) { d.LogHeaders(true) }))
			uac, uas := p.UAC, p.UAS
			uas.AnswerOptions(tc.status)

			require.NoError(t, uac.Send(ctx, optionsStep))
			_, err := uac.Expect(ctx, types.Step{StatusCode: tc.status, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)
			require.Equal(t, tc.reason, uac.LastReason(false))
			got := uac.MessageLog()[len(uac.MessageLog())-1].Headers
			require.Equal(t, tc.allow, got["Allow"] != "", "Allow in %v", got)
			require.Equal(t, tc.allow, got["Contact"] != "", "Contact in %v", got)

			answered := uas.AutoAnswered()
			require.Len(t, answered, 1)
			require.Equal(t, AutoAnswer{Method: "OPTIONS", CSeq: answered[0].CSeq, At: answered[0].At, Status: tc.status}, answered[0])
			require.Equal(t, []string{"inbound OPTIONS", "outbound " + strconv.Itoa(tc.status)}, autoLog(uas))
			for _, m := range uas.MessageLog() {
				require.True(t, m.Probe)
			}
			require.True(t, uas.LastMessage().IsZero(), "a probe is no activity for the quiet wait")
		})
	}
}

// TestOptionsNone: none receives the OPTIONS and sends nothing.
func TestOptionsNone(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newPair(t, ctx)
	uac, uas := p.UAC, p.UAS
	uas.AnswerOptions(types.OptionsNone)

	require.NoError(t, uac.Send(ctx, optionsStep))
	require.Eventually(t, func() bool { return len(uas.AutoAnswered()) == 1 }, 5*time.Second, 5*time.Millisecond)
	require.Equal(t, 0, uas.AutoAnswered()[0].Status)
	_, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 300*time.Millisecond)
	require.Error(t, err, "nothing answers it")
	require.Equal(t, []string{"inbound OPTIONS"}, autoLog(uas))
}

// TestOptionsClaimed: a claimed OPTIONS is the scenario's, a claim for
// another sender does not take it, and an unused claim given back leaves the
// next one to @options.answer.
func TestOptionsClaimed(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newPair(t, ctx)
	uac, uas := p.UAC, p.UAS
	uas.AnswerOptions(200)

	release := uas.ClaimOptions(uac.SentBy())
	require.NoError(t, uac.Send(ctx, optionsStep))
	_, err := uas.Expect(ctx, optionsStep, 5*time.Second)
	require.NoError(t, err)
	release()
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 202, Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 202, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.Empty(t, uas.AutoAnswered())

	other := uas.ClaimOptions("192.0.2.1:5060")
	uas.ClaimOptions("")()
	require.NoError(t, uac.Send(ctx, optionsStep))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.Len(t, uas.AutoAnswered(), 1)
	other()
}

// TestOptionsOff: without @options.answer an OPTIONS waits for a step.
func TestOptionsOff(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newPair(t, ctx)
	uac, uas := p.UAC, p.UAS
	require.NoError(t, uac.Send(ctx, optionsStep))
	_, err := uas.Expect(ctx, optionsStep, 5*time.Second)
	require.NoError(t, err)
	require.Empty(t, uas.AutoAnswered())
	require.Empty(t, autoLog(uas))
}

// TestViaSentBys reads every hop, a proxy's prepended Via and a
// comma-joined pair included.
func TestViaSentBys(t *testing.T) {
	t.Parallel()

	req := sip.NewRequest(sip.OPTIONS, sip.Uri{Host: "uas.example"})
	req.AppendHeader(sip.NewHeader("Via", "SIP/2.0/UDP proxy.example:5070;branch=z9hG4bK1, SIP/2.0/TCP 192.0.2.2:5080;branch=z9hG4bK2"))
	req.AppendHeader(sip.NewHeader("Via", "SIP/2.0/UDP 192.0.2.1:15060;branch=z9hG4bK3"))
	require.Equal(t, []string{"proxy.example:5070", "192.0.2.2:5080", "192.0.2.1:15060"}, viaSentBys(req))
}
