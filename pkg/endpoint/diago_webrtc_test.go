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

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/types"
)

// webrtcPair starts a WebRTC UAC and a UAS with uasMedia. A video offer
// repeats the candidate list, which on a host with many interfaces passes
// sipgo's UDP size limit, so with video the pair runs over TLS.
func webrtcPair(t *testing.T, ctx context.Context, uasMedia, video string, rel100 bool) (uac, uas *Diago) {
	t.Helper()
	transport, freePort := "udp", freeUDPPort
	if video != "" {
		transport, freePort = "tls", freeTCPPort
	}
	uacAddr := freePort(t)
	uasAddr := freePort(t)

	uas = NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: transport, TLSInsecure: true, Media: uasMedia, Reliable100rel: rel100}))
	t.Cleanup(func() { _ = uas.Stop() })

	uac = NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: transport, TLSInsecure: true, Media: "webrtc", Video: video, Reliable100rel: rel100}))
	t.Cleanup(func() { _ = uac.Stop() })
	return uac, uas
}

// TestDiagoWebRTCVideoDeclined: a browser-shaped offer with a bundled
// recvonly video section. The answerer declines it with port 0 at the same
// position, keeps the audio answer sendrecv (diago must not see the video
// section's direction), and the audio call completes. A plain RTP answerer
// declines the same way.
func TestDiagoWebRTCVideoDeclined(t *testing.T) {
	for _, uasMedia := range []string{"webrtc", ""} {
		t.Run("answerer media="+uasMedia, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			uac, uas := webrtcPair(t, ctx, uasMedia, "recvonly", false)
			inviteAnswerAck(t, ctx, uac, uas)

			offer := string(uas.RemoteNegotiatedSDP())
			assert.Contains(t, offer, "a=group:BUNDLE 0 1\r\n", "offer")
			assert.Contains(t, offer, "a=recvonly\r\n", "offer")
			_, sections := sdp.Split(uas.RemoteNegotiatedSDP())
			require.Len(t, sections, 2, "offer: %s", offer)
			assert.Equal(t, "video", sections[1].Media(), "offer")

			// The received body, as `@assert.sdp` reads it: a plain RTP answer
			// is not negotiated on the WebRTC side (no a=setup), only seen.
			answer := uac.LastReceivedBody()
			rule := types.AssertRule{Domain: types.AssertSDP, Subject: "video", Operator: types.AssertEquals, Value: "declined"}
			require.True(t, assertpkg.EvaluateSDP(rule, answer).Passed, "@assert.sdp.video declined: %s", answer)
			direction := types.AssertRule{Domain: types.AssertSDP, Subject: "direction", Operator: types.AssertEquals, Value: "sendrecv"}
			assert.True(t, assertpkg.EvaluateSDP(direction, answer).Passed, "audio direction untouched by the recvonly video: %s", answer)
			_, sections = sdp.Split(answer)
			require.Len(t, sections, 2, "answer keeps the offer's section count: %s", answer)
			assert.Equal(t, "audio", sections[0].Media(), "audio first, as offered")
			assert.Equal(t, "1", sections[1].Mid())
			assert.NotContains(t, sections[0].Attrs, "a=recvonly")

			if uasMedia != "webrtc" {
				return
			}
			for name, d := range map[string]*Diago{"UAC": uac, "UAS": uas} {
				require.NoError(t, d.AwaitMedia(ctx), name)
				assert.True(t, d.WebRTCState().DTLSDone, "%s DTLS done", name)
				assert.True(t, d.RTPReady(), "%s RTP armed", name)
			}
			recFile := "/tmp/sipmaid-test-webrtc-video-rec.wav"
			require.NoError(t, uas.RecordAudio(ctx, recFile))
			require.NoError(t, uac.PlayAudio(ctx, "../../audio/reference.wav"))
			outFile, err := uas.StopRecording()
			require.NoError(t, err)
			info, err := os.Stat(outFile)
			require.NoError(t, err)
			assert.Greater(t, info.Size(), int64(8000), "audio arrives beside the declined video")
			_ = os.Remove(outFile)

			// A re-INVITE offers the video again; the answer declines what
			// this offer carries, not a remembered earlier one.
			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
			_, err = uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.Contains(t, string(uas.LastReceivedBody()), "m=video ", "re-INVITE offers video")
			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)
			require.True(t, assertpkg.EvaluateSDP(rule, uac.LastReceivedBody()).Passed, "re-INVITE answer declines the video: %s", uac.LastReceivedBody())
			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
			_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
		})
	}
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
	uac, uas := webrtcPair(t, ctx, "webrtc", "", false)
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
	uac, uas := webrtcPair(t, ctx, "webrtc", "", true)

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
	uac, uas := webrtcPair(t, ctx, "", "", false)
	inviteAnswerAck(t, ctx, uac, uas)

	st := uac.WebRTCState()
	require.Error(t, st.Err)
	assert.False(t, st.DTLSDone)
	assert.False(t, uac.RTPReady(), "RTP must not arm without the handshake")
	assert.True(t, strings.Contains(st.Err.Error(), "setup") || strings.Contains(st.Err.Error(), "WebRTC"), "error names the gap: %v", st.Err)
}
