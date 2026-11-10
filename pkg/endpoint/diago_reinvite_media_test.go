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

	sipaudio "github.com/46labs/sipmaid/pkg/audio"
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

// totals is the packets read and written across all payload types.
func (p *ptCounter) totals() (read, wrote int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.read {
		read += n
	}
	for _, n := range p.wrote {
		wrote += n
	}
	return read, wrote
}

func (p *ptCounter) counts(pt uint8) (read, wrote int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.read[pt], p.wrote[pt]
}

// localSDP renders d's running session on its media owner goroutine, which
// also forks and renders it.
func localSDP(t *testing.T, d *Diago) string {
	t.Helper()
	var body string
	require.True(t, d.currentCall.media.do(func() { body = string(d.currentCall.media.load().sess.LocalSDP()) }))
	return body
}

// TestReInviteCodecChangeDuringPlayback: a re-INVITE narrowing to PCMA while
// both sides play. Each switches at its commit point and the running
// playback moves to PCMA mid-file, both directions.
func TestReInviteCodecChangeDuringPlayback(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS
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
		go func() { plays <- d.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}) }()
	}
	require.Eventually(t, func() bool {
		_, a := uacPT.counts(0)
		_, b := uasPT.counts(0)
		return a > 0 && b > 0
	}, 5*time.Second, 5*time.Millisecond, "PCMU flowing before the re-INVITE")

	p.reInvite(types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}, 200)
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
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS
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
	p.reInvite(types.Step{StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: offer}}, 200)
	require.Equal(t, relayPort, uas.currentCall.mediaSession().Raddr.Port)

	require.NoError(t, uac.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
	t.Cleanup(func() { _, _ = uac.StopRecording() })
	before, _ := uacPT.counts(0)
	require.NoError(t, uas.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
	after, _ := uacPT.counts(0)
	require.Greater(t, relayed.Load(), int64(0), "the UAS sends to the re-INVITE's address")
	require.Greater(t, after, before, "and the audio reaches the UAC through it")
}

// TestReInviteRejectedKeepsMedia: a re-INVITE refused with 488 leaves media
// on the original session, codec and address.
func TestReInviteRejectedKeepsMedia(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS
	uacBefore, uasBefore := uac.currentCall.media.load(), uas.currentCall.media.load()
	localBefore, remoteBefore := uac.LocalNegotiatedSDP(), uas.RemoteNegotiatedSDP()

	p.reInvite(types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}, 488)
	require.Equal(t, string(localBefore), string(uac.LocalNegotiatedSDP()), "the rejected offer is not the negotiated SDP")
	require.Equal(t, string(remoteBefore), string(uas.RemoteNegotiatedSDP()), "nor at the side that rejected it")
	require.Same(t, uacBefore, uac.currentCall.media.load())
	require.Same(t, uasBefore, uas.currentCall.media.load())
	require.Equal(t, "PCMU", uac.NegotiatedCodec())
	require.Equal(t, "PCMU", uas.NegotiatedCodec())
	require.NoError(t, uac.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
}

// TestComfortNoiseAcrossCommit: the CN generator writes to whichever
// session is current; it keeps emitting after a commit, and playback over
// the new session does not block on it.
func TestComfortNoiseAcrossCommit(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx, withUAC(types.Participant{CN: true}), withUAS(types.Participant{SendCN: true, CN: true}))
	uas := p.UAS
	uasPT := newPTCounter()
	uas.SetRTPObserver(uasPT)
	require.Eventually(t, func() bool { _, w := uasPT.counts(cnPayloadType); return w > 0 }, 5*time.Second, 5*time.Millisecond)

	p.reInvite(types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA", "CN"}}}, 200)
	_, atCommit := uasPT.counts(cnPayloadType)
	require.Eventually(t, func() bool { _, w := uasPT.counts(cnPayloadType); return w > atCommit }, 5*time.Second, 5*time.Millisecond,
		"CN continues on the new session")
	require.NoError(t, uas.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
}

// TestReInviteRightAfterACK: the initial ACK and a re-INVITE sent back to
// back reach separate sipgo goroutines. The re-INVITE must still find RTP
// armed and update media.
func TestReInviteRightAfterACK(t *testing.T) {
	t.Parallel()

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
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS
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
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS

	err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}, StructuredBody: &types.BodyConfig{File: "does-not-exist.sdp"}})
	require.Error(t, err)

	p.reInvite(types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}, 200)
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
	require.Equal(t, "PCMA", uas.NegotiatedCodec())
}

// TestReInviteAnswerPicksCodec: the re-INVITE offers PCMU and PCMA and the
// UAS's 2xx picks PCMA with @sdp.codec. Both sides commit PCMA.
func TestReInviteAnswerPicksCodec(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS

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

// TestBodylessReInviteChangesCodec: a bodyless re-INVITE whose 2xx offers
// PCMA only. The receiver commits when the ACK's answer arrives, the sender
// once it writes the ACK; PCMA then flows both ways. Either side may send.
func TestBodylessReInviteChangesCodec(t *testing.T) {
	t.Parallel()

	for _, sender := range []string{"UAC", "UAS"} {
		t.Run(sender, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p := newMediaPair(t, ctx)
			uac, uas := p.UAC, p.UAS
			from, to := uac, uas
			if sender == "UAS" {
				from, to = uas, uac
			}
			fromPT, toPT := newPTCounter(), newPTCounter()
			from.SetRTPObserver(fromPT)
			to.SetRTPObserver(toPT)

			p.bodylessReInvite(from, to, types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}, types.Step{})
			require.Equal(t, "PCMA", from.NegotiatedCodec())
			require.Equal(t, "PCMA", to.NegotiatedCodec())
			require.Nil(t, pending(from.currentCall))
			require.Nil(t, pending(to.currentCall))

			for _, d := range []*Diago{from, to} {
				require.NoError(t, d.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
				t.Cleanup(func() { _, _ = d.StopRecording() })
			}
			require.NoError(t, from.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
			require.NoError(t, to.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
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
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS
	uacBefore, uasBefore := uac.currentCall.media.load(), uas.currentCall.media.load()

	p.bodylessReInvite(uac, uas, types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}},
		types.Step{SDP: &types.SDPConfig{Mode: types.SDPModeNone}})
	require.Same(t, uacBefore, uac.currentCall.media.load())
	require.Same(t, uasBefore, uas.currentCall.media.load())
	require.Nil(t, pending(uac.currentCall))
	require.Nil(t, pending(uas.currentCall))

	// The next re-INVITE still reaches media.
	p.reInvite(types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}}, 200)
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
	require.Equal(t, "PCMA", uas.NegotiatedCodec())
}

// TestBodylessReInviteMovesRemoteAddress: the 2xx offers a new address (a
// relay in front of the UAS) as an explicit body. The UAC answers it from
// its fork in the ACK and switches RTP to the relay.
func TestBodylessReInviteMovesRemoteAddress(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS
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
	p.bodylessReInvite(uac, uas, types.Step{StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: offer}}, types.Step{})
	require.Equal(t, relayPort, uac.currentCall.mediaSession().Raddr.Port)

	require.NoError(t, uas.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
	t.Cleanup(func() { _, _ = uas.StopRecording() })
	before, _ := uasPT.counts(0)
	require.NoError(t, uac.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
	after, _ := uasPT.counts(0)
	require.Greater(t, relayed.Load(), int64(0), "the UAC sends to the 2xx offer's address")
	require.Greater(t, after, before, "and the audio reaches the UAS through it")
}

// TestBodylessReInviteHold: the 2xx to a bodyless re-INVITE offers sendonly
// (signaling only, no exchange). Both dialogs go to held, and the UAS
// records the ACK's answer with no Expect, as between controlled endpoints.
func TestBodylessReInviteHold(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS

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
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS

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
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS

	p.bodylessReInvite(uac, uas, types.Step{}, types.Step{SDP: &types.SDPConfig{Codecs: []string{"PCMA"}}})
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
	require.Equal(t, "PCMA", uas.NegotiatedCodec())
	require.Nil(t, pending(uac.currentCall))
	require.Nil(t, pending(uas.currentCall))
}

// TestBodylessReInviteGlare: while the sender's exchange waits on its ACK,
// the receiver sends a re-INVITE of its own and gets 491 (RFC 3261 §14.1).
// Neither exchange is touched by it: the ACK still commits PCMA.
func TestBodylessReInviteGlare(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS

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
	t.Parallel()

	for _, ackBody := range []bool{false, true} {
		t.Run(map[bool]string{false: "bodyless ACK", true: "ACK with SDP"}[ackBody], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p := newMediaPair(t, ctx)
			uac, uas := p.UAC, p.UAS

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
	t.Parallel()

	for _, ackBody := range []bool{false, true} {
		t.Run(map[bool]string{false: "generated", true: "explicit SDP"}[ackBody], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p := newMediaPair(t, ctx)
			uac, uas := p.UAC, p.UAS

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
	t.Parallel()

	preview := func(d *Diago) types.Step {
		return types.Step{From: d.name, StatusCode: 183, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE",
			StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: localSDP(t, d)}}
	}
	for _, delayed := range []bool{true, false} {
		t.Run(map[bool]string{true: "delayed offer", false: "early offer"}[delayed], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p := newMediaPair(t, ctx)
			uac, uas := p.UAC, p.UAS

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
			prov := preview(uas)
			prov.To = "UAC"
			require.NoError(t, uas.Send(ctx, prov))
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
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS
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

// newDialogInvite runs INVITE, 200 and ACK from the UAC to the UAS on a new
// dialog, "transfer", of the established call, carrying step.
func (p *pair) newDialogInvite(step types.Step) {
	p.t.Helper()
	p.newDialogInviteFrom(p.UAC, p.UAS, step)
}

// newDialogInviteFrom is newDialogInvite from either side.
func (p *pair) newDialogInviteFrom(from, to *Diago, step types.Step) {
	t, ctx := p.t, p.ctx
	t.Helper()
	from.SetDialog("transfer")
	to.SetDialog("transfer")
	step.From, step.To, step.Method, step.Type = from.name, to.name, "INVITE", types.StepTypeSend
	require.NoError(t, from.Send(ctx, step))
	_, err := to.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, to.Send(ctx, types.Step{From: to.name, To: from.name, StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"}))
	_, err = from.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, from.Send(ctx, types.Step{From: from.name, To: to.name, Method: "ACK", Type: types.StepTypeSend}))
	_, err = to.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
}

// TestNewDialogMovesRemoteAddress: a new dialog's INVITE on a call with RTP
// armed, offering a new address (a transfer's INVITE from another leg). The
// UAS moves the call's stream to it at its commit point: its audio then
// arrives through the new address.
func TestNewDialogMovesRemoteAddress(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS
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
	p.newDialogInvite(types.Step{StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: offer}})
	require.Equal(t, relayPort, uas.currentCall.mediaSession().Raddr.Port)

	require.NoError(t, uac.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
	t.Cleanup(func() { _, _ = uac.StopRecording() })
	before, _ := uacPT.counts(0)
	require.NoError(t, uas.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
	after, _ := uacPT.counts(0)
	require.Greater(t, relayed.Load(), int64(0), "the UAS sends to the new dialog's address")
	require.Greater(t, after, before, "and the audio reaches the UAC through it")
}

// TestNewDialogCodecChange: a new dialog's INVITE narrowing to PCMA on a
// call with RTP armed. The UAC offers from a fork and commits on the 2xx,
// the UAS answers from a fork and commits once the 2xx is sent; PCMA then
// flows both ways.
func TestNewDialogCodecChange(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS
	uacPT, uasPT := newPTCounter(), newPTCounter()
	uac.SetRTPObserver(uacPT)
	uas.SetRTPObserver(uasPT)

	p.newDialogInvite(types.Step{SDP: onlyPCMA})
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
	require.Equal(t, "PCMA", uas.NegotiatedCodec())

	for _, d := range []*Diago{uac, uas} {
		require.NoError(t, d.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
		t.Cleanup(func() { _, _ = d.StopRecording() })
	}
	require.NoError(t, uac.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
	require.NoError(t, uas.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
	_, uacWrote := uacPT.counts(8)
	uasRead, uasWrote := uasPT.counts(8)
	uacRead, _ := uacPT.counts(8)
	require.Positive(t, uacWrote)
	require.Positive(t, uasWrote)
	require.Positive(t, uasRead, "the UAS receives PCMA")
	require.Positive(t, uacRead, "the UAC receives PCMA")
}

// TestNewDialogAfterHold: one side held the first dialog (a=inactive), then
// a new dialog's INVITE moves the call to it, as a transfer does after the
// transferor's hold. The hold was the first dialog's; the new dialog
// negotiates sendrecv and audio flows both ways, whichever side held, and a
// later re-INVITE on it is answered sendrecv.
func TestNewDialogAfterHold(t *testing.T) {
	t.Parallel()

	inactive := &types.SDPConfig{Direction: "inactive"}
	for _, tc := range []struct {
		name   string
		holder func(p *pair) (from, to *Diago)
	}{
		{"the answerer held", func(p *pair) (*Diago, *Diago) { return p.UAS, p.UAC }},
		{"the offerer held", func(p *pair) (*Diago, *Diago) { return p.UAC, p.UAS }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p := newMediaPair(t, ctx)
			uac, uas := p.UAC, p.UAS
			uacPT, uasPT := newPTCounter(), newPTCounter()
			uac.SetRTPObserver(uacPT)
			uas.SetRTPObserver(uasPT)

			from, to := tc.holder(p)
			p.reInviteFrom(from, to, inactive)
			require.Contains(t, string(from.LocalNegotiatedSDP()), "a=inactive")

			p.newDialogInvite(types.Step{})
			require.Contains(t, string(uac.LocalNegotiatedSDP()), "a=sendrecv", "the new dialog's offer")
			require.Contains(t, string(uas.LocalNegotiatedSDP()), "a=sendrecv", "the new dialog's answer")

			for _, d := range []*Diago{uac, uas} {
				require.NoError(t, d.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
				t.Cleanup(func() { _, _ = d.StopRecording() })
			}
			uacRead, _ := uacPT.totals()
			uasRead, _ := uasPT.totals()
			require.NoError(t, uac.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
			require.NoError(t, uas.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
			uacAfter, _ := uacPT.totals()
			uasAfter, _ := uasPT.totals()
			require.Greater(t, uasAfter, uasRead, "the UAS receives on the new dialog")
			require.Greater(t, uacAfter, uacRead, "the UAC receives on the new dialog")

			// The holder's wish is the new dialog's now: a re-INVITE on it is
			// answered sendrecv, not with the first dialog's hold.
			p.reInviteFrom(to, from, nil)
			require.Contains(t, string(from.LocalNegotiatedSDP()), "a=sendrecv", "the holder's answer on the new dialog")
		})
	}
}

// TestNewDialogSDESKeptKey: an SDES call that keeps its key, where the side
// that answered the first dialog opens a new one and the answer comes from
// another address, as an SBC anchoring the new dialog on another media
// socket answers. The offer comes from a fork: the kept-key path settles
// direction against the other dialog's session and refuses an answer with
// another address. The offerer then sends to the new address with no media
// error. The UAC's hand-written answer keeps its view of the UAS's old key,
// so only the UAS side is checked.
func TestNewDialogSDESKeptKey(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx, sdesSides(false, false)...)
	uac, uas := p.UAC, p.UAS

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

	// The UAS answered the first dialog and refreshes it, as Microsoft does
	// right after the answer, then opens the new dialog.
	p.reInviteFrom(uas, uac, &types.SDPConfig{Direction: "sendrecv"})

	// The UAC answers from its kept description at the relay's port.
	var kept string
	require.True(t, uac.currentCall.media.do(func() { kept = string(uac.currentCall.media.active) }))
	answer := regexp.MustCompile(`m=audio \d+`).ReplaceAllString(kept, "m=audio "+strconv.Itoa(relayPort))

	uas.SetDialog("transfer")
	uac.SetDialog("transfer")
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "INVITE", Type: types.StepTypeSend}))
	_, err = uac.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE",
		StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: answer}}))
	_, err = uas.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uac.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.Equal(t, relayPort, uas.currentCall.mediaSession().Raddr.Port)

	require.NoError(t, uas.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}), "no media error on the UAS")
	require.Greater(t, relayed.Load(), int64(0), "the UAS sends to the new dialog's address")
}

// TestNewDialogAnswerDirection: the answerer of a new dialog's INVITE asks
// for a direction in its 200. The fork answers it, so media moves to the new
// dialog's address, and the direction stays the answerer's wish: a later
// re-INVITE is answered with it.
func TestNewDialogAnswerDirection(t *testing.T) {
	t.Parallel()

	for _, offered := range []string{"sendrecv", "recvonly"} {
		t.Run(offered, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p := newMediaPair(t, ctx)
			uac, uas := p.UAC, p.UAS

			relay, err := net.ListenPacket("udp", "127.0.0.1:0")
			require.NoError(t, err)
			defer func() { _ = relay.Close() }()
			var relayed atomic.Int64
			go func() {
				buf := make([]byte, 1500)
				for {
					if _, _, err := relay.ReadFrom(buf); err != nil {
						return
					}
					relayed.Add(1)
				}
			}()
			relayPort := relay.LocalAddr().(*net.UDPAddr).Port

			// The new dialog's offer comes from another address, as an SBC
			// anchoring it on another media socket offers.
			offer := regexp.MustCompile(`m=audio \d+`).ReplaceAllString(string(uac.LocalNegotiatedSDP()), "m=audio "+strconv.Itoa(relayPort))
			offer = string(applySDP([]byte(offer), &types.SDPConfig{Direction: offered}))

			uac.SetDialog("transfer")
			uas.SetDialog("transfer")
			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
				StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: offer}}))
			_, err = uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE",
				SDP: &types.SDPConfig{Direction: "sendonly"}}))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
			_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)

			require.Contains(t, string(uas.LocalNegotiatedSDP()), "a=sendonly", "the new dialog's answer")
			require.Equal(t, relayPort, uas.currentCall.mediaSession().Raddr.Port, "media moves to the new dialog")
			require.NoError(t, uas.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
			require.Positive(t, relayed.Load(), "the UAS sends to the new dialog's address")

			p.reInviteFrom(uac, uas, nil)
			require.Contains(t, string(uas.LocalNegotiatedSDP()), "a=sendonly", "the answerer's wish on the new dialog")
		})
	}
}

// TestNewDialogDelayedOffer: a new dialog's INVITE without SDP on a call with
// RTP armed (a delayed-offer transfer INVITE). The 2xx offers PCMA only and
// the ACK answers it; the call's stream moves to the new dialog, so PCMA
// flows both ways and no exchange stays open. Either side may send.
func TestNewDialogDelayedOffer(t *testing.T) {
	t.Parallel()

	for _, sender := range []string{"UAC", "UAS"} {
		t.Run(sender, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p := newMediaPair(t, ctx)
			from, to := p.UAC, p.UAS
			if sender == "UAS" {
				from, to = p.UAS, p.UAC
			}
			fromPT, toPT := newPTCounter(), newPTCounter()
			from.SetRTPObserver(fromPT)
			to.SetRTPObserver(toPT)

			from.SetDialog("transfer")
			to.SetDialog("transfer")
			p.bodylessReInvite(from, to, types.Step{SDP: onlyPCMA}, types.Step{})
			require.Equal(t, "PCMA", from.NegotiatedCodec())
			require.Equal(t, "PCMA", to.NegotiatedCodec())
			require.Nil(t, pending(from.currentCall))
			require.Nil(t, pending(to.currentCall))

			for _, d := range []*Diago{from, to} {
				require.NoError(t, d.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
				t.Cleanup(func() { _, _ = d.StopRecording() })
			}
			require.NoError(t, from.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
			require.NoError(t, to.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
			fr, fw := fromPT.counts(8)
			tr, tw := toPT.counts(8)
			require.Positive(t, fr)
			require.Positive(t, fw)
			require.Positive(t, tr)
			require.Positive(t, tw)
		})
	}
}

// TestNewDialogDelayedOfferMovesRemoteAddress: the 2xx to a new dialog's
// bodyless INVITE offers a new address (a relay in front of the UAS). The UAC
// answers it in the ACK and switches RTP to the relay.
func TestNewDialogDelayedOfferMovesRemoteAddress(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS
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
	uac.SetDialog("transfer")
	uas.SetDialog("transfer")
	p.bodylessReInvite(uac, uas, types.Step{StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: offer}}, types.Step{})
	require.Equal(t, relayPort, uac.currentCall.mediaSession().Raddr.Port)

	require.NoError(t, uas.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
	t.Cleanup(func() { _, _ = uas.StopRecording() })
	before, _ := uasPT.counts(0)
	require.NoError(t, uac.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
	after, _ := uasPT.counts(0)
	require.Greater(t, relayed.Load(), int64(0), "the UAC sends to the 2xx offer's address")
	require.Greater(t, after, before, "and the audio reaches the UAS through it")
}

// TestNewDialogDelayedOfferForked: the bodyless new-dialog INVITE forks: a
// 180 opens early dialog A, then branch B's 200 offers PCMA only. Both sides
// key the exchange to branch B, which the ACK is built on and reaches, so
// the ACK's answer commits and PCMA flows both ways.
func TestNewDialogDelayedOfferForked(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS
	uacPT, uasPT := newPTCounter(), newPTCounter()
	uac.SetRTPObserver(uacPT)
	uas.SetRTPObserver(uasPT)

	uac.SetDialog("transfer")
	uas.SetDialog("transfer")
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Mode: types.SDPModeDelayed}}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Type: types.StepTypeResponse, Branch: "A"}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE",
		Branch: "B", SDP: onlyPCMA}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	require.Equal(t, "PCMA", uac.NegotiatedCodec())
	require.Equal(t, "PCMA", uas.NegotiatedCodec())
	require.Nil(t, pending(uac.currentCall))
	require.Nil(t, pending(uas.currentCall))

	for _, d := range []*Diago{uac, uas} {
		require.NoError(t, d.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
		t.Cleanup(func() { _, _ = d.StopRecording() })
	}
	require.NoError(t, uac.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
	require.NoError(t, uas.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{}))
	uacRead, uacWrote := uacPT.counts(8)
	uasRead, uasWrote := uasPT.counts(8)
	require.Positive(t, uacRead)
	require.Positive(t, uacWrote)
	require.Positive(t, uasRead)
	require.Positive(t, uasWrote)
}

// TestNewDialogDelayedOfferForkedExplicitBody: branch B's 200 to the forked
// bodyless new-dialog INVITE carries an explicit body in place of the fork's
// offer. The UAS drops the fork's exchange, which is keyed to branch B, so
// none stays open to block the next renegotiation.
func TestNewDialogDelayedOfferForkedExplicitBody(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := newMediaPair(t, ctx)
	uac, uas := p.UAC, p.UAS

	// Another port than the fork's: the body is not the fork's offer.
	port := uas.currentCall.mediaSession().Laddr.Port + 2
	offer := regexp.MustCompile(`m=audio \d+`).ReplaceAllString(localSDP(t, uas), "m=audio "+strconv.Itoa(port))
	uac.SetDialog("transfer")
	uas.SetDialog("transfer")
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Mode: types.SDPModeDelayed}}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Type: types.StepTypeResponse, Branch: "A"}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE",
		Branch: "B", StructuredBody: &types.BodyConfig{ContentType: "application/sdp", Content: offer}}))
	require.Nil(t, pending(uas.currentCall), "the fork's exchange is dropped with the explicit body")
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.Nil(t, pending(uac.currentCall))
	require.Nil(t, pending(uas.currentCall))

	require.Equal(t, port, uac.currentCall.mediaSession().Raddr.Port, "the UAC answers the explicit offer")

	// The next re-INVITE on the new dialog still reaches media.
	p.reInviteFrom(uac, uas, onlyPCMA)
	require.Equal(t, "PCMA", uac.NegotiatedCodec())
	require.Equal(t, "PCMA", uas.NegotiatedCodec())
}
