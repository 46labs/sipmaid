package parser

import (
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/types"
)

func TestExtractMermaidBlock(t *testing.T) {
	input := "# Test\n\nSome text.\n\n```mermaid\nsequenceDiagram\n  participant UAC\n  UAC->>UAS: INVITE\n```\n\nMore text.\n"

	block, err := extractMermaidBlock(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if block != "sequenceDiagram\n  participant UAC\n  UAC->>UAS: INVITE" {
		t.Errorf("unexpected block:\n%s", block)
	}
}

func TestExtractMermaidBlockNoBlock(t *testing.T) {
	input := "# No mermaid here\n\nJust text.\n"
	_, err := extractMermaidBlock(input)
	if err == nil {
		t.Fatal("expected error for missing mermaid block")
	}
}

func TestExtractMermaidBlockRawMermaid(t *testing.T) {
	input := "sequenceDiagram\n  participant UAC\n  UAC->>UAS: INVITE"
	block, err := extractMermaidBlock(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if block != input {
		t.Errorf("expected raw input back, got:\n%s", block)
	}
}

func TestParseTestConfig(t *testing.T) {
	input := `sequenceDiagram
  %% @name basic-call
  %% @description A basic SIP call
  %% @tags smoke, media
  %% @timeout 30s
  %% @participant.UAC bind=0.0.0.0:5060 transport=udp
  %% @participant.UAS bind=0.0.0.0:5062 transport=udp
  %% @participant.DUT type=passthrough target=10.0.0.1:5060
  %% @media.codec PCMU
  %% @media.sample_rate 8000
  %% @setup.run provisioning.CreateTrunk
  %% @setup.params {"name":"test"}
  %% @teardown.run provisioning.DeleteTrunk

  participant UAC
  participant DUT
  participant UAS

  UAC->>DUT: INVITE
`

	td, err := Parse(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if td.Name != "basic-call" {
		t.Errorf("name: expected 'basic-call', got %q", td.Name)
	}
	if td.Description != "A basic SIP call" {
		t.Errorf("description: got %q", td.Description)
	}
	if len(td.Tags) != 2 || td.Tags[0] != "smoke" || td.Tags[1] != "media" {
		t.Errorf("tags: got %v", td.Tags)
	}
	if td.Timeout != 30*time.Second {
		t.Errorf("timeout: got %v", td.Timeout)
	}
	if td.MediaDefaults.Codec != "PCMU" {
		t.Errorf("codec: got %q", td.MediaDefaults.Codec)
	}
	if td.MediaDefaults.SampleRate != 8000 {
		t.Errorf("sample_rate: got %d", td.MediaDefaults.SampleRate)
	}
	if td.Setup.Run != "provisioning.CreateTrunk" {
		t.Errorf("setup.run: got %q", td.Setup.Run)
	}
	if td.Teardown.Run != "provisioning.DeleteTrunk" {
		t.Errorf("teardown.run: got %q", td.Teardown.Run)
	}

	uac := findParticipant(td, "UAC")
	if uac == nil {
		t.Fatal("UAC not found")
	}
	if uac.Bind != "0.0.0.0:5060" {
		t.Errorf("UAC bind: got %q", uac.Bind)
	}

	dut := findParticipant(td, "DUT")
	if dut == nil {
		t.Fatal("DUT not found")
	}
	if dut.Type != types.ParticipantTypeDUT {
		t.Errorf("DUT type: expected DUT, got %v", dut.Type)
	}
	if dut.Target != "10.0.0.1:5060" {
		t.Errorf("DUT target: got %q", dut.Target)
	}
}

func findParticipant(td *types.TestDefinition, name string) *types.Participant {
	for i := range td.Participants {
		if td.Participants[i].Name == name {
			return &td.Participants[i]
		}
	}
	return nil
}

func TestParseMessages(t *testing.T) {
	input := `sequenceDiagram
  participant UAC
  participant UAS

  %% @timeout 5s
  %% @header From: <sip:alice@example.com>
  %% @header Contact: <sip:alice@10.0.0.1:5060>
  UAC->>UAS: INVITE

  UAS-->>UAC: 100 Trying

  %% @timeout 3s
  UAS->>UAC: 200 OK

  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`

	td, err := Parse(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(td.Steps) != 6 {
		t.Fatalf("expected 6 steps, got %d", len(td.Steps))
	}

	invite := td.Steps[0]
	if invite.From != "UAC" || invite.To != "UAS" {
		t.Errorf("step 0: from=%q to=%q", invite.From, invite.To)
	}
	if invite.Method != "INVITE" {
		t.Errorf("step 0: method=%q", invite.Method)
	}
	if invite.Type != types.StepTypeSend {
		t.Errorf("step 0: type=%v", invite.Type)
	}
	if invite.Timeout != 5*time.Second {
		t.Errorf("step 0: timeout=%v", invite.Timeout)
	}
	if invite.Headers["From"] != "<sip:alice@example.com>" {
		t.Errorf("step 0: From header=%q", invite.Headers["From"])
	}
	if invite.Headers["Contact"] != "<sip:alice@10.0.0.1:5060>" {
		t.Errorf("step 0: Contact header=%q", invite.Headers["Contact"])
	}

	trying := td.Steps[1]
	if !trying.Dashed {
		t.Error("step 1: expected dashed")
	}
	if trying.StatusCode != 100 {
		t.Errorf("step 1: status=%d", trying.StatusCode)
	}
	if !trying.IsProvisional() {
		t.Error("step 1: expected provisional")
	}

	ok := td.Steps[2]
	if ok.StatusCode != 200 {
		t.Errorf("step 2: status=%d", ok.StatusCode)
	}
	if ok.Timeout != 3*time.Second {
		t.Errorf("step 2: timeout=%v", ok.Timeout)
	}
}

func TestParseMediaStep(t *testing.T) {
	input := `sequenceDiagram
  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 5s
  %% @media.play audio/reference.wav
  %% @media.verify both
  %% @media.threshold 0.85
  Note over UAC,UAS: RTP Media

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`

	td, err := Parse(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var mediaStep *types.Step
	for i := range td.Steps {
		if td.Steps[i].Media != nil {
			mediaStep = &td.Steps[i]
			break
		}
	}

	if mediaStep == nil {
		t.Fatal("no step with media config found")
	}
	if mediaStep.Media.Direction != types.MediaDirectionSendRecv {
		t.Errorf("media direction: got %q", mediaStep.Media.Direction)
	}
	if mediaStep.Media.Duration != 5*time.Second {
		t.Errorf("media duration: got %v", mediaStep.Media.Duration)
	}
	if mediaStep.Media.PlayFile != "audio/reference.wav" {
		t.Errorf("media play: got %q", mediaStep.Media.PlayFile)
	}
	if mediaStep.Media.Verify != types.MediaVerifyBoth {
		t.Errorf("media verify: got %q", mediaStep.Media.Verify)
	}
	if mediaStep.Media.Threshold != 0.85 {
		t.Errorf("media threshold: got %f", mediaStep.Media.Threshold)
	}
}

func TestParseNoteAttribute(t *testing.T) {
	input := `sequenceDiagram
  participant UAC
  participant UAS

  Note right of UAC: @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
`

	td, err := Parse(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(td.Steps) != 2 {
		t.Fatalf("expected 2 steps, got %d", len(td.Steps))
	}
	if td.Steps[0].Timeout != 5*time.Second {
		t.Errorf("step 0: timeout=%v, expected 5s", td.Steps[0].Timeout)
	}
}

func TestParseMarkdownWrapped(t *testing.T) {
	input := "# My Test\n\nDescription here.\n\n```mermaid\nsequenceDiagram\n  %% @name wrapped-test\n  participant UAC\n  participant UAS\n  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n```\n"

	td, err := Parse(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if td.Name != "wrapped-test" {
		t.Errorf("name: got %q", td.Name)
	}
	if len(td.Steps) != 2 {
		t.Errorf("expected 2 steps, got %d", len(td.Steps))
	}
}

func TestParseSRTPParticipant(t *testing.T) {
	input := `sequenceDiagram
  %% @name srtp-call
  %% @participant.UAC bind=0.0.0.0:5060 transport=tls tls_insecure=true srtp=sdes srtp_crypto=AES_CM_128_HMAC_SHA1_80
  %% @participant.UAS bind=0.0.0.0:5062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	uac := findParticipant(td, "UAC")
	if uac == nil {
		t.Fatal("UAC not found")
	}
	if uac.SRTP != "sdes" {
		t.Errorf("UAC srtp: expected 'sdes', got %q", uac.SRTP)
	}
	if uac.SRTPCrypto != "AES_CM_128_HMAC_SHA1_80" {
		t.Errorf("UAC srtp_crypto: expected 'AES_CM_128_HMAC_SHA1_80', got %q", uac.SRTPCrypto)
	}

	uas := findParticipant(td, "UAS")
	if uas == nil {
		t.Fatal("UAS not found")
	}
	if uas.SRTP != "" {
		t.Errorf("UAS srtp: expected empty, got %q", uas.SRTP)
	}
}

func TestParseTLSParticipant(t *testing.T) {
	input := `sequenceDiagram
  %% @name tls-call
  %% @participant.UAC bind=0.0.0.0:5061 transport=tls tls_insecure=true tls_server_name=zone.dallas.sbc.peeredge.test
  %% @participant.DUT type=passthrough target=10.0.0.1:5061
  %% @participant.UAS bind=0.0.0.0:5062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  UAC->>DUT: INVITE
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	uac := findParticipant(td, "UAC")
	if uac == nil {
		t.Fatal("UAC not found")
	}
	if uac.Transport != "tls" {
		t.Errorf("UAC transport: expected tls, got %q", uac.Transport)
	}
	if !uac.TLSInsecure {
		t.Error("UAC tls_insecure: expected true")
	}
	if uac.TLSServerName != "zone.dallas.sbc.peeredge.test" {
		t.Errorf("UAC tls_server_name: got %q", uac.TLSServerName)
	}

	uas := findParticipant(td, "UAS")
	if uas == nil {
		t.Fatal("UAS not found")
	}
	if uas.TLSInsecure {
		t.Error("UAS tls_insecure: should be false for UDP participant")
	}
}
