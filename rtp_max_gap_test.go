package sipmaid

import (
	"strings"
	"testing"
)

// TestRun_RTPMaxGapPause: the UAS plays its tone twice with a second of
// silence between (playGap), so the UAC sees a pause mid-step. diago
// advances the timestamp across it, so rtp_continuous passes; rtp_max_gap
// fails on it.
func TestRun_RTPMaxGapPause(t *testing.T) {
	s := runScenario(t, "```mermaid\nsequenceDiagram\n"+
		"  %% @name rtp-pause\n"+
		"  %% @timeout 30s\n"+
		"  %% @participant.UAC bind=127.0.0.1:16268 transport=udp\n"+
		"  %% @participant.UAS bind=127.0.0.1:16269 transport=udp\n"+
		"  participant UAC\n  participant UAS\n"+
		"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n"+
		"  %% @media sendrecv 4s\n"+
		"  %% @media.play UAS="+audioFile(t, "tone-1khz.wav")+"\n"+
		"  %% @media.playCount 2\n"+
		"  %% @assert.media UAC rtp_continuous\n"+
		"  %% @assert.media UAC rtp_max_gap=300ms\n"+
		"  Note over UAC,UAS: a pause between plays\n"+
		"  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n")
	if s.Passed || !strings.Contains(s.Reason, "rtp_max_gap") {
		t.Fatalf("passed=%v reason=%q, want the pause to fail rtp_max_gap", s.Passed, s.Reason)
	}
}
