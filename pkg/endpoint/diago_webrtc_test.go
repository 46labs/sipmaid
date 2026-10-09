//go:build integration

package endpoint

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

func webrtcPair(t *testing.T, ctx context.Context, uasMedia string, rel100 bool) (uac, uas *Diago) {
	t.Helper()
	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas = NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp", Media: uasMedia, Reliable100rel: rel100}))
	t.Cleanup(func() { _ = uas.Stop() })

	uac = NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp", Media: "webrtc", Reliable100rel: rel100}))
	t.Cleanup(func() { _ = uac.Stop() })
	return uac, uas
}

func inviteAnswerAck(t *testing.T, ctx context.Context, uac, uas *Diago) {
	t.Helper()
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
}

// TestDiagoWebRTCLoopbackCall: two media=webrtc endpoints, UAC offering.
// Proves the offer and answer carry the WebRTC attributes, ICE connects,
// the DTLS-SRTP handshake completes on both sides, RTP is armed only after
// it, and audio played by the UAC arrives at the UAS.
func TestDiagoWebRTCLoopbackCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := webrtcPair(t, ctx, "webrtc", false)
	inviteAnswerAck(t, ctx, uac, uas)

	offer := string(uas.RemoteNegotiatedSDP())
	for _, want := range []string{"UDP/TLS/RTP/SAVPF", "a=ice-ufrag:", "a=ice-pwd:", "a=candidate:", "a=rtcp-mux", "a=fingerprint:SHA-256", "a=setup:actpass", "a=group:BUNDLE 0", "a=mid:0"} {
		assert.Contains(t, offer, want, "offer")
	}
	answer := string(uac.RemoteNegotiatedSDP())
	for _, want := range []string{"UDP/TLS/RTP/SAVPF", "a=ice-ufrag:", "a=candidate:", "a=rtcp-mux", "a=fingerprint:SHA-256", "a=setup:active"} {
		assert.Contains(t, answer, want, "answer")
	}
	assert.NotContains(t, offer, "a=crypto:", "no SDES beside DTLS")

	for name, d := range map[string]*Diago{"UAC": uac, "UAS": uas} {
		require.Eventually(t, func() bool {
			st := d.WebRTCState()
			return st.Err != nil || st.DTLSDone
		}, 10*time.Second, 20*time.Millisecond, "%s handshake", name)
		st := d.WebRTCState()
		require.NoError(t, st.Err, "%s", name)
		assert.True(t, st.Connected, "%s ICE connected (%s)", name, st.ICE)
		assert.True(t, st.DTLSDone, "%s DTLS done", name)
		require.Eventually(t, d.RTPReady, 2*time.Second, 10*time.Millisecond, "%s RTP armed after the handshake", name)
	}

	recFile := "/tmp/sipmaid-test-webrtc-rec.wav"
	require.NoError(t, uas.RecordAudio(ctx, recFile))
	require.NoError(t, uac.PlayAudio(ctx, "../../audio/reference.wav"))
	outFile, err := uas.StopRecording()
	require.NoError(t, err)
	info, err := os.Stat(outFile)
	require.NoError(t, err)
	assert.Greater(t, info.Size(), int64(8000), "recording carries decrypted audio")
	_ = os.Remove(outFile)

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
}

// TestDiagoWebRTCEarlyMediaThenAnswer: a 183 with SDP starts ICE and DTLS;
// the 200 that follows carries SDP too and must be latched, not applied,
// while the handshake goroutine owns the DTLS conn (run under -race).
func TestDiagoWebRTCEarlyMediaThenAnswer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uac, uas := webrtcPair(t, ctx, "webrtc", true)

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	// A reliable 183 carries the answer (RFC 3262); the PRACK completes it.
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 183, Method: "Session Progress", Type: types.StepTypeResponse, Reliable: true}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 183, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.Contains(t, string(uac.LastReceivedBody()), "m=audio", "183 carries the early-media answer")
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "PRACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "PRACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "PRACK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	for name, d := range map[string]*Diago{"UAC": uac, "UAS": uas} {
		require.NoError(t, d.AwaitMedia(ctx), name)
		st := d.WebRTCState()
		assert.True(t, st.DTLSDone, "%s DTLS done", name)
		assert.True(t, d.RTPReady(), "%s RTP armed", name)
	}
}

// TestDiagoWebRTCPlainAnswerIsAnError: a peer that answers a WebRTC offer
// with plain RTP leaves the UAC with no handshake and a recorded error,
// which the srtp=dtls property reports instead of passing vacuously.
func TestDiagoWebRTCPlainAnswerIsAnError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	uac, uas := webrtcPair(t, ctx, "", false)
	inviteAnswerAck(t, ctx, uac, uas)

	st := uac.WebRTCState()
	require.Error(t, st.Err)
	assert.False(t, st.DTLSDone)
	assert.False(t, uac.RTPReady(), "RTP must not arm without the handshake")
	assert.True(t, strings.Contains(st.Err.Error(), "setup") || strings.Contains(st.Err.Error(), "WebRTC"), "error names the gap: %v", st.Err)
}
