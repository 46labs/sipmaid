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
	t.Parallel()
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

// TestRun_RTPAbsent: rtp_absent passes on a step where neither side plays,
// and fails on one where the UAS plays to the UAC.
func TestRun_RTPAbsent(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, play string
		pass       bool
	}{
		{"silent", "", true},
		{"playing", "  %% @media.play UAS=" + audioFile(t, "tone-1khz.wav") + "\n", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := runScenario(t, "```mermaid\nsequenceDiagram\n"+
				"  %% @name rtp-absent\n"+
				"  %% @timeout 30s\n"+
				"  %% @participant.UAC bind=127.0.0.1:16276 transport=udp\n"+
				"  %% @participant.UAS bind=127.0.0.1:16277 transport=udp\n"+
				"  participant UAC\n  participant UAS\n"+
				"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n"+
				"  %% @media sendrecv 1s\n"+
				tt.play+
				"  %% @assert.media UAC rtp_absent\n"+
				"  Note over UAC,UAS: media window\n"+
				"  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n")
			if s.Passed != tt.pass || (!tt.pass && !strings.Contains(s.Reason, "rtp_absent")) {
				t.Fatalf("passed=%v reason=%q, want passed=%v", s.Passed, s.Reason, tt.pass)
			}
		})
	}
}

// TestRun_DTMFMaxGap: a run of digits is RTP every 20 ms, so the UAS sees
// no gap over 100 ms; the events count toward rtp_max_gap.
func TestRun_DTMFMaxGap(t *testing.T) {
	t.Parallel()
	s := runScenario(t, "```mermaid\nsequenceDiagram\n"+
		"  %% @name dtmf-gap\n"+
		"  %% @timeout 30s\n"+
		"  %% @participant.UAC bind=127.0.0.1:16282 transport=udp\n"+
		"  %% @participant.UAS bind=127.0.0.1:16283 transport=udp\n"+
		"  participant UAC\n  participant UAS\n"+
		"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n"+
		"  %% @media sendrecv 100ms\n"+
		"  %% @media.dtmf UAC=1234567890*#1234567890*#\n"+
		"  %% @assert.media UAS rtp_max_gap=100ms\n"+
		"  Note over UAC,UAS: digits\n"+
		"  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n")
	if !s.Passed {
		t.Fatalf("reason=%q", s.Reason)
	}
}

// TestRun_DTMFThenPlay: audio, digits, then audio again keep one timeline:
// the RTP clock runs on from when the digits were due to end, so the UAS
// times the second play's packets as continuous with the first's.
func TestRun_DTMFThenPlay(t *testing.T) {
	t.Parallel()
	s := runScenario(t, "```mermaid\nsequenceDiagram\n"+
		"  %% @name dtmf-then-play\n"+
		"  %% @timeout 30s\n"+
		"  %% @participant.UAC bind=127.0.0.1:16284 transport=udp\n"+
		"  %% @participant.UAS bind=127.0.0.1:16285 transport=udp\n"+
		"  participant UAC\n  participant UAS\n"+
		"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n"+
		"  %% @media sendrecv 1s\n"+
		"  %% @media.play UAC="+audioFile(t, "tone-1khz.wav")+"\n"+
		"  %% @media.dtmf UAC=1234567890*#1234567890*#\n"+
		"  Note over UAC,UAS: audio then digits\n"+
		"  %% @media sendrecv 1s\n"+
		"  %% @media.play UAC="+audioFile(t, "tone-1khz.wav")+"\n"+
		"  %% @assert.media UAS rtp_continuous\n"+
		"  Note over UAC,UAS: audio again\n"+
		"  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n")
	if !s.Passed {
		t.Fatalf("reason=%q", s.Reason)
	}
}
