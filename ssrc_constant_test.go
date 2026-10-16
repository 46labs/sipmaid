package sipmaid

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRun_SSRCConstantAcrossFork: a re-INVITE that changes codec runs on a
// fork with a new SSRC. Each media step sees one SSRC, but ssrc_constant,
// judged over the whole call, fails and names both.
func TestRun_SSRCConstantAcrossFork(t *testing.T) {
	tone, err := filepath.Abs("audio/tone-440.wav")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	uac, uas := freeUDPAddr(t, used), freeUDPAddr(t, used)
	media := "  %% @media sendrecv 2s\n" +
		"  %% @media.play UAS=" + tone + "\n" +
		"  %% @assert.media UAC ssrc_constant\n" +
		"  Note over UAC,UAS: media\n"
	scenario := "```mermaid\nsequenceDiagram\n" +
		"  %% @name ssrc-constant-fork\n" +
		"  %% @timeout 20s\n" +
		"  %% @participant.UAC bind=" + uac + " transport=udp\n" +
		"  %% @participant.UAS bind=" + uas + " transport=udp\n" +
		"  participant UAC\n  participant UAS\n" +
		"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n" +
		media +
		"  %% @sdp.codec PCMA\n" +
		"  UAS->>UAC: INVITE\n  UAC->>UAS: 200 OK\n  UAS->>UAC: ACK\n" +
		media +
		"  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n"
	dir := t.TempDir()
	p := filepath.Join(dir, "ssrc.md")
	if err := os.WriteFile(p, []byte(scenario), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, _ := readReport(t, dir, []string{p})
	if len(rep.Scenarios) != 1 {
		t.Fatalf("scenarios = %d, want 1", len(rep.Scenarios))
	}
	s := rep.Scenarios[0]
	if s.Passed || !strings.Contains(s.Reason, "ssrc_constant") || strings.Count(s.Reason, "ssrc=") != 2 {
		t.Fatalf("passed=%v reason=%q, want ssrc_constant failing with 2 SSRCs", s.Passed, s.Reason)
	}
}
