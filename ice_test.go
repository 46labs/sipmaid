package sipmaid

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRun_ICEPlainRTP: two ice=true endpoints on plain RTP. The offer and
// answer carry ICE credentials and candidates beside a=rtcp-mux on RTP/AVP,
// ICE connects, and audio and RTCP flow both ways over the selected pair. A
// hold and a resume go through the media exchange, repeating both sides'
// credentials (another ufrag would fail the leg as a restart), and audio
// keeps flowing on the same pair, with RTCP on the RTP port.
func TestRun_ICEPlainRTP(t *testing.T) {
	dir := t.TempDir()
	ref, err := filepath.Abs("audio/reference.wav")
	require.NoError(t, err)
	p := filepath.Join(dir, "ice.md")
	media := func(note, check string) string {
		return "  %% @media sendrecv 2s\n" +
			"  %% @media.play UAC=" + ref + "\n" +
			"  %% @media.play UAS=" + ref + "\n" +
			"  %% @assert.media UAC ice=connected\n" +
			"  %% @assert.media UAS ice=connected\n" +
			"  %% @assert.media both bidirectional " + check + "\n" +
			"  Note over UAC,UAS: " + note + "\n"
	}
	scenario := "```mermaid\nsequenceDiagram\n" +
		"  %% @name ice-plain\n" +
		"  %% @timeout 60s\n" +
		"  %% @participant.UAC bind=127.0.0.1:16270 transport=udp ice=true rtcp_mux=true\n" +
		"  %% @participant.UAS bind=127.0.0.1:16271 transport=udp ice=true rtcp_mux=true\n" +
		"  participant UAC\n  participant UAS\n" +
		"  UAC->>UAS: INVITE\n" +
		"  %% @assert.sdp.ice-ufrag present\n" +
		"  %% @assert.sdp.candidate present\n" +
		"  %% @assert.sdp.rtcp-mux present\n" +
		"  %% @assert.sdp.ice-lite absent\n" +
		"  %% @assert.body contains RTP/AVP\n" +
		"  %% @assert.body absent a=fingerprint\n" +
		"  UAS->>UAC: 200 OK\n" +
		"  %% @assert.sdp.ice-ufrag present\n" +
		"  %% @assert.sdp.candidate present\n" +
		"  %% @assert.sdp.rtcp-mux present\n" +
		"  UAC->>UAS: ACK\n" +
		media("RTP over the selected pair", "rtcp_round_trip") +
		// A hold and a resume take the media exchange; the fork keeps the
		// pair, and each re-offer and answer repeats its credentials.
		"  %% @sdp.direction sendonly\n" +
		"  UAC->>UAS: INVITE\n" +
		"  %% @assert.sdp.ice-ufrag present\n" +
		"  UAS->>UAC: 200 OK\n" +
		"  %% @assert.sdp.direction recvonly\n" +
		"  %% @assert.sdp.ice-ufrag present\n" +
		"  UAC->>UAS: ACK\n" +
		"  %% @sdp.direction sendrecv\n" +
		"  UAC->>UAS: INVITE\n" +
		"  UAS->>UAC: 200 OK\n" +
		"  %% @assert.sdp.direction sendrecv\n" +
		"  UAC->>UAS: ACK\n" +
		media("after the hold", "rtcp_mux") +
		"  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n"
	require.NoError(t, os.WriteFile(p, []byte(scenario), 0o644))
	rep, _ := readReport(t, dir, []string{p})
	require.Len(t, rep.Scenarios, 1)
	assert.True(t, rep.Scenarios[0].Passed, rep.Scenarios[0].Reason)
}

// TestRun_ICEDelayedOffer: the UAC sends a bodyless INVITE, so the UAS
// offers ICE in its 2xx and starts its agent from the ACK's answer, while
// the UAC answers as the controlled agent. ICE connects and audio flows.
func TestRun_ICEDelayedOffer(t *testing.T) {
	dir := t.TempDir()
	ref, err := filepath.Abs("audio/reference.wav")
	require.NoError(t, err)
	p := filepath.Join(dir, "ice-delayed.md")
	scenario := "```mermaid\nsequenceDiagram\n" +
		"  %% @name ice-delayed\n" +
		"  %% @timeout 30s\n" +
		"  %% @participant.UAC bind=127.0.0.1:16272 transport=udp ice=true rtcp_mux=true\n" +
		"  %% @participant.UAS bind=127.0.0.1:16273 transport=udp ice=true rtcp_mux=true\n" +
		"  participant UAC\n  participant UAS\n" +
		"  %% @sdp.mode delayed\n" +
		"  UAC->>UAS: INVITE\n" +
		"  UAS->>UAC: 200 OK\n" +
		"  %% @assert.sdp.ice-ufrag present\n" +
		"  UAC->>UAS: ACK\n" +
		"  %% @assert.sdp.ice-ufrag present\n" +
		"  %% @media sendrecv 2s\n" +
		"  %% @media.play UAC=" + ref + "\n" +
		"  %% @media.play UAS=" + ref + "\n" +
		"  %% @assert.media UAC ice=connected\n" +
		"  %% @assert.media UAS ice=connected\n" +
		"  %% @assert.media both bidirectional\n" +
		"  Note over UAC,UAS: RTP over the selected pair\n" +
		"  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n"
	require.NoError(t, os.WriteFile(p, []byte(scenario), 0o644))
	rep, _ := readReport(t, dir, []string{p})
	require.Len(t, rep.Scenarios, 1)
	assert.True(t, rep.Scenarios[0].Passed, rep.Scenarios[0].Reason)
}

// TestRun_ICEHoldRightAfterACK: a hold sent right after the ACK, while ICE
// may still be connecting, waits for the leg to arm and takes the media
// exchange: its answer is recvonly, and audio flows after the resume.
func TestRun_ICEHoldRightAfterACK(t *testing.T) {
	dir := t.TempDir()
	ref, err := filepath.Abs("audio/reference.wav")
	require.NoError(t, err)
	p := filepath.Join(dir, "ice-hold.md")
	scenario := "```mermaid\nsequenceDiagram\n" +
		"  %% @name ice-hold\n" +
		"  %% @timeout 30s\n" +
		"  %% @participant.UAC bind=127.0.0.1:16274 transport=udp ice=true rtcp_mux=true\n" +
		"  %% @participant.UAS bind=127.0.0.1:16275 transport=udp ice=true rtcp_mux=true\n" +
		"  participant UAC\n  participant UAS\n" +
		"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n" +
		"  %% @sdp.direction sendonly\n" +
		"  UAC->>UAS: INVITE\n" +
		"  UAS->>UAC: 200 OK\n" +
		"  %% @assert.sdp.direction recvonly\n" +
		"  UAC->>UAS: ACK\n" +
		"  %% @sdp.direction sendrecv\n" +
		"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n" +
		"  %% @media sendrecv 2s\n" +
		"  %% @media.play UAC=" + ref + "\n" +
		"  %% @media.play UAS=" + ref + "\n" +
		"  %% @assert.media both bidirectional\n" +
		"  Note over UAC,UAS: after the resume\n" +
		"  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n"
	require.NoError(t, os.WriteFile(p, []byte(scenario), 0o644))
	rep, _ := readReport(t, dir, []string{p})
	require.Len(t, rep.Scenarios, 1)
	assert.True(t, rep.Scenarios[0].Passed, rep.Scenarios[0].Reason)
}
