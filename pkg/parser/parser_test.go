package parser

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
  %% @media.echoMode true
  %% @media.playCount 5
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
	if !mediaStep.Media.EchoMode {
		t.Errorf("media EchoMode: got %v", mediaStep.Media.EchoMode)
	}
	if float64(mediaStep.Media.PlayCount) != 5 {
		t.Errorf("media playCount: got %d", mediaStep.Media.PlayCount)
	}
	if mediaStep.Media.PlayGap != "" {
		t.Errorf("media playGap: got %q, want unset", mediaStep.Media.PlayGap)
	}
}

func TestParseMediaPlayGap(t *testing.T) {
	for _, tc := range []struct {
		value string
		gap   time.Duration
		ok    bool
	}{
		{"0s", 0, true},
		{"250ms", 250 * time.Millisecond, true},
		{"-1s", 0, false},
		{"soon", 0, false},
	} {
		td, err := Parse("sequenceDiagram\n  participant UAC\n  participant UAS\n  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n  %% @media sendrecv 2s\n  %% @media.play audio/reference.wav\n  %% @media.playCount 2\n  %% @media.playGap " + tc.value + "\n  Note over UAC,UAS: media\n")
		if err != nil {
			t.Fatalf("%s: %v", tc.value, err)
		}
		var mc *types.MediaConfig
		for _, s := range td.Steps {
			if s.Media != nil {
				mc = s.Media
			}
		}
		if mc == nil || mc.PlayGap != tc.value {
			t.Fatalf("%s: raw value not kept: %+v", tc.value, mc)
		}
		if gap, ok := mc.PlayGapDuration(); gap != tc.gap || ok != tc.ok {
			t.Errorf("playGap %q: got %v %v, want %v %v", tc.value, gap, ok, tc.gap, tc.ok)
		}
	}
}

func TestParseMediaPlayBurstVerifyMin(t *testing.T) {
	for _, tc := range []struct {
		burst, min string
		frames     int
		burstOK    bool
		score      float64
		minOK      bool
	}{
		{"3", "0.95", 3, true, 0.95, true},
		{"0", "1", 0, true, 1, true},
		{"-1", "0", 0, false, 0, false},
		{"many", "1.5", 0, false, 0, false},
		{"2.5", "high", 0, false, 0, false},
	} {
		td, err := Parse("sequenceDiagram\n  participant UAC\n  participant UAS\n  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n  %% @media sendrecv 2s\n  %% @media.play audio/reference.wav\n  %% @media.verify uas\n  %% @media.playCount 2\n  %% @media.playBurst " + tc.burst + "\n  %% @media.verifyMin " + tc.min + "\n  Note over UAC,UAS: media\n")
		require.NoError(t, err, "%s %s", tc.burst, tc.min)
		var mc *types.MediaConfig
		for _, s := range td.Steps {
			if s.Media != nil {
				mc = s.Media
			}
		}
		require.NotNil(t, mc)
		assert.Equal(t, tc.burst, mc.PlayBurst, "raw playBurst kept")
		assert.Equal(t, tc.min, mc.VerifyMin, "raw verifyMin kept")
		frames, ok := mc.PlayBurstFrames()
		assert.Equal(t, tc.frames, frames, "playBurst %q", tc.burst)
		assert.Equal(t, tc.burstOK, ok, "playBurst %q", tc.burst)
		score, ok := mc.VerifyMinScore()
		assert.InDelta(t, tc.score, score, 1e-9, "verifyMin %q", tc.min)
		assert.Equal(t, tc.minOK, ok, "verifyMin %q", tc.min)
	}
}

func TestParseMediaPlayLate(t *testing.T) {
	for _, tc := range []struct {
		value string
		every int
		ok    bool
	}{
		{"25", 25, true},
		{"2", 2, true},
		{"0", 0, true},
		{"1", 0, false},
		{"-3", 0, false},
		{"often", 0, false},
	} {
		td, err := Parse("sequenceDiagram\n  participant UAC\n  participant UAS\n  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n  %% @media sendrecv 2s\n  %% @media.play audio/reference.wav\n  %% @media.playLate " + tc.value + "\n  Note over UAC,UAS: media\n")
		require.NoError(t, err, tc.value)
		var mc *types.MediaConfig
		for _, s := range td.Steps {
			if s.Media != nil {
				mc = s.Media
			}
		}
		require.NotNil(t, mc)
		assert.Equal(t, tc.value, mc.PlayLate, "raw playLate kept")
		every, ok := mc.PlayLateEvery()
		assert.Equal(t, tc.every, every, "playLate %q", tc.value)
		assert.Equal(t, tc.ok, ok, "playLate %q", tc.value)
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

func TestParseWSSParticipant(t *testing.T) {
	input := `sequenceDiagram
  %% @name wss-call
  %% @participant.UAC bind=127.0.0.1:15064 transport=wss tls_insecure=true origin=https://portal.test domain=sipmaid-dut auth_user=alice auth_pass=secret media=webrtc video=recvonly
  %% @participant.DUT type=passthrough target=127.0.0.1:5063 transport=wss
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  UAC->>DUT: INVITE
  DUT-->>UAC: 200 OK
  %% @assert.sdp.video declined
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	uac := findParticipant(td, "UAC")
	if uac == nil {
		t.Fatal("UAC not found")
	}
	if uac.Transport != "wss" {
		t.Errorf("UAC transport: expected wss, got %q", uac.Transport)
	}
	if !uac.TLSInsecure {
		t.Error("UAC tls_insecure: expected true")
	}
	if uac.Origin != "https://portal.test" {
		t.Errorf("UAC origin: got %q", uac.Origin)
	}
	if uac.Domain != "sipmaid-dut" || uac.AuthUser != "alice" || uac.AuthPass != "secret" {
		t.Errorf("UAC credentials: got domain=%q user=%q pass=%q", uac.Domain, uac.AuthUser, uac.AuthPass)
	}
	if uac.Media != "webrtc" || uac.Video != "recvonly" {
		t.Errorf("UAC media: got media=%q video=%q", uac.Media, uac.Video)
	}
	if uas := findParticipant(td, "UAS"); uas == nil || uas.Origin != "" || uas.Video != "" {
		t.Errorf("UAS origin: expected empty, got %v", uas)
	}
	want := types.AssertRule{Domain: types.AssertSDP, Subject: "video", Operator: types.AssertEquals, Value: "declined"}
	if got := td.Steps[1].Assertions; len(got) != 1 || got[0] != want {
		t.Errorf("video assertion: got %+v, want %+v", got, want)
	}
}

func TestParseMediaDTMFAndCodec(t *testing.T) {
	input := `sequenceDiagram
  %% @name dtmf
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp codec=opus
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %% @media sendrecv 3s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.dtmf UAC=12*#
  %% @media.dtmf garbage
  %% @media.hold UAC, UAS
  %% @assert.media UAS dtmf=12*#
  Note over UAC,UAS: media
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if uac := findParticipant(td, "UAC"); uac == nil || uac.Codec != "opus" {
		t.Fatalf("UAC codec: got %v", uac)
	}
	var media *types.Step
	for i := range td.Steps {
		if td.Steps[i].Type == types.StepTypeMedia {
			media = &td.Steps[i]
		}
	}
	if media == nil || media.Media == nil {
		t.Fatal("no media step")
	}
	if got := media.Media.Hold; !slices.Equal(got, []string{"UAC", "UAS"}) {
		t.Fatalf("Hold: got %v", got)
	}
	if got := media.Media.DTMF["UAC"]; got != "12*#" {
		t.Fatalf("DTMF: got %q", got)
	}
	if len(media.Media.DTMF) != 1 {
		t.Fatalf("malformed @media.dtmf must be dropped, got %v", media.Media.DTMF)
	}
	found := false
	for _, a := range media.Media.Assertions {
		if a.Participant == "UAS" && a.Properties["dtmf"] == "12*#" {
			found = true
		}
	}
	if !found {
		t.Fatalf("dtmf property not parsed: %+v", media.Media.Assertions)
	}
}

func TestParseDialogAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @dialog original
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK

  %% @dialog consult
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	assert.Equal(t, "original", td.Steps[0].Dialog)
	assert.Equal(t, "original", td.Steps[1].Dialog)
	assert.Equal(t, "consult", td.Steps[2].Dialog)
}

func TestParseAssertAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.header Contact present
  %% @assert.allow contains REFER, NOTIFY
`
	td, err := Parse(input)
	require.NoError(t, err)
	step := td.Steps[1]
	require.Len(t, step.Assertions, 2)
	assert.Equal(t, types.AssertHeader, step.Assertions[0].Domain)
	assert.Equal(t, "Contact", step.Assertions[0].Subject)
	assert.Equal(t, types.AssertPresent, step.Assertions[0].Operator)
	assert.Equal(t, types.AssertAllow, step.Assertions[1].Domain)
	assert.Equal(t, types.AssertContains, step.Assertions[1].Operator)
	assert.Equal(t, "REFER, NOTIFY", step.Assertions[1].Value)
}

func TestParseBranchAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 180 Ringing
  %% @branch A
  UAS->>UAC: 180 Ringing
  %% @branch B
  UAS->>UAC: 200 OK
  %% @branch B
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.Len(t, td.Steps, 4)
	// @branch attaches POST-step to the preceding step.
	assert.Equal(t, "", td.Steps[0].Branch, "INVITE has no branch")
	assert.Equal(t, "A", td.Steps[1].Branch, "first 180 -> A")
	assert.Equal(t, "B", td.Steps[2].Branch, "second 180 -> B")
	assert.Equal(t, "B", td.Steps[3].Branch, "200 -> B")
}

func TestParseBranchEmptyValueRecordsEmpty(t *testing.T) {
	// `%% @branch` with no value parses to an empty Branch (no warning
	// is generated; the empty value is stored). The matcher treats
	// step.Branch == "" as "no branch scoping", so this is effectively
	// a no-op — but the parser must not crash or drop the step.
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %% @branch
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.Len(t, td.Steps, 1)
	assert.Equal(t, "", td.Steps[0].Branch)
}

func TestParseBranchMultipleOnSameStepLastWins(t *testing.T) {
	// Two @branch annotations on one step. The parser processes them in
	// order; the second overwrites the first. Documenting the actual
	// behavior so future readers know last-wins is the contract.
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAS->>UAC: 180 Ringing
  %% @branch A
  %% @branch B
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.Len(t, td.Steps, 1)
	assert.Equal(t, "B", td.Steps[0].Branch, "second @branch overrides the first")
}

func TestParseBranchOnRequestAndResponseSteps(t *testing.T) {
	// @branch is post-step and applies regardless of message kind.
	// Verify both a request step (ACK) and a response step (180) can
	// carry @branch.
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAS->>UAC: 180 Ringing
  %% @branch B
  UAC->>UAS: ACK
  %% @branch B
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.Len(t, td.Steps, 2)
	assert.Equal(t, "B", td.Steps[0].Branch, "@branch attaches to response step")
	assert.Equal(t, "B", td.Steps[1].Branch, "@branch attaches to request step")
}

func TestParseBranchBeforeAnyStepWarns(t *testing.T) {
	// A `%% @branch X` placed before any wire step (lastStepIndex == -1)
	// must produce a parser warning and not crash. Mirrors the @cseq
	// warning behavior since both share the same post-step attach path.
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @branch A
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.Len(t, td.Steps, 1)
	assert.Equal(t, "", td.Steps[0].Branch, "@branch before any step does not bleed into the next step")
	found := false
	for _, w := range td.Warnings {
		if strings.Contains(w, "@branch") {
			found = true
			break
		}
	}
	assert.True(t, found, "expected a parser warning when @branch precedes any step; got warnings=%v", td.Warnings)
}

func TestParseBranchNotInherited(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 180 Ringing
  %% @branch A
  UAS->>UAC: 200 OK
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.Len(t, td.Steps, 3)
	// @branch is post-step, NOT carry-forward: the 200 (no own @branch)
	// must not inherit A from the prior step.
	assert.Equal(t, "A", td.Steps[1].Branch)
	assert.Equal(t, "", td.Steps[2].Branch, "@branch must not inherit to the next step")
}

func TestParseSDPAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @sdp.direction inactive
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Steps[0].SDP)
	assert.Equal(t, "inactive", td.Steps[0].SDP.Direction)
}

func TestParseSDPPtime(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @sdp.ptime 30
  UAC->>UAS: INVITE
  %% @sdp.ptime twenty
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Steps[0].SDP)
	assert.Equal(t, 30, td.Steps[0].SDP.Ptime)
	assert.Nil(t, td.Steps[1].SDP, "an invalid value sets nothing")
}

func TestParseBodyAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @body.type message/sipfrag
  %% @body.content SIP/2.0 200 OK
  UAC->>UAS: NOTIFY
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Steps[0].StructuredBody)
	assert.Equal(t, "message/sipfrag", td.Steps[0].StructuredBody.ContentType)
	assert.Equal(t, "SIP/2.0 200 OK", td.Steps[0].StructuredBody.Content)
}

func TestParseBenchmarkAnnotations(t *testing.T) {
	input := `sequenceDiagram
  %% @cps 500
  %% @concurrency 200
  %% @duration 300s
  %% @from random +1NXXNXXXXXX
  %% @to file numbers/dest.csv
  %% @participant.UAC bind=0.0.0.0:0 transport=udp
  %% @participant.UAS bind=0.0.0.0:0 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Benchmark)
	assert.Equal(t, 500, td.Benchmark.CPS)
	assert.Equal(t, 200, td.Benchmark.Concurrency)
	assert.Equal(t, 300*time.Second, td.Benchmark.Duration)
	require.NotNil(t, td.From)
	assert.Equal(t, types.GenerateRandom, td.From.Type)
	assert.Equal(t, "+1NXXNXXXXXX", td.From.Pattern)
	require.NotNil(t, td.To)
	assert.Equal(t, types.GenerateFile, td.To.Type)
	assert.Equal(t, "numbers/dest.csv", td.To.File)
}

func TestParseBenchmarkCalls(t *testing.T) {
	input := `sequenceDiagram
  %% @cps 10
  %% @concurrency 5
  %% @calls 500
  %% @participant.UAC bind=0.0.0.0:0 transport=udp
  %% @participant.UAS bind=0.0.0.0:0 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Benchmark)
	assert.Equal(t, 500, td.Benchmark.Calls)
}

func TestParseMediaAssertAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 3s
  %% @assert.media UAC srtp=sdes crypto=AES_CM_128_HMAC_SHA1_80
  %% @assert.media UAS rtp=plain
  %% @assert.media both bidirectional ssrc_stable
  Note over UAC,UAS: RTP Media
`
	td, err := Parse(input)
	require.NoError(t, err)
	var mediaStep *types.Step
	for i := range td.Steps {
		if td.Steps[i].Type == types.StepTypeMedia {
			mediaStep = &td.Steps[i]
			break
		}
	}
	require.NotNil(t, mediaStep)
	require.NotNil(t, mediaStep.Media)
	require.Len(t, mediaStep.Media.Assertions, 3)
	assert.Equal(t, "UAC", mediaStep.Media.Assertions[0].Participant)
	assert.Equal(t, "sdes", mediaStep.Media.Assertions[0].Properties["srtp"])
	assert.Equal(t, "both", mediaStep.Media.Assertions[2].Participant)
	assert.Contains(t, mediaStep.Media.Assertions[2].Checks, "bidirectional")
	assert.Contains(t, mediaStep.Media.Assertions[2].Checks, "ssrc_stable")
}

func TestParseAssertSDPAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.sdp.crypto AES_CM_128_HMAC_SHA1_80
  %% @assert.sdp.rtcp-mux present
  %% @assert.sdp.direction sendrecv
  %% @assert.sdp.codec absent G729
  %% @assert.sdp.origin next
`
	td, err := Parse(input)
	require.NoError(t, err)
	step := td.Steps[1]
	require.Len(t, step.Assertions, 5)
	assert.Equal(t, types.AssertSDP, step.Assertions[0].Domain)
	assert.Equal(t, "crypto", step.Assertions[0].Subject)
	assert.Equal(t, types.AssertEquals, step.Assertions[0].Operator)
	assert.Equal(t, "AES_CM_128_HMAC_SHA1_80", step.Assertions[0].Value)
	assert.Equal(t, "rtcp-mux", step.Assertions[1].Subject)
	assert.Equal(t, types.AssertPresent, step.Assertions[1].Operator)
	assert.Equal(t, "codec", step.Assertions[3].Subject)
	assert.Equal(t, types.AssertAbsent, step.Assertions[3].Operator)
	assert.Equal(t, "G729", step.Assertions[3].Value)
	assert.Equal(t, "origin", step.Assertions[4].Subject)
	assert.Equal(t, types.AssertNext, step.Assertions[4].Operator)
	assert.Empty(t, step.Assertions[4].Value)
}

func TestParseAssertBodyAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: NOTIFY
  %% @assert.body.type equals message/sipfrag
  %% @assert.body.content contains 200 OK
`
	td, err := Parse(input)
	require.NoError(t, err)
	step := td.Steps[0]
	require.Len(t, step.Assertions, 2)
	assert.Equal(t, types.AssertBody, step.Assertions[0].Domain)
	assert.Equal(t, "type", step.Assertions[0].Subject)
	assert.Equal(t, types.AssertEquals, step.Assertions[0].Operator)
	assert.Equal(t, "message/sipfrag", step.Assertions[0].Value)
	assert.Equal(t, "content", step.Assertions[1].Subject)
	assert.Equal(t, types.AssertContains, step.Assertions[1].Operator)
	assert.Equal(t, "200 OK", step.Assertions[1].Value)
}

func TestParsePassThresholdAndMediaSample(t *testing.T) {
	input := `sequenceDiagram
  %% @cps 1000
  %% @concurrency 500
  %% @duration 60s
  %% @pass.threshold 99
  %% @media.sample 5
  %% @from random +1NXXNXXXXXX
  %% @to random +1NXXNXXXXXX
  %% @participant.UAC bind=0.0.0.0:0 transport=udp
  %% @participant.UAS bind=0.0.0.0:0 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Benchmark)
	assert.Equal(t, float64(99), td.Benchmark.PassThreshold)
	assert.Equal(t, new(5.0), td.Benchmark.MediaSamplePct)
}

// TestParseMediaSampleZero: an explicit 0 is kept, apart from the annotation
// being absent (the default 1%); a non-number is NaN, for validation to reject.
func TestParseMediaSampleZero(t *testing.T) {
	for _, tc := range []struct {
		line string
		want *float64
	}{
		{"%% @media.sample 0", new(0.0)},
		{"%% @cps 1", nil},
		{"%% @media.sample foo", new(math.NaN())},
	} {
		td, err := Parse("sequenceDiagram\n  %% @cps 1\n  " + tc.line + "\n  participant UAC\n  participant UAS\n  UAC->>UAS: INVITE\n")
		require.NoError(t, err)
		require.NotNil(t, td.Benchmark)
		if tc.want != nil && math.IsNaN(*tc.want) {
			require.NotNil(t, td.Benchmark.MediaSamplePct, tc.line)
			assert.True(t, math.IsNaN(*td.Benchmark.MediaSamplePct), tc.line)
			continue
		}
		assert.Equal(t, tc.want, td.Benchmark.MediaSamplePct, tc.line)
	}
}

func TestParseTeardownAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @setup.run test.provision
  %% @teardown.run test.cleanup
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Setup)
	assert.Equal(t, "test.provision", td.Setup.Run)
	require.NotNil(t, td.Teardown)
	assert.Equal(t, "test.cleanup", td.Teardown.Run)
}

func TestParseAnnotationLifetime(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @header From-User: +15551234567
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: BYE
`
	td, err := Parse(input)
	require.NoError(t, err)
	assert.Equal(t, "+15551234567", td.Steps[0].Headers["From-User"])
	_, hasFromUser := td.Steps[2].Headers["From-User"]
	assert.False(t, hasFromUser, "From-User header should not carry forward to BYE")
}

func TestParseRepeatedHeader(t *testing.T) {
	input := `sequenceDiagram
  participant UAC
  participant UAS

  %% @header From-User: +15551234567
  %% @header From-User: +15559876543
  %% @header Diversion: <sip:+12125550100@a.example>;reason=unconditional
  %% @header Diversion: <sip:+12125550101@b.example>;reason=user-busy
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	h := td.Steps[0].Headers
	assert.Equal(t, "+15559876543", h["From-User"], "a pseudo-header keeps its last value")
	assert.Equal(t, "<sip:+12125550100@a.example>;reason=unconditional"+types.HeaderRowSep+
		"<sip:+12125550101@b.example>;reason=user-busy", h["Diversion"])
}

func TestBackwardCompatibility(t *testing.T) {
	input := "# Basic Call\n\n```mermaid\nsequenceDiagram\n" +
		"  %% @name basic-call\n" +
		"  %% @description INVITE through SBC\n" +
		"  %% @tags smoke, sip\n" +
		"  %% @timeout 30s\n" +
		"  %% @participant.UAC bind=127.0.0.1:15060 transport=udp\n" +
		"  %% @participant.DUT type=passthrough target=127.0.0.1:5060\n" +
		"  %% @participant.UAS bind=127.0.0.1:15062 transport=udp\n\n" +
		"  participant UAC\n  participant DUT\n  participant UAS\n\n" +
		"  %% @header From-User: +15551234567\n" +
		"  %% @header To-User: +18005559999\n" +
		"  UAC->>DUT: INVITE\n" +
		"  DUT-->>UAC: 100 Trying\n" +
		"  DUT->>UAS: INVITE\n" +
		"  UAS->>DUT: 200 OK\n" +
		"  DUT->>UAC: 200 OK\n" +
		"  UAC->>DUT: ACK\n" +
		"  DUT->>UAS: ACK\n\n" +
		"  UAC->>DUT: BYE\n" +
		"  DUT->>UAS: BYE\n" +
		"  UAS->>DUT: 200 OK\n" +
		"  DUT->>UAC: 200 OK\n" +
		"```"

	td, err := Parse(input)
	require.NoError(t, err)
	assert.Equal(t, "basic-call", td.Name)
	assert.Nil(t, td.Benchmark, "v0.1.x tests should not trigger benchmark mode")
	assert.Len(t, td.Participants, 3)
	assert.Len(t, td.Steps, 11)
	for _, step := range td.Steps {
		assert.Empty(t, step.Dialog, "v0.1.x steps should have no explicit dialog")
		assert.Empty(t, step.Assertions, "v0.1.x steps should have no assertions")
	}
}

func TestParseTLSAssertAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=tls
  %% @participant.UAS bind=127.0.0.1:15062 transport=tls

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %% @assert.tls.version >=1.2
  %% @assert.tls.cert.san matches *.example.com
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.Len(t, td.Steps[0].Assertions, 2)
	assert.Equal(t, types.AssertTLS, td.Steps[0].Assertions[0].Domain)
	assert.Equal(t, "version", td.Steps[0].Assertions[0].Subject)
	assert.Equal(t, types.AssertTLS, td.Steps[0].Assertions[1].Domain)
	assert.Equal(t, "cert.san", td.Steps[0].Assertions[1].Subject)
	assert.Empty(t, td.Warnings, "TLS assertions should not produce warnings")
}

func TestParseICEAssertAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %% @assert.ice.candidate present
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.Len(t, td.Steps[0].Assertions, 1)
	assert.Equal(t, types.AssertICE, td.Steps[0].Assertions[0].Domain)
	assert.Equal(t, "candidate", td.Steps[0].Assertions[0].Subject)
	assert.Equal(t, types.AssertPresent, td.Steps[0].Assertions[0].Operator)
	assert.Empty(t, td.Warnings, "ICE assertions should not produce warnings")
}

func TestParseIdentityAssertAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %% @assert.identity.verified equals true
  %% @assert.identity.attestation equals A
  %% @assert.identity.origid present
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.Len(t, td.Steps[0].Assertions, 3)

	verified := td.Steps[0].Assertions[0]
	assert.Equal(t, types.AssertIdentity, verified.Domain)
	assert.Equal(t, "verified", verified.Subject)
	assert.Equal(t, types.AssertEquals, verified.Operator)
	assert.Equal(t, "true", verified.Value)

	attestation := td.Steps[0].Assertions[1]
	assert.Equal(t, types.AssertIdentity, attestation.Domain)
	assert.Equal(t, "attestation", attestation.Subject)
	assert.Equal(t, types.AssertEquals, attestation.Operator)
	assert.Equal(t, "A", attestation.Value)

	origid := td.Steps[0].Assertions[2]
	assert.Equal(t, types.AssertIdentity, origid.Domain)
	assert.Equal(t, "origid", origid.Subject)
	assert.Equal(t, types.AssertPresent, origid.Operator)

	assert.Empty(t, td.Warnings, "identity assertions should not produce warnings")
}

// TestParseUnplacedAssertions: an assertion the parser cannot parse, or that
// comes before any step, is recorded for validate instead of dropped.
func TestParseUnplacedAssertions(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @assert.header Contact present

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %% @assert.headr Contact present
  %% @assert.unknown foo bar
  %% @assert.media
  Note over UAC: @assert.headr Via present
  Note over UAC: @assert.header Via count 1
  Note over UAC: @assert.mediax UAC srtp=sdes
`
	td, err := Parse(input)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"@assert.header Contact present comes before any step",
		"@assert.headr Contact present is not a valid assertion",
		"@assert.unknown foo bar is not a valid assertion",
		"@assert.media  is not a valid assertion",
		"@assert.headr Via present is not a valid assertion",
		"@assert.mediax UAC srtp=sdes is not a valid assertion",
	}, td.Unplaced)
	require.Len(t, td.Steps[0].Assertions, 1, "a Note assertion joins the step above")
	assert.Equal(t, "Via", td.Steps[0].Assertions[0].Subject)
}

func TestParseMediaWithoutNote(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK

  %% @media sendrecv 3s
  %% @assert.media UAC srtp=sdes
  %% @assert.media both bidirectional
`
	td, err := Parse(input)
	require.NoError(t, err)

	// Should have created a media step even without a closing Note.
	var mediaStep *types.Step
	for i := range td.Steps {
		if td.Steps[i].Type == types.StepTypeMedia {
			mediaStep = &td.Steps[i]
			break
		}
	}
	require.NotNil(t, mediaStep, "media step should be created without closing Note")
	assert.Empty(t, mediaStep.From, "From should be empty — runner infers at execution time")
	assert.Empty(t, mediaStep.To, "To should be empty — runner infers at execution time")
	require.NotNil(t, mediaStep.Media)
	assert.Equal(t, types.MediaDirectionSendRecv, mediaStep.Media.Direction)
	assert.Equal(t, 3*time.Second, mediaStep.Media.Duration)
	assert.Len(t, mediaStep.Media.Assertions, 2)
}

func TestParseMediaAssertionsOnlyWithoutNote(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK

  %% @assert.media UAC srtp=sdes
`
	td, err := Parse(input)
	require.NoError(t, err)

	var mediaStep *types.Step
	for i := range td.Steps {
		if td.Steps[i].Type == types.StepTypeMedia {
			mediaStep = &td.Steps[i]
			break
		}
	}
	require.NotNil(t, mediaStep, "media step should be created for orphaned @assert.media")
	require.NotNil(t, mediaStep.Media)
	assert.Len(t, mediaStep.Media.Assertions, 1)
	assert.Equal(t, "UAC", mediaStep.Media.Assertions[0].Participant)
}

// TestParseMediaPlayPerParticipant pins the Round 11 two-arg form of
// @media.play. With only a file path, PlayFile is set (single-side play
// from step.From, existing behavior). With a participant name preceding
// the file, PlayFiles[participant] is populated, enabling bidirectional
// media via two annotations (one per side).
func TestParseMediaPlayPerParticipant(t *testing.T) {
	input := `sequenceDiagram
  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 3s
  %% @media.play UAC=audio/uac.wav
  %% @media.play UAS=audio/uas.wav
  %% @media.verify both
  Note over UAC,UAS: bidirectional

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var mediaStep *types.Step
	for i := range td.Steps {
		if td.Steps[i].Media != nil {
			mediaStep = &td.Steps[i]
			break
		}
	}
	if mediaStep == nil {
		t.Fatal("no media step")
	}
	// Two-arg form populates PlayFiles, not the default PlayFile.
	if mediaStep.Media.PlayFile != "" {
		t.Errorf("unexpected PlayFile %q — should be empty when only two-arg form is used", mediaStep.Media.PlayFile)
	}
	if got := mediaStep.Media.PlayFiles["UAC"]; got != "audio/uac.wav" {
		t.Errorf("PlayFiles[UAC]: got %q, want audio/uac.wav", got)
	}
	if got := mediaStep.Media.PlayFiles["UAS"]; got != "audio/uas.wav" {
		t.Errorf("PlayFiles[UAS]: got %q, want audio/uas.wav", got)
	}
}

// TestParseMediaPlayMixedForms verifies that the single-arg and two-arg
// forms coexist: the single-arg form sets PlayFile (step.From default),
// the two-arg form adds to PlayFiles, and the runner fires both.
func TestParseMediaPlayMixedForms(t *testing.T) {
	input := `sequenceDiagram
  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 3s
  %% @media.play audio/default.wav
  %% @media.play UAS=audio/uas.wav
  Note over UAC,UAS: mixed

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var mediaStep *types.Step
	for i := range td.Steps {
		if td.Steps[i].Media != nil {
			mediaStep = &td.Steps[i]
			break
		}
	}
	if mediaStep == nil {
		t.Fatal("no media step")
	}
	if mediaStep.Media.PlayFile != "audio/default.wav" {
		t.Errorf("PlayFile: got %q, want audio/default.wav", mediaStep.Media.PlayFile)
	}
	if got := mediaStep.Media.PlayFiles["UAS"]; got != "audio/uas.wav" {
		t.Errorf("PlayFiles[UAS]: got %q, want audio/uas.wav", got)
	}
}

func TestParseBodySipfrag(t *testing.T) {
	input := `sequenceDiagram
  participant UAC
  participant UAS

  %% @body.sipfrag 100 Trying
  UAC->>UAS: NOTIFY
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(td.Steps) != 1 {
		t.Fatalf("steps: got %d, want 1", len(td.Steps))
	}
	step := td.Steps[0]
	if step.StructuredBody == nil {
		t.Fatal("StructuredBody nil; expected sipfrag body")
	}
	if step.StructuredBody.ContentType != "message/sipfrag;version=2.0" {
		t.Errorf("ContentType: got %q, want message/sipfrag;version=2.0", step.StructuredBody.ContentType)
	}
	if step.StructuredBody.Content != "SIP/2.0 100 Trying" {
		t.Errorf("Content: got %q, want SIP/2.0 100 Trying", step.StructuredBody.Content)
	}
}

func TestParseBodySipfragInvalid(t *testing.T) {
	// Invalid sipfrag values must not produce a StructuredBody.
	cases := []string{
		"",
		"not-a-status",
		"99 too-short", // 2-digit code rejected (must be 3)
		"abc Trying",   // non-numeric code
		"200",          // missing reason
	}
	for _, v := range cases {
		input := "sequenceDiagram\n  participant UAC\n  participant UAS\n\n  %% @body.sipfrag " + v + "\n  UAC->>UAS: NOTIFY\n"
		td, err := Parse(input)
		if err != nil {
			t.Fatalf("parse %q: %v", v, err)
		}
		if len(td.Steps) == 0 {
			continue
		}
		if td.Steps[0].StructuredBody != nil && td.Steps[0].StructuredBody.ContentType == "message/sipfrag;version=2.0" {
			t.Errorf("@body.sipfrag %q produced sipfrag body but should have been rejected", v)
		}
	}
}

func TestParseReliableAnnotation(t *testing.T) {
	input := `sequenceDiagram
  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 180 Ringing
  %% @reliable
  UAC->>UAS: PRACK
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(td.Steps) != 3 {
		t.Fatalf("steps: got %d, want 3", len(td.Steps))
	}
	if td.Steps[0].Reliable {
		t.Error("INVITE should not be marked reliable")
	}
	if !td.Steps[1].Reliable {
		t.Error("180 Ringing should be marked reliable (post-step @reliable)")
	}
	if td.Steps[2].Reliable {
		t.Error("PRACK should not be marked reliable (only 1xx responses qualify)")
	}
}

func TestParseReliableOnNonProvisionalIgnored(t *testing.T) {
	// @reliable on a 2xx is meaningless; parser warns + ignores.
	input := `sequenceDiagram
  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @reliable
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if td.Steps[1].Reliable {
		t.Error("@reliable on 200 OK must NOT set Reliable=true")
	}
	if len(td.Warnings) == 0 {
		t.Error("expected a warning for @reliable on non-1xx")
	}
}

func TestParseParticipantReliable100rel(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=0.0.0.0:5060 transport=udp reliable100rel=true
  %% @participant.UAS bind=0.0.0.0:5061 transport=udp

  participant UAC
  participant UAS
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(td.Participants) != 2 {
		t.Fatalf("participants: got %d, want 2", len(td.Participants))
	}
	var uac, uas *types.Participant
	for i := range td.Participants {
		switch td.Participants[i].Name {
		case "UAC":
			uac = &td.Participants[i]
		case "UAS":
			uas = &td.Participants[i]
		}
	}
	if uac == nil || uas == nil {
		t.Fatal("UAC or UAS participant missing")
	}
	if !uac.Reliable100rel {
		t.Errorf("UAC Reliable100rel: got %v, want true", uac.Reliable100rel)
	}
	if uas.Reliable100rel {
		t.Errorf("UAS Reliable100rel: got %v, want false", uas.Reliable100rel)
	}
}

func TestParseBodyPartAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @body.part application/sdp generated
  %% @body.part application/pidf+xml file=fixtures/pidf-lo.xml cid=target123@atlanta.example.com disposition=by-reference;handling=optional
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Steps[0].StructuredBody)
	parts := td.Steps[0].StructuredBody.Parts
	require.Len(t, parts, 2)

	assert.Equal(t, "application/sdp", parts[0].ContentType)
	assert.True(t, parts[0].Generated)
	assert.Empty(t, parts[0].File)

	assert.Equal(t, "application/pidf+xml", parts[1].ContentType)
	assert.False(t, parts[1].Generated)
	assert.Equal(t, "fixtures/pidf-lo.xml", parts[1].File)
	assert.Equal(t, "target123@atlanta.example.com", parts[1].CID)
	assert.Equal(t, "by-reference;handling=optional", parts[1].Disposition)
}

func TestParseAssertBodyPartAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %% @assert.body.parts count 2
  %% @assert.body.part application/sdp count 1
  %% @assert.body.part application/pidf+xml contains <civicAddress
  %% @assert.body.part application/pidf+xml header Content-ID equals <target123@atlanta.example.com>
  %% @assert.body.part application/pidf+xml present
`
	td, err := Parse(input)
	require.NoError(t, err)
	step := td.Steps[0]
	require.Len(t, step.Assertions, 5)

	// Whole-body cardinality carries no selector.
	assert.Equal(t, types.AssertBody, step.Assertions[0].Domain)
	assert.Equal(t, "parts", step.Assertions[0].Subject)
	assert.Empty(t, step.Assertions[0].Selector)
	assert.Equal(t, types.AssertCount, step.Assertions[0].Operator)
	assert.Equal(t, "2", step.Assertions[0].Value)

	assert.Equal(t, "application/sdp", step.Assertions[1].Selector)
	assert.Equal(t, types.AssertCount, step.Assertions[1].Operator)
	assert.Equal(t, "1", step.Assertions[1].Value)

	assert.Equal(t, "application/pidf+xml", step.Assertions[2].Selector)
	assert.Equal(t, "content", step.Assertions[2].Subject)
	assert.Equal(t, types.AssertContains, step.Assertions[2].Operator)
	assert.Equal(t, "<civicAddress", step.Assertions[2].Value)

	assert.Equal(t, "header:Content-ID", step.Assertions[3].Subject)
	assert.Equal(t, types.AssertEquals, step.Assertions[3].Operator)
	assert.Equal(t, "<target123@atlanta.example.com>", step.Assertions[3].Value)

	assert.Equal(t, "content", step.Assertions[4].Subject)
	assert.Equal(t, types.AssertPresent, step.Assertions[4].Operator)
}

// "body.parts"/"body.part" must not fall through to the generic
// "body." branch, which would read them as subjects.
func TestParseAssertBodyPartNotSwallowedByGenericBody(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %% @assert.body.type equals multipart/mixed
  %% @assert.body.parts count 2
`
	td, err := Parse(input)
	require.NoError(t, err)
	step := td.Steps[0]
	require.Len(t, step.Assertions, 2)
	assert.Equal(t, "type", step.Assertions[0].Subject)
	assert.Equal(t, "multipart/mixed", step.Assertions[0].Value)
	assert.Equal(t, "parts", step.Assertions[1].Subject)
	assert.Equal(t, types.AssertCount, step.Assertions[1].Operator)
}

func TestParseSDPModeAnnotation(t *testing.T) {
	tests := []struct {
		name     string
		value    string
		wantMode string
		wantSDP  bool
		wantWarn string
	}{
		{name: "delayed", value: "delayed", wantMode: "delayed", wantSDP: true},
		{name: "early", value: "early", wantMode: "early", wantSDP: true},
		{name: "none", value: "none", wantMode: "none", wantSDP: true},
		{name: "case insensitive", value: "DELAYED", wantMode: "delayed", wantSDP: true},
		{name: "padded", value: "  delayed  ", wantMode: "delayed", wantSDP: true},
		{
			name:     "unknown value warns and leaves the default",
			value:    "late",
			wantSDP:  false,
			wantWarn: `unrecognized @sdp.mode value "late"; expected early|delayed|none`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @sdp.mode ` + tc.value + `
  UAC->>UAS: INVITE
`
			td, err := Parse(input)
			require.NoError(t, err)
			require.Len(t, td.Steps, 1)

			if !tc.wantSDP {
				assert.Nil(t, td.Steps[0].SDP)
				assert.Contains(t, td.Warnings, tc.wantWarn)
				return
			}
			require.NotNil(t, td.Steps[0].SDP)
			assert.Equal(t, tc.wantMode, td.Steps[0].SDP.Mode)
			assert.Equal(t, tc.wantMode == "delayed", td.Steps[0].SDP.DelayedSDP())
			assert.Equal(t, tc.wantMode != "early", td.Steps[0].SDP.SuppressSDP())
			assert.Empty(t, td.Warnings)
		})
	}
}

// @sdp.mode must not disturb the sibling @sdp.* subjects, which shape
// the description rather than deciding whether one is generated.
func TestParseSDPModeWithOtherSDPAttrs(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @sdp.mode delayed
  %% @sdp.direction inactive
  %% @sdp.codec PCMU
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Steps[0].SDP)
	assert.Equal(t, "delayed", td.Steps[0].SDP.Mode)
	assert.Equal(t, "inactive", td.Steps[0].SDP.Direction)
	assert.Equal(t, []string{"PCMU"}, td.Steps[0].SDP.Codecs)
}

func TestParseAdvertiseParticipant(t *testing.T) {
	input := `sequenceDiagram
  %% @name advertise-call
  %% @participant.UAC bind=10.0.1.7:15060 advertise_sip=52.1.2.3:5060 advertise_media=52.1.2.4 transport=udp
  %% @participant.UAS bind=10.0.1.7:15062 transport=udp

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
	if uac.Bind != "10.0.1.7:15060" {
		t.Errorf("UAC bind: got %q", uac.Bind)
	}
	if uac.AdvertiseSIP != "52.1.2.3:5060" {
		t.Errorf("UAC advertise_sip: got %q", uac.AdvertiseSIP)
	}
	if uac.AdvertiseMedia != "52.1.2.4" {
		t.Errorf("UAC advertise_media: got %q", uac.AdvertiseMedia)
	}

	uas := findParticipant(td, "UAS")
	if uas == nil {
		t.Fatal("UAS not found")
	}
	if uas.AdvertiseSIP != "" || uas.AdvertiseMedia != "" {
		t.Errorf("UAS advertise_*: expected empty, got %q / %q", uas.AdvertiseSIP, uas.AdvertiseMedia)
	}
}

// @retransmit sits above the copy, as @header does, and keeps its arguments
// as written for validation.
func TestParseRetransmit(t *testing.T) {
	t.Parallel()

	td, err := Parse(`sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
  %% @retransmit
  UAC->>UAS: INVITE
  %% @retransmit delay=500ms
  UAC->>UAS: INVITE
  %% @assert.copies 3
`)
	require.NoError(t, err)
	require.Len(t, td.Steps, 3)
	assert.False(t, td.Steps[0].Retransmit, "the original")
	assert.True(t, td.Steps[1].Retransmit)
	assert.Empty(t, td.Steps[1].RetransmitArgs)
	assert.True(t, td.Steps[2].Retransmit)
	assert.Equal(t, "delay=500ms", td.Steps[2].RetransmitArgs)
	require.Len(t, td.Steps[2].Assertions, 1, "an assertion below a copy is the copy's")
	assert.Equal(t, types.AssertCopies, td.Steps[2].Assertions[0].Domain)

	_, err = Parse(`sequenceDiagram
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
  %% @retransmit count=2
`)
	require.ErrorContains(t, err, "above the copy", "the old form under the last step fails, not dropped")
}

func TestParseAssertRURI(t *testing.T) {
	td, err := Parse(`sequenceDiagram
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
  %% @assert.ruri contains anonymous.invalid
  %% @assert.ruri sip:uas@example.com
  %% @assert.ruri.user format ^\+1
`)
	require.NoError(t, err)
	require.Len(t, td.Steps[0].Assertions, 3)
	assert.Equal(t, types.AssertRule{Domain: types.AssertRURI, Subject: "Request-URI.user", Operator: types.AssertFormat, Value: `^\+1`}, td.Steps[0].Assertions[2])
	assert.Equal(t, types.AssertRule{Domain: types.AssertRURI, Subject: "Request-URI", Operator: types.AssertContains, Value: "anonymous.invalid"}, td.Steps[0].Assertions[0])
	assert.Equal(t, types.AssertEquals, td.Steps[0].Assertions[1].Operator)
	assert.Equal(t, "sip:uas@example.com", td.Steps[0].Assertions[1].Value)
}

// @assert.copies takes a bare count, count N or a range, on a request or a
// response step.
func TestParseAssertCopies(t *testing.T) {
	td, err := Parse(`sequenceDiagram
  participant UAC
  participant DUT
  UAC->>DUT: INVITE
  %% @assert.copies 2
  DUT->>UAC: 200 OK
  %% @assert.copies range >=11
  DUT->>UAC: 180 Ringing
  %% @assert.copies count 1
`)
	require.NoError(t, err)
	require.Len(t, td.Steps, 3)
	for i, want := range []types.AssertRule{
		{Domain: types.AssertCopies, Operator: types.AssertEquals, Value: "2"},
		{Domain: types.AssertCopies, Operator: types.AssertRange, Value: ">=11"},
		{Domain: types.AssertCopies, Operator: types.AssertCount, Value: "1"},
	} {
		require.Len(t, td.Steps[i].Assertions, 1, "step %d", i)
		assert.Equal(t, want, td.Steps[i].Assertions[0], "step %d", i)
	}
}

func TestParseAssertReason(t *testing.T) {
	td, err := Parse(`sequenceDiagram
  participant UAC
  participant UAS
  UAS->>UAC: 603 Network Blocked
  %% @assert.reason equals Network Blocked
  %% @assert.reason format ^Network
`)
	require.NoError(t, err)
	require.Len(t, td.Steps[0].Assertions, 2)
	assert.Equal(t, types.AssertRule{Domain: types.AssertReason, Subject: types.ReasonPhrase, Operator: types.AssertEquals, Value: "Network Blocked"}, td.Steps[0].Assertions[0])
	assert.Equal(t, types.AssertFormat, td.Steps[0].Assertions[1].Operator)
}

func TestParseRTCPOff(t *testing.T) {
	for _, v := range []string{"OFF", "{UAS.rtcp}"} {
		td, err := Parse("sequenceDiagram\n  %% @participant.UAS bind=127.0.0.1:15062 rtcp=" + v + "\n  participant UAC\n  participant UAS\n  UAC->>UAS: INVITE\n")
		require.NoError(t, err)
		require.Equal(t, v, findParticipant(td, "UAS").RTCP, "kept as written")
	}
}

func TestParseAssertEvery(t *testing.T) {
	td, err := Parse(`sequenceDiagram
  %% @assert.every INVITE,OPTIONS header X-MS-SBC format ^46labs/
  %% @assert.every at=UAS requests ruri.user format ^\+1
  %% @assert.every INVITE header
  %% @assert.every INVITE body content x
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
`)
	require.NoError(t, err)
	require.Len(t, td.Every, 2)
	assert.Equal(t, types.EveryAssertion{Filter: []string{"INVITE", "OPTIONS"},
		Rule: types.AssertRule{Domain: types.AssertHeader, Subject: "X-MS-SBC", Operator: types.AssertFormat, Value: "^46labs/"}}, td.Every[0])
	assert.Equal(t, types.EveryAssertion{At: "UAS", Filter: []string{"requests"},
		Rule: types.AssertRule{Domain: types.AssertRURI, Subject: "Request-URI.user", Operator: types.AssertFormat, Value: `^\+1`}}, td.Every[1])
	assert.Len(t, td.Unplaced, 2, "too short, and a domain every does not take")
}

func TestParseSDPPreview(t *testing.T) {
	td, err := Parse("sequenceDiagram\n  participant UAC\n  participant UAS\n  UAC->>UAS: INVITE\n  %% @sdp.preview\n  UAS-->>UAC: 183 Session Progress\n")
	require.NoError(t, err)
	require.NotNil(t, td.Steps[1].SDP)
	require.True(t, td.Steps[1].SDP.Preview)
}

// TestParse_CommentWithArrow: a %% comment is not a step, even with an arrow.
func TestParse_CommentWithArrow(t *testing.T) {
	td, err := Parse("sequenceDiagram\n  participant A\n  participant B\n  %% no A->>B: INVITE here\n  A->>B: BYE\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(td.Steps) != 1 || td.Steps[0].Method != "BYE" {
		t.Fatalf("steps = %+v, want only the BYE", td.Steps)
	}
}

// TestParseAssertExcludes: excludes is a header and cert_names operator;
// elsewhere the word stays part of an equals value.
func TestParseAssertExcludes(t *testing.T) {
	td, err := Parse(`sequenceDiagram
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
  %% @assert.header Supported excludes 100rel
  %% @assert.body excludes this text
  %% @assert.tls.cert_names excludes other.example.com
`)
	require.NoError(t, err)
	require.Len(t, td.Steps[0].Assertions, 3)
	assert.Equal(t, types.AssertRule{Domain: types.AssertHeader, Subject: "Supported", Operator: types.AssertExcludes, Value: "100rel"}, td.Steps[0].Assertions[0])
	assert.Equal(t, types.AssertRule{Domain: types.AssertBody, Subject: "content", Operator: types.AssertEquals, Value: "excludes this text"}, td.Steps[0].Assertions[1])
	assert.Equal(t, types.AssertRule{Domain: types.AssertTLS, Subject: "cert_names", Operator: types.AssertExcludes, Value: "other.example.com"}, td.Steps[0].Assertions[2])
}

// TestParseAssertOriginOperators: same and next are operators only in
// @assert.sdp.origin, which reads its first word as the operator; elsewhere
// they start an equals value.
func TestParseAssertOriginOperators(t *testing.T) {
	td, err := Parse(`sequenceDiagram
  participant UAC
  participant UAS
  UAS->>UAC: 200 OK
  %% @assert.sdp.origin same
  %% @assert.sdp.origin next 3
  %% @assert.sdp.origin present
  %% @assert.body same as before
  %% @assert.reason next hop
`)
	require.NoError(t, err)
	assert.Equal(t, []types.AssertRule{
		{Domain: types.AssertSDP, Subject: "origin", Operator: types.AssertSame},
		{Domain: types.AssertSDP, Subject: "origin", Operator: types.AssertNext, Value: "3"},
		{Domain: types.AssertSDP, Subject: "origin", Operator: types.AssertPresent},
		{Domain: types.AssertBody, Subject: "content", Operator: types.AssertEquals, Value: "same as before"},
		{Domain: types.AssertReason, Subject: types.ReasonPhrase, Operator: types.AssertEquals, Value: "next hop"},
	}, td.Steps[0].Assertions)
}

// TestParseAction: @action attaches to the step below with its raw params,
// in order.
func TestParseAction(t *testing.T) {
	td, err := Parse(`sequenceDiagram
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
  %% @action pee.refer {"enabled": false}
  %% @action note
  UAC->>UAS: REFER
`)
	require.NoError(t, err)
	require.Len(t, td.Steps, 2)
	assert.Empty(t, td.Steps[0].Actions)
	assert.Equal(t, []types.ActionCall{{Name: "pee.refer", Params: `{"enabled": false}`}, {Name: "note"}}, td.Steps[1].Actions)
	assert.Empty(t, td.Warnings)
}

// TestParseWait: @wait attaches to the step below, and to the media step
// made for a trailing media block.
func TestParseWait(t *testing.T) {
	t.Parallel()

	td, err := Parse(`sequenceDiagram
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
  %% @wait 10m
  UAC->>UAS: BYE
  %% @wait 250ms
  %% @media sendrecv 1s
`)
	require.NoError(t, err)
	require.Len(t, td.Steps, 3)
	assert.Empty(t, td.Steps[0].Wait)
	assert.Equal(t, "10m", td.Steps[1].Wait)
	assert.Equal(t, "250ms", td.Steps[2].Wait)
	assert.Empty(t, td.Warnings)
}

// TestParseOptionsAnswer: @options.answer before the participants is the
// test's, on a step that step's, each value bare or NAME=; @assert.options
// takes an optional at=PARTICIPANT before its count.
func TestParseOptionsAnswer(t *testing.T) {
	t.Parallel()

	td, err := Parse(`sequenceDiagram
  %% @options.answer 200
  %% @assert.options range >=3
  %% @assert.options at=WXC1 count 2
  participant UAC
  participant WXC1
  participant WXC2
  UAC->>WXC1: INVITE
  %% @options.answer WXC1=none WXC2=503
  UAC->>WXC1: BYE
  %% @options.answer
  %% @media sendrecv 1s
`)
	require.NoError(t, err)
	assert.Equal(t, []types.OptionsAnswer{{Value: "200"}}, td.OptionsAnswer)
	assert.Equal(t, []types.AssertRule{
		{Domain: types.AssertOptions, Operator: types.AssertRange, Value: ">=3"},
		{Domain: types.AssertOptions, Subject: "WXC1", Operator: types.AssertCount, Value: "2"},
	}, td.Options)
	require.Len(t, td.Steps, 3)
	assert.Empty(t, td.Steps[0].OptionsAnswer)
	assert.Equal(t, []types.OptionsAnswer{{Participant: "WXC1", Value: "none"}, {Participant: "WXC2", Value: "503"}}, td.Steps[1].OptionsAnswer)
	assert.Equal(t, []types.OptionsAnswer{{}}, td.Steps[2].OptionsAnswer, "a missing value is validate's")
	assert.Empty(t, td.Warnings)

	status, ok := types.OptionsStatus(slices.Concat(td.OptionsAnswer, td.Steps[1].OptionsAnswer), "WXC1")
	assert.True(t, ok)
	assert.Equal(t, types.OptionsNone, status)
	status, _ = types.OptionsStatus(td.OptionsAnswer, "UAC")
	assert.Equal(t, 200, status)
	_, ok = types.OptionsStatus(td.Steps[1].OptionsAnswer, "UAC")
	assert.False(t, ok)

	// After the last step it has no step below it, not the test's.
	td, err = Parse(`sequenceDiagram
  participant UAC
  participant UAS
  UAC->>UAS: OPTIONS
  %% @options.answer none
`)
	require.NoError(t, err)
	assert.Empty(t, td.OptionsAnswer)
	assert.Equal(t, []string{"@options.answer is a step annotation with no step below it; ignored"}, td.Warnings)
}

// TestParseActionTrailingMedia: an action before a media block with no
// closing Note attaches to the media step made for it.
func TestParseActionTrailingMedia(t *testing.T) {
	td, err := Parse(`sequenceDiagram
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
  %% @action flip
  %% @media sendrecv 1s
`)
	require.NoError(t, err)
	require.Len(t, td.Steps, 2)
	assert.Equal(t, []types.ActionCall{{Name: "flip"}}, td.Steps[1].Actions)
	assert.Empty(t, td.Warnings)
}

// TestParseActionTrailingAssertions: the media step made for trailing media
// assertions takes a pending action too.
func TestParseActionTrailingAssertions(t *testing.T) {
	td, err := Parse(`sequenceDiagram
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
  %% @action flip
  %% @assert.media both rtcp_present
`)
	require.NoError(t, err)
	require.Len(t, td.Steps, 2)
	assert.Equal(t, []types.ActionCall{{Name: "flip"}}, td.Steps[1].Actions)
	assert.Empty(t, td.Warnings)
}

// TestParseParticipantSendCN: send_cn=true sets CN sending on one
// participant only.
func TestParseParticipantSendCN(t *testing.T) {
	td, err := Parse(`sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 cn=true
  %% @participant.UAS bind=127.0.0.1:15062 cn=true send_cn=true
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
`)
	require.NoError(t, err)
	assert.False(t, td.Participants[0].SendCN)
	assert.True(t, td.Participants[1].SendCN)
}

// TestParseParticipantClockSkew: clock_skew is kept as written, on its
// participant only.
func TestParseParticipantClockSkew(t *testing.T) {
	t.Parallel()

	td, err := Parse(`sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060
  %% @participant.UAS bind=127.0.0.1:15062 clock_skew=-2500ppm
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
`)
	require.NoError(t, err)
	assert.Empty(t, td.Participants[0].ClockSkew)
	assert.Equal(t, "-2500ppm", td.Participants[1].ClockSkew)
	assert.Empty(t, td.Warnings)
}

// TestParseMediaExpect: `@media.expect <participant>=<file>` names what that
// side hears; a value without "=" keeps no file, for the validator to report.
func TestParseMediaExpect(t *testing.T) {
	td, err := Parse(`sequenceDiagram
  participant UAC
  participant DUT
  UAC->>DUT: INVITE
  %% @media sendrecv 3s
  %% @media.expect UAC = audio/reference.wav
  %% @media.expect UAS
  %% @media.verify uac
  Note over UAC: media
`)
	require.NoError(t, err)
	mc := td.Steps[1].Media
	require.NotNil(t, mc)
	assert.Equal(t, map[string]string{"UAC": "audio/reference.wav", "UAS": ""}, mc.ExpectFiles)
}

// TestParseAssertRefreshes: @assert.refreshes is the test's, wherever it
// sits, like @assert.every.
func TestParseAssertRefreshes(t *testing.T) {
	td, err := Parse("sequenceDiagram\n  %% @session.refresh answer\n  %% @assert.refreshes range >=1\n  participant UAC\n  participant UAS\n  UAC->>UAS: INVITE\n")
	require.NoError(t, err)
	assert.Empty(t, td.Unplaced)
	assert.Equal(t, []types.AssertRule{{Domain: types.AssertRefreshes, Subject: "refreshes", Operator: types.AssertRange, Value: ">=1"}}, td.Refreshes)
}
