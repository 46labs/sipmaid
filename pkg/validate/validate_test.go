package validate

import (
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
)

func TestValidDialogReference(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC"}, {Name: "UAS"},
		},
		Steps: []types.Step{
			{Dialog: "original", Method: "INVITE", From: "UAC", To: "UAS"},
			{Dialog: "original", Method: "OK", StatusCode: 200, From: "UAS", To: "UAC"},
		},
	}
	errs := Validate(td)
	assert.Empty(t, errs)
}

func TestInvalidDialogName(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{Dialog: "INVALID", Method: "INVITE"},
		},
	}
	errs := Validate(td)
	hasRule := false
	for _, e := range errs {
		if e.Rule == "dialog_name" {
			hasRule = true
		}
	}
	assert.True(t, hasRule, "expected dialog_name error, got: %v", errs)
}

func TestUndeclaredParticipant(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{From: "UAC", To: "UNKNOWN", Method: "INVITE"},
		},
	}
	errs := Validate(td)
	hasRule := false
	for _, e := range errs {
		if e.Rule == "participant_undeclared" {
			hasRule = true
		}
	}
	assert.True(t, hasRule, "expected participant_undeclared error")
}

func TestBenchmarkRequiresFromTo(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{{Name: "DUT", Type: types.ParticipantTypeDUT}},
		Benchmark: &types.BenchmarkConfig{
			CPS:         500,
			Concurrency: 200,
			Duration:    5 * time.Minute,
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "benchmark_from_to")
}

func TestValidPatternChars(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{{Name: "DUT", Type: types.ParticipantTypeDUT}},
		From:         &types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+1NXXNXXXXXX"},
	}
	errs := Validate(td)
	for _, e := range errs {
		assert.NotEqual(t, "from_pattern", e.Rule)
	}
}

func TestInvalidPatternChars(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{{Name: "DUT", Type: types.ParticipantTypeDUT}},
		From:         &types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+1QXXNXXXXXX"},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "from_pattern")
}

func TestDialogRefBeforeInvite(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC"}, {Name: "UAS"},
		},
		Steps: []types.Step{
			{Dialog: "consult", From: "UAC", To: "UAS", Method: "INVITE",
				Headers: map[string]string{"Refer-To": "{dialog.original.call_id}"}},
			{Dialog: "original", From: "UAC", To: "UAS", Method: "INVITE"},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "dialog_ref")
}

func TestAtLeastOnePassthrough(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "passthrough_required")
}

func TestDuplicateBindAddress(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC", Bind: "127.0.0.1:15060"},
			{Name: "UAS", Bind: "127.0.0.1:15060"},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "bind_conflict")
}

func TestTLSAssertOnNonTLS(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC", Transport: "udp", Type: types.ParticipantTypeDUT},
			{Name: "UAS", Transport: "udp"},
		},
		Steps: []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Assertions: []types.AssertRule{
				{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertEquals, Value: "1.2"},
			}},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "tls_on_non_tls")
}

func TestDUTOutboundAnnotation(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAS"},
		},
		Steps: []types.Step{
			{From: "DUT", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
				SDP: &types.SDPConfig{Direction: "inactive"}},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "dut_outbound_sdp")
}

func TestInvalidSDPAssertSubject(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAS"},
		},
		Steps: []types.Step{
			{From: "DUT", To: "UAS", Assertions: []types.AssertRule{
				{Domain: types.AssertSDP, Subject: "unknown-attr", Operator: types.AssertPresent},
			}},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "assert_sdp_subject")
}

func TestMalformedSetupParamsJSON(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{{Name: "DUT", Type: types.ParticipantTypeDUT}},
		Setup: &types.SetupConfig{
			Run:    "test.provision",
			Params: map[string]string{"_raw": "{invalid json"},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "setup_params_json")
}

func TestValidSetupParamsJSON(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{{Name: "DUT", Type: types.ParticipantTypeDUT}},
		Setup: &types.SetupConfig{
			Run:    "test.provision",
			Params: map[string]string{"_raw": `{"api_url": "https://example.com"}`},
		},
	}
	errs := Validate(td)
	for _, e := range errs {
		assert.NotEqual(t, "setup_params_json", e.Rule)
	}
}

func TestMalformedTeardownParamsJSON(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{{Name: "DUT", Type: types.ParticipantTypeDUT}},
		Teardown: &types.SetupConfig{
			Run:    "test.cleanup",
			Params: map[string]string{"_raw": "not json at all"},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "teardown_params_json")
}

func TestValidSDPAssertSubject(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAS"},
		},
		Steps: []types.Step{
			{From: "DUT", To: "UAS", Assertions: []types.AssertRule{
				{Domain: types.AssertSDP, Subject: "crypto", Operator: types.AssertEquals, Value: "AES_CM_128_HMAC_SHA1_80"},
				{Domain: types.AssertSDP, Subject: "rtcp-mux", Operator: types.AssertPresent},
				{Domain: types.AssertSDP, Subject: "direction", Operator: types.AssertEquals, Value: "sendrecv"},
			}},
		},
	}
	errs := Validate(td)
	for _, e := range errs {
		assert.NotEqual(t, "assert_sdp_subject", e.Rule, "valid SDP subjects should not error: %s", e.Message)
	}
}

func TestInvalidMediaProperty(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAS"},
		},
		Steps: []types.Step{
			{Type: types.StepTypeMedia, From: "DUT", To: "UAS", Media: &types.MediaConfig{
				Assertions: []types.MediaAssertRule{
					{Participant: "UAS", Properties: map[string]string{"codce": "PCMU"}},
				},
			}},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "media_assert_property")
}

func TestInvalidMediaCheck(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAS"},
		},
		Steps: []types.Step{
			{Type: types.StepTypeMedia, From: "DUT", To: "UAS", Media: &types.MediaConfig{
				Assertions: []types.MediaAssertRule{
					{Participant: "UAS", Checks: []string{"ssrc_stabl"}},
				},
			}},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "media_assert_check")
}

func TestValidMediaPropertyAndCheck(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAS"},
		},
		Steps: []types.Step{
			{Type: types.StepTypeMedia, From: "DUT", To: "UAS", Media: &types.MediaConfig{
				Assertions: []types.MediaAssertRule{
					{Participant: "UAS", Properties: map[string]string{"codec": "PCMU", "srtp": "sdes"}, Checks: []string{"ssrc_stable", "bidirectional"}},
				},
			}},
		},
	}
	errs := Validate(td)
	for _, e := range errs {
		assert.NotEqual(t, "media_assert_property", e.Rule, "valid media property should not error: %s", e.Message)
		assert.NotEqual(t, "media_assert_check", e.Rule, "valid media check should not error: %s", e.Message)
	}
}

func TestMediaAssertBothAmbiguous(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAC"},
			{Name: "UAS"},
			{Name: "PROXY"},
		},
		Steps: []types.Step{
			{Type: types.StepTypeMedia, From: "", To: "", Media: &types.MediaConfig{
				Assertions: []types.MediaAssertRule{
					{Participant: "both", Checks: []string{"bidirectional"}},
				},
			}},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "media_assert_both_ambiguous")
}

func TestMediaAssertBothValidWhenNoteScoped(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAC"},
			{Name: "UAS"},
			{Name: "PROXY"},
		},
		Steps: []types.Step{
			// Note over UAC,UAS sets From=UAC, To=UAS — both is unambiguous
			{Type: types.StepTypeMedia, From: "UAC", To: "UAS", Media: &types.MediaConfig{
				Assertions: []types.MediaAssertRule{
					{Participant: "both", Checks: []string{"bidirectional"}},
				},
			}},
		},
	}
	errs := Validate(td)
	for _, e := range errs {
		assert.NotEqual(t, "media_assert_both_ambiguous", e.Rule, "Note-scoped both should not be ambiguous: %s", e.Message)
	}
}

func TestMediaAssertBothValidWithTwoControlled(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAC"},
			{Name: "UAS"},
		},
		Steps: []types.Step{
			{Type: types.StepTypeMedia, From: "UAC", To: "UAS", Media: &types.MediaConfig{
				Assertions: []types.MediaAssertRule{
					{Participant: "both", Checks: []string{"bidirectional"}},
				},
			}},
		},
	}
	errs := Validate(td)
	for _, e := range errs {
		assert.NotEqual(t, "media_assert_both_ambiguous", e.Rule)
	}
}

// --- TLS assertion validation ---

func TestValidTLSAssertion(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Transport: "tls"},
			{Name: "UAS", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{
				From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
				Assertions: []types.AssertRule{
					{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertEquals, Value: "1.3"},
				},
			},
		},
	}
	errs := Validate(td)
	for _, e := range errs {
		assert.NotEqual(t, "tls_unknown_subject", e.Rule)
		assert.NotEqual(t, "tls_invalid_operator", e.Rule)
	}
}

func TestTLSAssertionBadSubject(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Transport: "tls"},
			{Name: "UAS", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{
				From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
				Assertions: []types.AssertRule{
					{Domain: types.AssertTLS, Subject: "foobar", Operator: types.AssertEquals, Value: "x"},
				},
			},
		},
	}
	errs := Validate(td)
	found := false
	for _, e := range errs {
		if e.Rule == "tls_unknown_subject" {
			found = true
		}
	}
	assert.True(t, found, "expected tls_unknown_subject error, got: %v", errs)
}

func TestTLSAssertionBadOperator(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Transport: "tls"},
			{Name: "UAS", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{
				From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
				Assertions: []types.AssertRule{
					// "version" does not support "contains"
					{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertContains, Value: "1.3"},
				},
			},
		},
	}
	errs := Validate(td)
	found := false
	for _, e := range errs {
		if e.Rule == "tls_invalid_operator" {
			found = true
		}
	}
	assert.True(t, found, "expected tls_invalid_operator error, got: %v", errs)
}
