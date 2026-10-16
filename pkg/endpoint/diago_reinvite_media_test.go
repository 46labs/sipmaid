//go:build integration

package endpoint

import (
	"context"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// ptCounter counts RTP packets per payload type and direction.
type ptCounter struct {
	mu          sync.Mutex
	read, wrote map[uint8]int
}

func newPTCounter() *ptCounter {
	return &ptCounter{read: map[uint8]int{}, wrote: map[uint8]int{}}
}

func (p *ptCounter) OnRTPRead(pkt *rtp.Packet, _ time.Time) {
	p.mu.Lock()
	p.read[pkt.PayloadType]++
	p.mu.Unlock()
}

func (p *ptCounter) OnRTPWrite(pkt *rtp.Packet, _ time.Time) {
	p.mu.Lock()
	p.wrote[pkt.PayloadType]++
	p.mu.Unlock()
}

func (p *ptCounter) counts(pt uint8) (read, wrote int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.read[pt], p.wrote[pt]
}

// mediaPair is two media endpoints on loopback with an answered call and RTP
// armed on both.
func mediaPair(t *testing.T, ctx context.Context, uasCfg types.Participant) (uac, uas *Diago) {
	t.Helper()
	return mediaPairWith(t, ctx, types.Participant{}, uasCfg)
}

// mediaPairWith is mediaPair with the UAC's participant settings too.
func mediaPairWith(t *testing.T, ctx context.Context, uacCfg, uasCfg types.Participant) (uac, uas *Diago) {
	t.Helper()
	uacAddr, uasAddr := freeUDPPort(t), freeUDPPort(t)

	uas = NewDiago("UAS")
	uas.SetTargetResolver(func(string) string { return uacAddr })
	uasCfg.Name, uasCfg.Bind, uasCfg.Transport = "UAS", uasAddr, "udp"
	require.NoError(t, uas.Start(ctx, uasCfg))
	t.Cleanup(func() { _ = uas.Stop() })

	uac = NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return uasAddr })
	uacCfg.Name, uacCfg.Bind, uacCfg.Transport = "UAC", uacAddr, "udp"
	require.NoError(t, uac.Start(ctx, uacCfg))
	t.Cleanup(func() { _ = uac.Stop() })

	inviteAnswerAck(t, ctx, uac, uas)
	require.Eventually(t, func() bool { return uac.RTPReady() && uas.RTPReady() }, 5*time.Second, 5*time.Millisecond)
	require.Equal(t, "PCMU", uac.NegotiatedCodec())
	return uac, uas
}

// localSDP renders d's running session on its media owner goroutine, which
// also forks and renders it.
func localSDP(t *testing.T, d *Diago) string {
	t.Helper()
	var body string
	require.True(t, d.currentCall.media.do(func() { body = string(d.currentCall.media.load().sess.LocalSDP()) }))
	return body
}

// reInvite runs a re-INVITE from the UAC answered with status.
func reInvite(t *testing.T, ctx context.Context, uac, uas *Diago, step types.Step, status int) {
	t.Helper()
	step.From, step.To, step.Method, step.Type = "UAC", "UAS", "INVITE", types.StepTypeSend
	require.NoError(t, uac.Send(ctx, step))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: status, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: status, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	if status < 300 {
		require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
		_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
		require.NoError(t, err)
	}
}

// TestReInviteCodecChangeDuringPlayback: a re-INVITE narrowing to PCMA while
// both sides play. Each switches at its commit point and the running
// playback moves to PCMA mid-file, both directions.
func TestReInviteCodecChangeDuringPlayback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})
	uacPT, uasPT := newPTCounter(), newPTCounter()
	uac.SetRTPObserver(uacPT)
	uas.SetRTPObserver(uasPT)

	// A recording on each side reads RTP through the path, so reads count.
	for _, d := range []*Diago{uac, uas} {
		require.NoError(t, d.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
		t.Cleanup(func() { _, _ = d.StopRecording() })
	}
	plays := make(chan error, 2)
	for _, d := range []*Diago{uac, uas} {
		go func() { plays <- d.PlayAudio(ctx, "../../audio/reference.wav") }()
	}
	require.Eventually(t, func() bool {
		_, a := uacPT.counts(0)
		_, b := uasPT.counts(0)
		return a > 0 && b > 0
	}, 5*time.Second, 5*time.Millisecond, "PCMU flowing before the re-INVITE")

	reInvite(t, ctx, uac, uas, types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}, 200)
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
	require.Equal(t, "PCMA", uas.NegotiatedCodec())

	require.Eventually(t, func() bool {
		ur, uw := uacPT.counts(8)
		sr, sw := uasPT.counts(8)
		return ur > 0 && uw > 0 && sr > 0 && sw > 0
	}, 5*time.Second, 5*time.Millisecond, "PCMA sent and received on both sides mid-playback")
	for range 2 {
		require.NoError(t, <-plays)
	}
}

// TestReInviteMovesRemoteAddress: a re-INVITE offering a new address (a
// relay in front of the UAC). The UAS switches RTP to it at its commit
// point: its audio then arrives through the relay.
func TestReInviteMovesRemoteAddress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})
	uacPT := newPTCounter()
	uac.SetRTPObserver(uacPT)

	uacRTP := uac.currentCall.mediaSession().Laddr
	relay, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = relay.Close() }()
	var relayed atomic.Int64
	go func() {
		buf := make([]byte, 1500)
		dst := &net.UDPAddr{IP: uacRTP.IP, Port: uacRTP.Port}
		for {
			n, _, err := relay.ReadFrom(buf)
			if err != nil {
				return
			}
			relayed.Add(1)
			_, _ = relay.WriteTo(buf[:n], dst)
		}
	}()
	relayPort := relay.LocalAddr().(*net.UDPAddr).Port

	// An explicit body: the UAC sends it as signaling only, the UAS applies it.
	offer := regexp.MustCompile(`m=audio \d+`).ReplaceAllString(localSDP(t, uac), "m=audio "+strconv.Itoa(relayPort))
	reInvite(t, ctx, uac, uas, types.Step{StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: offer}}, 200)
	require.Equal(t, relayPort, uas.currentCall.mediaSession().Raddr.Port)

	require.NoError(t, uac.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
	t.Cleanup(func() { _, _ = uac.StopRecording() })
	before, _ := uacPT.counts(0)
	require.NoError(t, uas.PlayAudio(ctx, "../../audio/reference.wav"))
	after, _ := uacPT.counts(0)
	require.Greater(t, relayed.Load(), int64(0), "the UAS sends to the re-INVITE's address")
	require.Greater(t, after, before, "and the audio reaches the UAC through it")
}

// TestReInviteRejectedKeepsMedia: a re-INVITE refused with 488 leaves media
// on the original session, codec and address.
func TestReInviteRejectedKeepsMedia(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})
	uacBefore, uasBefore := uac.currentCall.media.load(), uas.currentCall.media.load()
	localBefore, remoteBefore := uac.LocalNegotiatedSDP(), uas.RemoteNegotiatedSDP()

	reInvite(t, ctx, uac, uas, types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}, 488)
	require.Equal(t, string(localBefore), string(uac.LocalNegotiatedSDP()), "the rejected offer is not the negotiated SDP")
	require.Equal(t, string(remoteBefore), string(uas.RemoteNegotiatedSDP()), "nor at the side that rejected it")
	require.Same(t, uacBefore, uac.currentCall.media.load())
	require.Same(t, uasBefore, uas.currentCall.media.load())
	require.Equal(t, "PCMU", uac.NegotiatedCodec())
	require.Equal(t, "PCMU", uas.NegotiatedCodec())
	require.NoError(t, uac.PlayAudio(ctx, "../../audio/reference.wav"))
}

// TestComfortNoiseAcrossCommit: the CN generator writes to whichever
// session is current; it keeps emitting after a commit, and playback over
// the new session does not block on it.
func TestComfortNoiseAcrossCommit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPairWith(t, ctx, types.Participant{CN: true}, types.Participant{SendCN: true, CN: true})
	uasPT := newPTCounter()
	uas.SetRTPObserver(uasPT)
	require.Eventually(t, func() bool { _, w := uasPT.counts(cnPayloadType); return w > 0 }, 5*time.Second, 5*time.Millisecond)

	reInvite(t, ctx, uac, uas, types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA", "CN"}}}, 200)
	_, atCommit := uasPT.counts(cnPayloadType)
	require.Eventually(t, func() bool { _, w := uasPT.counts(cnPayloadType); return w > atCommit }, 5*time.Second, 5*time.Millisecond,
		"CN continues on the new session")
	require.NoError(t, uas.PlayAudio(ctx, "../../audio/reference.wav"))
}

// TestReInviteRightAfterACK: the initial ACK and a re-INVITE sent back to
// back reach separate sipgo goroutines. The re-INVITE must still find RTP
// armed and update media.
func TestReInviteRightAfterACK(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uacAddr, uasAddr := freeUDPPort(t), freeUDPPort(t)
	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(string) string { return uacAddr })
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	defer func() { _ = uas.Stop() }()
	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return uasAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	defer func() { _ = uac.Stop() }()

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE", ExpectedRequestOrdinal: 1, ExpectedRequestsSent: 1}))
	_, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}))
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE", ExpectedRequestOrdinal: 2, ExpectedRequestsSent: 2}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.Equal(t, "PCMA", uas.NegotiatedCodec(), "the re-INVITE reached media")
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
}

// TestReInviteExplicitAnswerKeepsMedia: a 2xx whose explicit body replaces
// the fork's answer commits nothing; the UAS keeps its media.
func TestReInviteExplicitAnswerKeepsMedia(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})
	before := uas.currentCall.media.load()
	answer := localSDP(t, uas)

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE", StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: answer}}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.Same(t, before, uas.currentCall.media.load(), "the explicit answer is not the fork's")
}

// TestReInviteAbortedBeforeSend: a re-INVITE that fails after its offer
// was generated (here its body file is missing) leaves no exchange open,
// so the next re-INVITE still updates media.
func TestReInviteAbortedBeforeSend(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})

	err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}, StructuredBody: &types.BodyConfig{File: "does-not-exist.sdp"}})
	require.Error(t, err)

	reInvite(t, ctx, uac, uas, types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}, 200)
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
	require.Equal(t, "PCMA", uas.NegotiatedCodec())
}

// TestReInviteAnswerPicksCodec: the re-INVITE offers PCMU and PCMA and the
// UAS's 2xx picks PCMA with @sdp.codec. Both sides commit PCMA.
func TestReInviteAnswerPicksCodec(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE", SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.Equal(t, "PCMA", uas.NegotiatedCodec())
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
}

// bodylessReInvite runs a bodyless re-INVITE from `from` to `to`: the 2xx
// carries to's offer (edited by answer), the ACK from's answer (edited by
// ack).
func bodylessReInvite(t *testing.T, ctx context.Context, from, to *Diago, answer, ack types.Step) {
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

// TestBodylessReInviteChangesCodec: a bodyless re-INVITE whose 2xx offers
// PCMA only. The receiver commits when the ACK's answer arrives, the sender
// once it writes the ACK; PCMA then flows both ways. Either side may send.
func TestBodylessReInviteChangesCodec(t *testing.T) {
	for _, sender := range []string{"UAC", "UAS"} {
		t.Run(sender, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			uac, uas := mediaPair(t, ctx, types.Participant{})
			from, to := uac, uas
			if sender == "UAS" {
				from, to = uas, uac
			}
			fromPT, toPT := newPTCounter(), newPTCounter()
			from.SetRTPObserver(fromPT)
			to.SetRTPObserver(toPT)

			bodylessReInvite(t, ctx, from, to, types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}, types.Step{})
			require.Equal(t, "PCMA", from.NegotiatedCodec())
			require.Equal(t, "PCMA", to.NegotiatedCodec())
			require.Nil(t, pending(from.currentCall))
			require.Nil(t, pending(to.currentCall))

			for _, d := range []*Diago{from, to} {
				require.NoError(t, d.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
				t.Cleanup(func() { _, _ = d.StopRecording() })
			}
			require.NoError(t, from.PlayAudio(ctx, "../../audio/reference.wav"))
			require.NoError(t, to.PlayAudio(ctx, "../../audio/reference.wav"))
			fr, fw := fromPT.counts(8)
			tr, tw := toPT.counts(8)
			require.Positive(t, fr)
			require.Positive(t, fw)
			require.Positive(t, tr)
			require.Positive(t, tw)
		})
	}
}

// TestBodylessReInviteUnansweredKeepsMedia: an ACK sent without the answer
// (@sdp.mode none) leaves the 2xx's offer unanswered; neither side changes
// media and no exchange stays open.
func TestBodylessReInviteUnansweredKeepsMedia(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})
	uacBefore, uasBefore := uac.currentCall.media.load(), uas.currentCall.media.load()

	bodylessReInvite(t, ctx, uac, uas, types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}},
		types.Step{SDP: &types.SDPConfig{Mode: types.SDPModeNone}})
	require.Same(t, uacBefore, uac.currentCall.media.load())
	require.Same(t, uasBefore, uas.currentCall.media.load())
	require.Nil(t, pending(uac.currentCall))
	require.Nil(t, pending(uas.currentCall))

	// The next re-INVITE still reaches media.
	reInvite(t, ctx, uac, uas, types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}, 200)
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
	require.Equal(t, "PCMA", uas.NegotiatedCodec())
}

// TestBodylessReInviteMovesRemoteAddress: the 2xx offers a new address (a
// relay in front of the UAS) as an explicit body. The UAC answers it from
// its fork in the ACK and switches RTP to the relay.
func TestBodylessReInviteMovesRemoteAddress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})
	uasPT := newPTCounter()
	uas.SetRTPObserver(uasPT)

	uasRTP := uas.currentCall.mediaSession().Laddr
	relay, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = relay.Close() }()
	var relayed atomic.Int64
	go func() {
		buf := make([]byte, 1500)
		dst := &net.UDPAddr{IP: uasRTP.IP, Port: uasRTP.Port}
		for {
			n, _, err := relay.ReadFrom(buf)
			if err != nil {
				return
			}
			relayed.Add(1)
			_, _ = relay.WriteTo(buf[:n], dst)
		}
	}()
	relayPort := relay.LocalAddr().(*net.UDPAddr).Port

	offer := regexp.MustCompile(`m=audio \d+`).ReplaceAllString(localSDP(t, uas), "m=audio "+strconv.Itoa(relayPort))
	bodylessReInvite(t, ctx, uac, uas, types.Step{StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: offer}}, types.Step{})
	require.Equal(t, relayPort, uac.currentCall.mediaSession().Raddr.Port)

	require.NoError(t, uas.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
	t.Cleanup(func() { _, _ = uas.StopRecording() })
	before, _ := uasPT.counts(0)
	require.NoError(t, uac.PlayAudio(ctx, "../../audio/reference.wav"))
	after, _ := uasPT.counts(0)
	require.Greater(t, relayed.Load(), int64(0), "the UAC sends to the 2xx offer's address")
	require.Greater(t, after, before, "and the audio reaches the UAS through it")
}

// TestBodylessReInviteHold: the 2xx to a bodyless re-INVITE offers sendonly
// (signaling only, no exchange). Both dialogs go to held, and the UAS
// records the ACK's answer with no Expect, as between controlled endpoints.
func TestBodylessReInviteHold(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Mode: types.SDPModeDelayed}}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE", SDP: &types.SDPConfig{Direction: "sendonly"}}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))

	require.Eventually(t, func() bool { return strings.Contains(string(uas.RemoteNegotiatedSDP()), "a=recvonly") },
		5*time.Second, 5*time.Millisecond, "the ACK's answer is recorded")
	require.Equal(t, dialog.PhaseHeld, uac.DialogManager().Active().CurrentPhase())
	require.Equal(t, dialog.PhaseHeld, uas.DialogManager().Active().CurrentPhase())
}

// TestBodylessReInviteRetransmitted2xx: the 2xx offer arrives twice, as a
// UDP peer retransmits it until the ACK. The repeat leaves the exchange
// open, and the ACK still answers from it.
func TestBodylessReInviteRetransmitted2xx(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Mode: types.SDPModeDelayed}}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE", SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}))

	// The 200 as delivered, handed back to the step, then the same 200
	// again through the path a wire copy takes.
	first := <-uac.currentCall.incoming
	require.NotNil(t, first.response)
	uac.currentCall.incoming <- first
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	uac.observeMessage(first.response)
	require.Eventually(t, func() bool {
		uac.currentCall.mu.Lock()
		defer uac.currentCall.mu.Unlock()
		return slices.ContainsFunc(uac.currentCall.msgLog, func(m LoggedMessage) bool { return m.Retransmit && m.Status == 200 })
	}, 5*time.Second, 5*time.Millisecond, "the repeat is logged as a retransmission")
	require.NotNil(t, pending(uac.currentCall), "the repeat leaves the exchange open")
	select {
	case m := <-uac.currentCall.incoming:
		t.Fatalf("the repeat reached the steps: %+v", m)
	default:
	}

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
	require.Equal(t, "PCMA", uas.NegotiatedCodec())
}

// TestBodylessReInviteACKPicksCodec: the 2xx offers PCMU and PCMA and the
// ACK's @sdp.codec picks PCMA. The sender's fork renegotiates to it, and
// both sides commit PCMA.
func TestBodylessReInviteACKPicksCodec(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})

	bodylessReInvite(t, ctx, uac, uas, types.Step{}, types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}})
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
	require.Equal(t, "PCMA", uas.NegotiatedCodec())
	require.Nil(t, pending(uac.currentCall))
	require.Nil(t, pending(uas.currentCall))
}

// TestBodylessReInviteGlare: while the sender's exchange waits on its ACK,
// the receiver sends a re-INVITE of its own and gets 491 (RFC 3261 §14.1).
// Neither exchange is touched by it: the ACK still commits PCMA.
func TestBodylessReInviteGlare(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Mode: types.SDPModeDelayed}}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE", SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)

	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "INVITE", Type: types.StepTypeSend}))
	_, err = uac.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 491, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"}))
	_, err = uas.Expect(ctx, types.Step{StatusCode: 491, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
	require.Equal(t, "PCMA", uas.NegotiatedCodec())
}

// TestReInviteACKLeavesUpdateOffer: an UPDATE offer sent between an
// early-offer re-INVITE's 2xx and its ACK stays open: the ACK settles
// nothing, with or without SDP.
func TestReInviteACKLeavesUpdateOffer(t *testing.T) {
	for _, ackBody := range []bool{false, true} {
		t.Run(map[bool]string{false: "bodyless ACK", true: "ACK with SDP"}[ackBody], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			uac, uas := mediaPair(t, ctx, types.Participant{})

			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
			_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"}))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)

			update := localSDP(t, uas)
			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "UPDATE", Type: types.StepTypeSend,
				StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: update}}))
			uasDialog := uas.DialogManager().Active()
			require.Equal(t, dialog.OfferLocal, uasDialog.OfferState(), "the UPDATE offered")

			ack := types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}
			if ackBody {
				ack.StructuredBody = &types.BodyConfig{ContentType: "application/sdp", Content: localSDP(t, uac)}
			}
			require.NoError(t, uac.Send(ctx, ack))
			_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.Equal(t, dialog.OfferLocal, uasDialog.OfferState(), "the ACK leaves the UPDATE's offer open")
		})
	}
}

// TestDelayedReInviteACKLeavesUpdateOffer: a bodyless re-INVITE whose 2xx
// has no offer, then a peer UPDATE offer before the ACK. The ACK owes no
// answer: it generates none, and an explicit body settles nothing.
func TestDelayedReInviteACKLeavesUpdateOffer(t *testing.T) {
	for _, ackBody := range []bool{false, true} {
		t.Run(map[bool]string{false: "generated", true: "explicit SDP"}[ackBody], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			uac, uas := mediaPair(t, ctx, types.Participant{})

			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
				SDP: &types.SDPConfig{Mode: types.SDPModeDelayed}}))
			_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
				ExpectedCSeqMethod: "INVITE", SDP: &types.SDPConfig{Mode: types.SDPModeNone}}))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)

			update := localSDP(t, uas)
			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "UPDATE", Type: types.StepTypeSend,
				StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: update}}))
			_, err = uac.Expect(ctx, types.Step{Method: "UPDATE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			uacDialog := uac.DialogManager().Active()
			require.Equal(t, dialog.OfferRemote, uacDialog.OfferState())

			ack := types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}
			if ackBody {
				ack.StructuredBody = &types.BodyConfig{ContentType: "application/sdp", Content: localSDP(t, uac)}
			}
			require.NoError(t, uac.Send(ctx, ack))
			if !ackBody {
				require.Empty(t, uac.LastSentBody(), "the ACK answers nothing")
			}
			require.Equal(t, dialog.OfferRemote, uacDialog.OfferState(), "the UPDATE's offer stays open")
			require.NotContains(t, uacDialog.EventHistory(), dialog.EventOfferUnanswered)
		})
	}
}

// TestUnreliable183IsPreview: SDP in an unreliable 183 moves no O/A state
// (RFC 6337 §3.1.1): a delayed offer's 2xx still offers and its ACK answers;
// an early offer's 2xx answer still commits.
func TestUnreliable183IsPreview(t *testing.T) {
	preview := func(d *Diago) types.Step {
		return types.Step{From: d.name, StatusCode: 183, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE",
			StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: localSDP(t, d)}}
	}
	for _, delayed := range []bool{true, false} {
		t.Run(map[bool]string{true: "delayed offer", false: "early offer"}[delayed], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			uac, uas := mediaPair(t, ctx, types.Participant{})

			invite := types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}
			answer := types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"}
			if delayed {
				invite.SDP = &types.SDPConfig{Mode: types.SDPModeDelayed}
				answer.SDP = &types.SDPConfig{Codecs: []string{"PCMA"}}
			} else {
				invite.SDP = &types.SDPConfig{Codecs: []string{"PCMA"}}
			}
			require.NoError(t, uac.Send(ctx, invite))
			_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			p := preview(uas)
			p.To = "UAC"
			require.NoError(t, uas.Send(ctx, p))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 183, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uas.Send(ctx, answer))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
			if delayed {
				require.Contains(t, string(uac.LastSentBody()), "m=audio", "the ACK answers the 2xx's offer")
			}
			_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.Equal(t, "PCMA", uac.NegotiatedCodec())
			require.Equal(t, "PCMA", uas.NegotiatedCodec())
		})
	}
}

// TestReInviteUnansweredOfferNotNegotiated: a 2xx that never answers the
// re-INVITE's offer leaves media and the negotiated local SDP as they were.
func TestReInviteUnansweredOfferNotNegotiated(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := mediaPair(t, ctx, types.Participant{})
	before := uac.LocalNegotiatedSDP()

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE", SDP: &types.SDPConfig{Mode: types.SDPModeDelayed}}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.Equal(t, string(before), string(uac.LocalNegotiatedSDP()), "an unanswered offer is not negotiated")
	require.Equal(t, "PCMU", uac.NegotiatedCodec())
}
