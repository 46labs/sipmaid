package types

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewTestDefinition(t *testing.T) {
	td := &TestDefinition{
		Name:        "basic-call",
		Description: "A basic SIP call test",
		Tags:        []string{"smoke", "media"},
		Timeout:     30 * time.Second,
		Participants: []Participant{
			{Name: "UAC", Bind: "0.0.0.0:5060", Transport: "udp"},
			{Name: "UAS", Bind: "0.0.0.0:5062", Transport: "udp"},
		},
		Steps: []Step{
			{
				From:    "UAC",
				To:      "UAS",
				Method:  "INVITE",
				Type:    StepTypeSend,
				Timeout: 5 * time.Second,
				Headers: map[string]string{
					"From": "<sip:alice@example.com>",
				},
			},
			{
				From:       "UAS",
				To:         "UAC",
				Method:     "200 OK",
				Type:       StepTypeResponse,
				StatusCode: 200,
			},
		},
	}

	if td.Name != "basic-call" {
		t.Errorf("expected name 'basic-call', got %q", td.Name)
	}
	if len(td.Participants) != 2 {
		t.Errorf("expected 2 participants, got %d", len(td.Participants))
	}
	if len(td.Steps) != 2 {
		t.Errorf("expected 2 steps, got %d", len(td.Steps))
	}
	if td.Steps[0].Type != StepTypeSend {
		t.Errorf("expected step type Send, got %v", td.Steps[0].Type)
	}
	if td.Steps[1].StatusCode != 200 {
		t.Errorf("expected status code 200, got %d", td.Steps[1].StatusCode)
	}
}

func TestStepIsProvisional(t *testing.T) {
	step := Step{StatusCode: 100, Type: StepTypeResponse}
	if !step.IsProvisional() {
		t.Error("expected 100 to be provisional")
	}

	step2 := Step{StatusCode: 200, Type: StepTypeResponse}
	if step2.IsProvisional() {
		t.Error("expected 200 to not be provisional")
	}
}

func TestParticipantIsControlled(t *testing.T) {
	uac := Participant{Name: "UAC", Type: ParticipantTypeSIP}
	if !uac.IsControlled() {
		t.Error("expected UAC to be controlled")
	}

	dut := Participant{Name: "DUT", Type: ParticipantTypeDUT}
	if dut.IsControlled() {
		t.Error("expected DUT to not be controlled")
	}
}

func TestMediaConfig(t *testing.T) {
	mc := MediaConfig{
		Direction: MediaDirectionSendRecv,
		Duration:  5 * time.Second,
		PlayFile:  "audio/reference.wav",
		Verify:    MediaVerifyBoth,
	}

	if mc.Direction != MediaDirectionSendRecv {
		t.Errorf("expected sendrecv, got %v", mc.Direction)
	}
	if mc.Duration != 5*time.Second {
		t.Errorf("expected 5s, got %v", mc.Duration)
	}
}

func TestAssertRuleDomains(t *testing.T) {
	rule := AssertRule{
		Domain:   AssertHeader,
		Subject:  "Contact",
		Operator: AssertMatches,
		Value:    "*.example.com",
	}
	assert.Equal(t, AssertDomain("header"), rule.Domain)
	assert.Equal(t, AssertOp("matches"), rule.Operator)
}

func TestGenerateConfigTypes(t *testing.T) {
	gen := GenerateConfig{
		Type:    GenerateRandom,
		Pattern: "+1NXXNXXXXXX",
	}
	assert.Equal(t, GenerateType("random"), gen.Type)

	genFile := GenerateConfig{
		Type: GenerateFile,
		File: "numbers/originating.csv",
	}
	assert.Equal(t, GenerateType("file"), genFile.Type)
}

func TestBenchmarkConfigDefaults(t *testing.T) {
	bc := BenchmarkConfig{
		CPS:            500,
		Concurrency:    200,
		Duration:       5 * time.Minute,
		PassThreshold:  95,
		MediaSamplePct: new(1.0),
	}
	assert.Equal(t, 500, bc.CPS)
	assert.Equal(t, float64(95), bc.PassThreshold)
}

func TestStepNewFields(t *testing.T) {
	step := Step{
		Dialog: "original",
		Assertions: []AssertRule{
			{Domain: AssertHeader, Subject: "Contact", Operator: AssertPresent},
		},
		SDP:            &SDPConfig{Direction: "inactive"},
		StructuredBody: &BodyConfig{ContentType: "message/sipfrag", Content: "SIP/2.0 200 OK"},
	}
	assert.Equal(t, "original", step.Dialog)
	require.Len(t, step.Assertions, 1)
	assert.Equal(t, "inactive", step.SDP.Direction)
	assert.Equal(t, "message/sipfrag", step.StructuredBody.ContentType)
}

func TestMediaConfigAssertions(t *testing.T) {
	mc := MediaConfig{
		Direction: MediaDirectionSendRecv,
		Duration:  3 * time.Second,
		Assertions: []MediaAssertRule{
			{Participant: "PROXY", Properties: map[string]string{"srtp": "sdes"}},
			{Participant: "both", Checks: []string{"bidirectional", "ssrc_stable"}},
		},
	}
	require.Len(t, mc.Assertions, 2)
	assert.Equal(t, "PROXY", mc.Assertions[0].Participant)
	assert.Contains(t, mc.Assertions[1].Checks, "bidirectional")
}

func TestSDPConfigDelayedSDP(t *testing.T) {
	tests := []struct {
		name string
		cfg  *SDPConfig
		want bool
	}{
		{name: "nil config is early", cfg: nil, want: false},
		{name: "empty mode is early", cfg: &SDPConfig{}, want: false},
		{name: "explicit early", cfg: &SDPConfig{Mode: SDPModeEarly}, want: false},
		{name: "delayed", cfg: &SDPConfig{Mode: SDPModeDelayed}, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.DelayedSDP(); got != tc.want {
				t.Errorf("DelayedSDP() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStatusReason(t *testing.T) {
	for label, want := range map[string]string{
		"603 Network Blocked": "Network Blocked",
		" 200  OK ":           "OK",
		"200":                 "",
		"":                    "",
	} {
		assert.Equal(t, want, StatusReason(label), label)
	}
}

func TestTestDefinitionRuns(t *testing.T) {
	parts := []Participant{{Name: "UAC"}, {Name: "UAS"}, {Name: "DUT", Type: ParticipantTypeDUT}}
	for _, tc := range []struct {
		name      string
		local     []string
		runs      []string
		wantSplit bool
	}{
		{"no --as runs every controlled participant", nil, []string{"UAC", "UAS"}, false},
		{"one side", []string{"UAC"}, []string{"UAC"}, true},
		{"every controlled participant is no split", []string{"UAS", "UAC"}, []string{"UAC", "UAS"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			td := &TestDefinition{Participants: parts, Local: tc.local}
			var runs []string
			for _, p := range append(parts, Participant{Name: "nobody"}) {
				if td.Runs(p.Name) {
					runs = append(runs, p.Name)
				}
			}
			if !slices.Equal(runs, tc.runs) || td.Split() != tc.wantSplit {
				t.Errorf("runs %v split %v, want %v %v", runs, td.Split(), tc.runs, tc.wantSplit)
			}
		})
	}
}

func TestClockSkewPPM(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in  string
		ppm int
		ok  bool
	}{
		{"", 0, false},
		{"-1000ppm", -1000, true},
		{"2500ppm", 2500, true},
		{" 0ppm ", 0, true},
		{"-50000ppm", -50000, true},
		{"-50001ppm", 0, false},
		{"-1000", 0, false},
		{"0.1%", 0, false},
		{"slowppm", 0, false},
	} {
		p := Participant{ClockSkew: tc.in}
		ppm, ok := p.ClockSkewPPM()
		assert.Equal(t, tc.ok, ok, tc.in)
		assert.Equal(t, tc.ppm, ppm, tc.in)
	}
}
