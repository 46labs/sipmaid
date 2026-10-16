//go:build integration

package endpoint

import (
	"context"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// sdesPair is two SDES endpoints on loopback with an answered call and RTP
// armed on both.
func sdesPair(t *testing.T, ctx context.Context, rekey bool) (uac, uas *Diago) {
	return sdesPairRekey(t, ctx, rekey, rekey)
}

func sdesPairRekey(t *testing.T, ctx context.Context, uacRekey, uasRekey bool) (uac, uas *Diago) {
	t.Helper()
	uacAddr, uasAddr := freeUDPPort(t), freeUDPPort(t)
	uas = NewDiago("UAS")
	uas.SetTargetResolver(func(string) string { return uacAddr })
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp", SRTP: "sdes", SRTPRekey: uasRekey}))
	t.Cleanup(func() { _ = uas.Stop() })
	uac = NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return uasAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp", SRTP: "sdes", SRTPRekey: uacRekey}))
	t.Cleanup(func() { _ = uac.Stop() })
	inviteAnswerAck(t, ctx, uac, uas)
	require.Eventually(t, func() bool { return uac.RTPReady() && uas.RTPReady() }, 5*time.Second, 5*time.Millisecond)
	return uac, uas
}

var inlineKey = regexp.MustCompile(`inline:([A-Za-z0-9+/=]+)`)

// keys reads d's call: the key it encrypts with (its active description)
// and the peer's key it last committed.
func keys(t *testing.T, d *Diago) (local, remote string, muted bool) {
	t.Helper()
	require.True(t, d.currentCall.media.do(func() {
		m := d.currentCall.media
		if k := inlineKey.FindSubmatch(m.active); k != nil {
			local = string(k[1])
		}
		if k := inlineKey.FindSubmatch(m.committed); k != nil {
			remote = string(k[1])
		}
		muted = m.load().path.muted.Load()
	}))
	require.NotEmpty(t, local)
	require.NotEmpty(t, remote)
	return local, remote, muted
}

// TestReInviteHoldSDESKey: a hold and resume keeps both sides' keys by
// default, and with @srtp.rekey each re-INVITE re-keys through a fork.
func TestReInviteHoldSDESKey(t *testing.T) {
	for _, rekey := range []bool{false, true} {
		t.Run(fmt.Sprintf("rekey=%v", rekey), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			uac, uas := sdesPair(t, ctx, rekey)
			uacKey, _, _ := keys(t, uac)
			uasKey, _, _ := keys(t, uas)

			for _, step := range []struct {
				dir   string
				muted bool
			}{{dirInactive, true}, {dirSendrecv, false}} {
				reInvite(t, ctx, uac, uas, types.Step{SDP: &types.SDPConfig{Direction: step.dir}}, 200)
				require.Eventually(t, func() bool {
					_, peer, _ := keys(t, uas)
					return rekey == (peer != uacKey)
				}, 5*time.Second, 5*time.Millisecond, "UAS committed the UAC's %s offer", step.dir)

				uacNow, uacPeer, uacMuted := keys(t, uac)
				uasNow, uasPeer, uasMuted := keys(t, uas)
				require.Equal(t, uasNow, uacPeer, "the UAC holds the key the UAS encrypts with")
				require.Equal(t, uacNow, uasPeer, "the UAS holds the key the UAC encrypts with")
				if rekey {
					require.NotEqual(t, uacKey, uacNow, "the UAC re-keyed")
					require.NotEqual(t, uasKey, uasNow, "the UAS re-keyed")
					require.Equal(t, step.muted, uacMuted, "the UAC sends per the forked %s", step.dir)
					require.Equal(t, step.muted, uasMuted, "the UAS sends per its forked answer to %s", step.dir)
					uacKey, uasKey = uacNow, uasNow
					continue
				}
				require.Equal(t, uacKey, uacNow, "the UAC kept its key")
				require.Equal(t, uasKey, uasNow, "the UAS kept its key")
				require.Equal(t, step.muted, uacMuted, "the UAC sends per the %s settlement", step.dir)
				require.Equal(t, step.muted, uasMuted, "the UAS sends per its answer to %s", step.dir)
			}
		})
	}
}

// TestKeptKeyFollowsPeerKey: a peer that re-keys on every re-INVITE, in its
// answers (the UAS) or its offers (the UAC). The other side keeps its own
// key, commits each new peer key, and audio reaches it under the peer's
// latest key after the resume, both ways.
func TestKeptKeyFollowsPeerKey(t *testing.T) {
	for _, rekeyer := range []string{"UAS", "UAC"} {
		t.Run(rekeyer+" re-keys", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			uac, uas := sdesPairRekey(t, ctx, rekeyer == "UAC", rekeyer == "UAS")
			keeper, peerSide := uac, uas
			if rekeyer == "UAC" {
				keeper, peerSide = uas, uac
			}
			ownKey, peerKey, _ := keys(t, keeper)
			uacPT, uasPT := newPTCounter(), newPTCounter()
			uac.SetRTPObserver(uacPT)
			uas.SetRTPObserver(uasPT)

			for _, step := range []struct {
				dir   string
				muted bool
			}{{dirInactive, true}, {dirSendrecv, false}} {
				reInvite(t, ctx, uac, uas, types.Step{SDP: &types.SDPConfig{Direction: step.dir}}, 200)
				require.Eventually(t, func() bool { _, p, _ := keys(t, keeper); return p != peerKey }, 5*time.Second, 5*time.Millisecond,
					"the keeper committed the peer's new key on %s", step.dir)
				now, peer, muted := keys(t, keeper)
				require.NoError(t, keeper.currentCall.media.load().err)
				require.Equal(t, ownKey, now, "the keeper still encrypts with its key")
				peerNow, peerPeer, _ := keys(t, peerSide)
				require.Equal(t, peer, peerNow, "the peer encrypts with the key the keeper committed")
				require.Equal(t, ownKey, peerPeer)
				require.Equal(t, step.muted, muted, "the keeper sends per %s", step.dir)
				peerKey = peer
			}

			for _, d := range []*Diago{uac, uas} {
				require.NoError(t, d.RecordAudio(ctx, t.TempDir()+"/rec.wav"))
				t.Cleanup(func() { _, _ = d.StopRecording() })
			}
			plays := make(chan error, 2)
			for _, d := range []*Diago{uac, uas} {
				go func() { plays <- d.PlayAudio(ctx, "../../audio/reference.wav") }()
			}
			require.Eventually(t, func() bool {
				ur, _ := uacPT.counts(0)
				sr, _ := uasPT.counts(0)
				return ur > 0 && sr > 0
			}, 5*time.Second, 5*time.Millisecond, "audio read on both sides after the resume")
			require.Positive(t, keeper.SRTPCounts().RTPOK, "the keeper authenticates the peer's RTP under its latest key")
			for range 2 {
				require.NoError(t, <-plays)
			}
		})
	}
}

// TestForkedHoldStaysMuted: a codec change during a kept hold takes the fork
// path and re-keys; diago does not drop inactive writes itself, so the send
// gate stays shut, and the resume, wider than the fork's inactive, forks too.
func TestForkedHoldStaysMuted(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := sdesPair(t, ctx, false)
	uacKey, _, _ := keys(t, uac)

	reInvite(t, ctx, uac, uas, types.Step{SDP: &types.SDPConfig{Direction: dirInactive}}, 200)
	_, _, muted := keys(t, uac)
	require.True(t, muted)

	reInvite(t, ctx, uac, uas, types.Step{SDP: &types.SDPConfig{Direction: dirInactive, Codecs: []string{"PCMU"}}}, 200)
	require.Eventually(t, func() bool { k, _, _ := keys(t, uac); return k != uacKey }, 5*time.Second, 5*time.Millisecond, "the codec change re-keyed through a fork")
	now, _, muted := keys(t, uac)
	require.True(t, muted, "still held after the fork")

	reInvite(t, ctx, uac, uas, types.Step{SDP: &types.SDPConfig{Direction: dirSendrecv}}, 200)
	require.Eventually(t, func() bool { k, _, m := keys(t, uac); return k != now && !m }, 5*time.Second, 5*time.Millisecond, "the resume forks and unmutes")
}

// TestKeptKeyAfterNarrowedAnswer: the first answer narrows the offer with
// @sdp.codec; a later hold, offered by either side, is still the same media
// and keeps both keys.
func TestKeptKeyAfterNarrowedAnswer(t *testing.T) {
	for _, holder := range []string{"UAC", "UAS"} {
		t.Run(holder, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			uacAddr, uasAddr := freeUDPPort(t), freeUDPPort(t)
			uas := NewDiago("UAS")
			uas.SetTargetResolver(func(string) string { return uacAddr })
			require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp", SRTP: "sdes"}))
			t.Cleanup(func() { _ = uas.Stop() })
			uac := NewDiago("UAC")
			uac.SetTargetResolver(func(string) string { return uasAddr })
			require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp", SRTP: "sdes"}))
			t.Cleanup(func() { _ = uac.Stop() })

			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
			_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
				SDP: &types.SDPConfig{Codecs: []string{"PCMU"}}}))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
			_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.Eventually(t, func() bool { return uac.RTPReady() && uas.RTPReady() }, 5*time.Second, 5*time.Millisecond)

			uacKey, _, _ := keys(t, uac)
			uasKey, _, _ := keys(t, uas)
			from, to := uac, uas
			if holder == "UAS" {
				from, to = uas, uac
			}
			hold := types.Step{From: holder, To: map[string]string{"UAC": "UAS", "UAS": "UAC"}[holder], Method: "INVITE", Type: types.StepTypeSend,
				SDP: &types.SDPConfig{Direction: dirInactive}}
			require.NoError(t, from.Send(ctx, hold))
			_, err = to.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, to.Send(ctx, types.Step{From: hold.To, To: holder, StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"}))
			_, err = from.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, from.Send(ctx, types.Step{From: holder, To: hold.To, Method: "ACK", Type: types.StepTypeSend}))
			_, err = to.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)

			require.Eventually(t, func() bool { _, _, m := keys(t, uas); return m }, 5*time.Second, 5*time.Millisecond, "the UAS settled the hold")
			for _, d := range []*Diago{uac, uas} {
				require.NoError(t, d.currentCall.media.load().err, d.name)
			}
			k, _, _ := keys(t, uac)
			require.Equal(t, uacKey, k, "the UAC kept its key")
			k, _, _ = keys(t, uas)
			require.Equal(t, uasKey, k, "the UAS kept its key")
		})
	}
}

// reInviteFrom runs a re-INVITE from one side of a pair, answered 200 and
// ACKed.
func reInviteFrom(t *testing.T, ctx context.Context, from, to *Diago, sdpCfg *types.SDPConfig) {
	t.Helper()
	require.NoError(t, from.Send(ctx, types.Step{From: from.name, To: to.name, Method: "INVITE", Type: types.StepTypeSend, SDP: sdpCfg}))
	_, err := to.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, to.Send(ctx, types.Step{From: to.name, To: from.name, StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"}))
	_, err = from.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, from.Send(ctx, types.Step{From: from.name, To: to.name, Method: "ACK", Type: types.StepTypeSend}))
	_, err = to.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
}

// TestKeptHoldDefaults: a re-INVITE without @sdp.direction keeps the
// direction this side last asked for, and an answer is no wider than it; a
// side the peer held follows the peer's resume.
func TestKeptHoldDefaults(t *testing.T) {
	hold := &types.SDPConfig{Direction: dirInactive}
	for _, tc := range []struct {
		name               string
		steps              func(t *testing.T, ctx context.Context, uac, uas *Diago)
		uacMuted, uasMuted bool
	}{
		{"own refresh while holding", func(t *testing.T, ctx context.Context, uac, uas *Diago) {
			reInviteFrom(t, ctx, uac, uas, hold)
			reInviteFrom(t, ctx, uac, uas, nil)
		}, true, true},
		{"peer re-offers while held", func(t *testing.T, ctx context.Context, uac, uas *Diago) {
			reInviteFrom(t, ctx, uac, uas, hold)
			reInviteFrom(t, ctx, uas, uac, nil)
			require.Equal(t, dialog.PhaseHeld, uac.DialogManager().Active().CurrentPhase(), "the answer it sent was a hold")
		}, true, true},
		{"peer holds then resumes", func(t *testing.T, ctx context.Context, uac, uas *Diago) {
			reInviteFrom(t, ctx, uas, uac, hold)
			reInviteFrom(t, ctx, uas, uac, &types.SDPConfig{Direction: dirSendrecv})
		}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			uac, uas := sdesPair(t, ctx, false)
			uacKey, _, _ := keys(t, uac)
			tc.steps(t, ctx, uac, uas)
			require.Eventually(t, func() bool {
				_, _, um := keys(t, uac)
				_, _, sm := keys(t, uas)
				return um == tc.uacMuted && sm == tc.uasMuted
			}, 5*time.Second, 5*time.Millisecond, "UAC muted=%v, UAS muted=%v", tc.uacMuted, tc.uasMuted)
			k, _, _ := keys(t, uac)
			require.Equal(t, uacKey, k, "the key survived")
			for _, d := range []*Diago{uac, uas} {
				require.NoError(t, d.currentCall.media.load().err, d.name)
			}
		})
	}
}

// TestKeptAnswerWideningForks: a kept answer whose @sdp.direction edit
// widens the running session's own (diago's) direction moves to a fork,
// which resets it. The UAS starts narrowed to recvonly with that wish, as a
// one-way exchange leaves it, so the sendrecv re-offer opens a kept
// exchange that only the edit widens.
func TestKeptAnswerWideningForks(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := sdesPair(t, ctx, false)
	require.True(t, uas.currentCall.media.do(func() {
		m := uas.currentCall.media
		m.diagoDir, m.wish = dirRecvonly, dirRecvonly
		m.load().sess.Mode = dirRecvonly // the running session is that earlier fork
	}))
	uasKey, _, _ := keys(t, uas)

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	var kept bool
	require.True(t, uas.currentCall.media.do(func() { kept = uas.currentCall.media.pending != nil && uas.currentCall.media.pending.kept }))
	require.True(t, kept, "the re-offer opens a kept exchange within recvonly")

	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
		ExpectedCSeqMethod: "INVITE", SDP: &types.SDPConfig{Direction: dirSendrecv}}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		var dir string
		uas.currentCall.media.do(func() { dir = uas.currentCall.media.sessionDir() })
		k, _, _ := keys(t, uas)
		return dir == dirSendrecv && k != uasKey
	}, 5*time.Second, 5*time.Millisecond, "the widening answer went through a fork")
}

// TestWishFollowsTheWire: a re-INVITE whose @body replaced the generated
// SDP asked for none of the generated body's direction, so the wish stays.
func TestWishFollowsTheWire(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := sdesPair(t, ctx, false)
	var body []byte
	require.True(t, uac.currentCall.media.do(func() { body = uac.currentCall.media.keptRender(dirSendrecv) }))
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		SDP: &types.SDPConfig{Direction: dirInactive}, Body: string(body), BodyType: "application/sdp"}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, ExpectedCSeqMethod: "INVITE"}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	var wish string
	require.True(t, uac.currentCall.media.do(func() { wish = uac.currentCall.media.wish }))
	require.Empty(t, wish, "the author's body went out, not the generated inactive one")

	reInviteFrom(t, ctx, uac, uas, hold())
	require.True(t, uac.currentCall.media.do(func() { wish = uac.currentCall.media.wish }))
	require.Equal(t, dirInactive, wish, "a generated hold on the wire is the wish")
}

func hold() *types.SDPConfig { return &types.SDPConfig{Direction: dirInactive} }
