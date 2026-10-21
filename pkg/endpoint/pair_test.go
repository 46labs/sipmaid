//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// pair is a started UAC and UAS on loopback, each stopped when the test ends.
type pair struct {
	t        *testing.T
	ctx      context.Context
	UAC, UAS *Diago
}

type pairCfg struct {
	tls         bool
	uac, uas    types.Participant
	beforeStart []func(*Diago)
	before      []func(*pair)
	established bool
	answered    bool
	rtpArmed    bool
	codec       string
}

// pairOpt configures newPair.
type pairOpt func(*pairCfg)

// withUAC and withUAS set a side's participant settings. The fixture fills in
// Name, Bind and Transport.
func withUAC(cfg types.Participant) pairOpt { return func(c *pairCfg) { c.uac = cfg } }
func withUAS(cfg types.Participant) pairOpt { return func(c *pairCfg) { c.uas = cfg } }

// overTLS runs the pair on TLS over TCP, both sides skipping verification.
func overTLS() pairOpt { return func(c *pairCfg) { c.tls = true } }

// beforeStart runs f on each side before it starts, for what has to be in
// place from the first message (a capture writer).
func beforeStart(f func(*Diago)) pairOpt {
	return func(c *pairCfg) { c.beforeStart = append(c.beforeStart, f) }
}

// beforeCall runs f once both sides are started and before any call, for what
// has to be in place first (an RTP observer, a capture writer).
func beforeCall(f func(*pair)) pairOpt {
	return func(c *pairCfg) { c.before = append(c.before, f) }
}

// established sends INVITE, 200 and ACK between the two sides.
func established() pairOpt { return func(c *pairCfg) { c.established = true } }

// answered is established, then waits until both dialogs are answered.
func answered() pairOpt { return func(c *pairCfg) { c.established, c.answered = true, true } }

// rtpArmed is established, then waits until RTP is armed on both sides.
func rtpArmed() pairOpt { return func(c *pairCfg) { c.established, c.rtpArmed = true, true } }

// negotiated is rtpArmed, then requires the codec the UAC negotiated.
func negotiated(codec string) pairOpt {
	return func(c *pairCfg) { c.established, c.rtpArmed, c.codec = true, true, codec }
}

// newPair starts a UAC and a UAS on free loopback ports and, as asked,
// establishes a call between them.
func newPair(t *testing.T, ctx context.Context, opts ...pairOpt) *pair {
	t.Helper()
	var cfg pairCfg
	for _, o := range opts {
		o(&cfg)
	}
	transport, port := "udp", freeUDPPort
	if cfg.tls {
		transport, port = "tls", freeTCPPort
		cfg.uac.TLSInsecure, cfg.uas.TLSInsecure = true, true
	}
	uacAddr, uasAddr := port(t), port(t)

	p := &pair{t: t, ctx: ctx}
	start := func(name, bind, peer string, settings types.Participant) *Diago {
		d := NewDiago(name)
		d.SetTargetResolver(func(string) string { return peer })
		for _, f := range cfg.beforeStart {
			f(d)
		}
		settings.Name, settings.Bind, settings.Transport = name, bind, transport
		require.NoError(t, d.Start(ctx, settings), "%s start", name)
		t.Cleanup(func() { _ = d.Stop() })
		return d
	}
	p.UAS = start("UAS", uasAddr, uacAddr, cfg.uas)
	p.UAC = start("UAC", uacAddr, uasAddr, cfg.uac)

	for _, f := range cfg.before {
		f(p)
	}
	if cfg.established {
		p.inviteAnswerAck()
	}
	if cfg.answered {
		waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		for _, d := range []*Diago{p.UAS, p.UAC} {
			require.NoError(t, d.DialogManager().Active().WaitForPhase(waitCtx, dialog.PhaseAnswered), "%s answered", d.name)
		}
	}
	if cfg.rtpArmed {
		require.Eventually(t, func() bool { return p.UAC.RTPReady() && p.UAS.RTPReady() }, 5*time.Second, 5*time.Millisecond)
	}
	if cfg.codec != "" {
		require.Equal(t, cfg.codec, p.UAC.NegotiatedCodec())
	}
	return p
}

// newMediaPair is a pair with an answered call and RTP armed on both sides,
// negotiating PCMU unless an option says otherwise.
func newMediaPair(t *testing.T, ctx context.Context, opts ...pairOpt) *pair {
	t.Helper()
	return newPair(t, ctx, append([]pairOpt{negotiated("PCMU")}, opts...)...)
}

// inviteAnswerAck runs INVITE, 200 and ACK from the UAC to the UAS.
func (p *pair) inviteAnswerAck() {
	t, ctx := p.t, p.ctx
	t.Helper()
	require.NoError(t, p.UAC.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	_, err := p.UAS.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, p.UAS.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = p.UAC.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, p.UAC.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = p.UAS.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
}

// reInvite runs a re-INVITE from the UAC, carrying step, answered with
// status. A 2xx is ACKed.
func (p *pair) reInvite(step types.Step, status int) {
	p.t.Helper()
	p.reInviteStep(p.UAC, p.UAS, step, status)
}

// reInviteFrom runs a re-INVITE from one side to the other with sdpCfg,
// answered 200 and ACKed.
func (p *pair) reInviteFrom(from, to *Diago, sdpCfg *types.SDPConfig) {
	p.t.Helper()
	p.reInviteStep(from, to, types.Step{SDP: sdpCfg}, 200)
}

func (p *pair) reInviteStep(from, to *Diago, step types.Step, status int) {
	t, ctx := p.t, p.ctx
	t.Helper()
	step.From, step.To, step.Method, step.Type = from.name, to.name, "INVITE", types.StepTypeSend
	require.NoError(t, from.Send(ctx, step))
	_, err := to.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, to.Send(ctx, types.Step{From: to.name, To: from.name, StatusCode: status, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"}))
	_, err = from.Expect(ctx, types.Step{StatusCode: status, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	if status < 300 {
		require.NoError(t, from.Send(ctx, types.Step{From: from.name, To: to.name, Method: "ACK", Type: types.StepTypeSend}))
		_, err = to.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
		require.NoError(t, err)
	}
}

// bodylessReInvite runs a bodyless re-INVITE from `from` to `to`: the 2xx
// carries to's offer (edited by answer), the ACK from's answer (edited by
// ack).
func (p *pair) bodylessReInvite(from, to *Diago, answer, ack types.Step) {
	t, ctx := p.t, p.ctx
	t.Helper()
	require.NoError(t, from.Send(ctx, types.Step{From: from.name, To: to.name, Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Mode: types.SDPModeDelayed}}))
	_, err := to.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	answer.From, answer.To, answer.StatusCode, answer.Type, answer.ExpectedCSeqMethod = to.name, from.name, 200, types.StepTypeResponse, "INVITE"
	require.NoError(t, to.Send(ctx, answer))
	_, err = from.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	ack.From, ack.To, ack.Method, ack.Type = from.name, to.name, "ACK", types.StepTypeSend
	require.NoError(t, from.Send(ctx, ack))
	_, err = to.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
}

// refresh sends from the UAC an in-dialog method carrying body verbatim (nil:
// no body), as a session timer refresh does, and returns the 200's body; the
// UAS answers it without a step.
func (p *pair) refresh(method string, body []byte) []byte {
	t, ctx := p.t, p.ctx
	t.Helper()
	step := types.Step{From: "UAC", To: "UAS", Method: method, Type: types.StepTypeSend, SDP: &types.SDPConfig{Mode: types.SDPModeNone}}
	if body != nil {
		step.StructuredBody = &types.BodyConfig{Content: string(body), ContentType: "application/sdp"}
	}
	require.NoError(t, p.UAC.Send(ctx, step))
	_, err := p.UAC.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err, "the refresh is answered without a step")
	answer := p.UAC.LastReceivedBody()
	if method == "INVITE" {
		require.NoError(t, p.UAC.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	}
	return answer
}
