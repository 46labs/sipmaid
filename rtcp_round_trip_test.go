package sipmaid

import (
	"strings"
	"testing"
)

// TestRun_RTCPRoundTripOneWay: the UAS runs without RTCP, so no report echoes
// the UAC's SRs, and rtcp_round_trip fails once the collectors ran to the
// ceiling.
func TestRun_RTCPRoundTripOneWay(t *testing.T) {
	t.Parallel()
	tone := audioFile(t, "tone-440.wav")
	s := runScenario(t, "```mermaid\nsequenceDiagram\n"+
		"  %% @name rtcp-one-way\n"+
		"  %% @timeout 30s\n"+
		"  %% @participant.UAC bind=127.0.0.1:16260 transport=udp\n"+
		"  %% @participant.UAS bind=127.0.0.1:16261 transport=udp rtcp=off\n"+
		"  participant UAC\n  participant UAS\n"+
		"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n"+
		"  %% @media sendrecv 1s\n"+
		"  %% @media.play UAC="+tone+"\n"+
		"  %% @media.play UAS="+tone+"\n"+
		"  %% @assert.media UAC rtcp_round_trip\n"+
		"  Note over UAC,UAS: one-way RTCP\n"+
		"  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n")
	if s.Passed {
		t.Fatal("one-way RTCP passed rtcp_round_trip")
	}
	// The UAC sent SRs: the missing echo is the UAS's, not a silent call's.
	if !strings.Contains(s.Reason, "rtcp_round_trip") || !strings.Contains(s.Reason, "round_trips=0") || strings.Contains(s.Reason, "sr_sent=0") {
		t.Errorf("reason = %q, want the rtcp_round_trip failure with SRs sent", s.Reason)
	}
}

// TestRun_RTCPReportChecksWait: a 1s step ends before diago's first report;
// the collectors run on until one lands, so the report-block checks judge it.
func TestRun_RTCPReportChecksWait(t *testing.T) {
	t.Parallel()
	tone := audioFile(t, "tone-440.wav")
	a, b := freeUDPAddr(t), freeUDPAddr(t)
	s := runScenario(t, "```mermaid\nsequenceDiagram\n"+
		"  %% @name rtcp-report-wait\n"+
		"  %% @timeout 30s\n"+
		"  %% @participant.UAC bind="+a+" transport=udp\n"+
		"  %% @participant.UAS bind="+b+" transport=udp\n"+
		"  participant UAC\n  participant UAS\n"+
		"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n"+
		"  %% @media sendrecv 1s\n"+
		"  %% @media.play UAC="+tone+"\n"+
		"  %% @media.play UAS="+tone+"\n"+
		"  %% @assert.media both rtcp_report_ssrc_known rtcp_loss_none\n"+
		"  Note over UAC,UAS: reports\n"+
		"  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n")
	if !s.Passed {
		t.Fatalf("report-block checks failed: %s", s.Reason)
	}
}
