package validate

import (
	"slices"
	"strings"
	"testing"
	"time"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// TestMediaAssertCrossLegArity_RejectsSingleParticipant pins the
// cluster-5 #2 rule: scenarios using a cross-leg media check
// (rtcp_passthrough / rtcp_terminated) with a single named
// participant are malformed and must be flagged at validate time.
func TestMediaAssertCrossLegArity_RejectsSingleParticipant(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC"}, {Name: "UAS"},
		},
		Steps: []types.Step{
			{From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Media: &types.MediaConfig{
					Assertions: []types.MediaAssertRule{
						{Participant: "UAC", Checks: []string{"rtcp_passthrough"}},
					},
				}},
		},
	}
	errs := Validate(td)
	hasRule := false
	for _, e := range errs {
		if e.Rule == "media_assert_crossleg_arity" {
			hasRule = true
		}
	}
	assert.True(t, hasRule, "expected media_assert_crossleg_arity error; got %+v", errs)
}

// TestMediaAssertCrossLegArity_RejectsThirdDeclaredParticipant pins
// that the arity rule also fires for a third declared participant
// name (e.g. "MIDDLE") — not just unknown names. Cross-leg checks
// require Participant=="both" regardless of declaration count.
func TestMediaAssertCrossLegArity_RejectsThirdDeclaredParticipant(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC"}, {Name: "UAS"}, {Name: "MIDDLE"},
		},
		Steps: []types.Step{
			{From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Media: &types.MediaConfig{
					Assertions: []types.MediaAssertRule{
						{Participant: "MIDDLE", Checks: []string{"rtcp_passthrough"}},
					},
				}},
		},
	}
	errs := Validate(td)
	hasRule := false
	for _, e := range errs {
		if e.Rule == "media_assert_crossleg_arity" {
			hasRule = true
		}
	}
	assert.True(t, hasRule, "third-participant cross-leg must trip arity rule")
}

// TestMediaAssertCrossLegArity_RejectsEmptyParticipant pins that an
// empty Participant string with a cross-leg check is also rejected
// (would otherwise default to single-participant scope at runtime
// and produce a misleading error).
func TestMediaAssertCrossLegArity_RejectsEmptyParticipant(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC"}, {Name: "UAS"},
		},
		Steps: []types.Step{
			{From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Media: &types.MediaConfig{
					Assertions: []types.MediaAssertRule{
						{Participant: "", Checks: []string{"rtcp_terminated"}},
					},
				}},
		},
	}
	errs := Validate(td)
	hasRule := false
	for _, e := range errs {
		if e.Rule == "media_assert_crossleg_arity" {
			hasRule = true
		}
	}
	assert.True(t, hasRule, "empty Participant with cross-leg check must trip arity rule")
}

// TestMediaAssertCrossLegArity_AcceptsBoth pins the inverse: cross-leg
// check with Participant=="both" must NOT trip the arity rule.
func TestMediaAssertCrossLegArity_AcceptsBoth(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC"}, {Name: "UAS"},
		},
		Steps: []types.Step{
			{From: "UAC", To: "UAS", Type: types.StepTypeMedia,
				Media: &types.MediaConfig{
					Assertions: []types.MediaAssertRule{
						{Participant: "both", Checks: []string{"rtcp_terminated"}},
					},
				}},
		},
	}
	errs := Validate(td)
	for _, e := range errs {
		if e.Rule == "media_assert_crossleg_arity" {
			t.Errorf("'both' must not trigger arity rule; got %s", e.Message)
		}
	}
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

func TestBenchmarkStopCondition(t *testing.T) {
	base := func(b *types.BenchmarkConfig) *types.TestDefinition {
		return &types.TestDefinition{
			Participants: []types.Participant{{Name: "DUT", Type: types.ParticipantTypeDUT}},
			From:         &types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+1NXXNXXXXXX"},
			To:           &types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+1NXXNXXXXXX"},
			Benchmark:    b,
		}
	}

	// Calls-only (no duration) is a valid stop condition.
	errs := Validate(base(&types.BenchmarkConfig{CPS: 10, Concurrency: 5, Calls: 500}))
	for _, e := range errs {
		assert.NotEqual(t, "benchmark_stop_condition", e.Rule)
	}

	// Neither duration nor calls: missing stop condition.
	errs = Validate(base(&types.BenchmarkConfig{CPS: 10, Concurrency: 5}))
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "benchmark_stop_condition")

	// A negative on one field is rejected even when the other is positive,
	// rather than being masked as "unset".
	errs = Validate(base(&types.BenchmarkConfig{CPS: 10, Concurrency: 5, Calls: 500, Duration: -30 * time.Second}))
	rules = nil
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "benchmark_negative")
}

func TestBenchmarkTiers(t *testing.T) {
	base := func(b *types.BenchmarkConfig) *types.TestDefinition {
		return &types.TestDefinition{
			Participants: []types.Participant{{Name: "DUT", Type: types.ParticipantTypeDUT}},
			From:         &types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+1NXXNXXXXXX"},
			To:           &types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+1NXXNXXXXXX"},
			Benchmark:    b,
		}
	}
	rulesOf := func(errs []Error) []string {
		var rules []string
		for _, e := range errs {
			rules = append(rules, e.Rule)
		}
		return rules
	}

	// Ramp mode: tiers supply cps/duration, so no base cps/concurrency needed.
	errs := Validate(base(&types.BenchmarkConfig{
		Tiers: []types.RampTier{{CPS: 1000, Concurrency: 10000, Duration: 60 * time.Second}},
	}))
	rules := rulesOf(errs)
	assert.NotContains(t, rules, "benchmark_required")
	assert.NotContains(t, rules, "benchmark_stop_condition")
	assert.NotContains(t, rules, "benchmark_tier")

	// A tier missing duration is rejected.
	errs = Validate(base(&types.BenchmarkConfig{Tiers: []types.RampTier{{CPS: 1000}}}))
	assert.Contains(t, rulesOf(errs), "benchmark_tier")

	// A tier with negative concurrency is rejected (not silently run at cps).
	errs = Validate(base(&types.BenchmarkConfig{
		Tiers: []types.RampTier{{CPS: 1000, Concurrency: -10000, Duration: 60 * time.Second}},
	}))
	assert.Contains(t, rulesOf(errs), "benchmark_tier")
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

func TestTransports(t *testing.T) {
	tlsAssert := []types.AssertRule{
		{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertEquals, Value: "1.2"},
	}
	tests := []struct {
		name         string
		participants []types.Participant
		assertions   []types.AssertRule
		wantRule     string
		wantAbsent   string
	}{
		{
			name: "wss is a transport",
			participants: []types.Participant{
				{Name: "UAC", Bind: "127.0.0.1:15064", Transport: "wss", Origin: "https://portal.test"},
				{Name: "UAS", Bind: "127.0.0.1:15062", Transport: "udp"},
			},
			wantAbsent: "transport_unknown",
		},
		{
			name: "ws is a transport",
			participants: []types.Participant{
				{Name: "UAC", Bind: "127.0.0.1:15064", Transport: "ws"},
				{Name: "UAS", Bind: "127.0.0.1:15062", Transport: "udp"},
			},
			wantAbsent: "transport_unknown",
		},
		{
			name: "unknown transport is refused",
			participants: []types.Participant{
				{Name: "UAC", Bind: "127.0.0.1:15064", Transport: "sctp"},
				{Name: "UAS", Bind: "127.0.0.1:15062", Transport: "udp"},
			},
			wantRule: "transport_unknown",
		},
		{
			name: "origin needs wss",
			participants: []types.Participant{
				{Name: "UAC", Bind: "127.0.0.1:15064", Transport: "ws", Origin: "https://portal.test"},
				{Name: "UAS", Bind: "127.0.0.1:15062", Transport: "udp"},
			},
			wantRule: "origin_requires_wss",
		},
		{
			name: "origin on tls is refused",
			participants: []types.Participant{
				{Name: "UAC", Bind: "127.0.0.1:15064", Transport: "tls", Origin: "https://portal.test"},
				{Name: "UAS", Bind: "127.0.0.1:15062", Transport: "udp"},
			},
			wantRule: "origin_requires_wss",
		},
		{
			name: "placeholder transport waits for setup",
			participants: []types.Participant{
				{Name: "UAC", Bind: "127.0.0.1:15064", Transport: "{sip_transport}", Origin: "https://portal.test"},
				{Name: "UAS", Bind: "127.0.0.1:15062", Transport: "udp"},
			},
			wantAbsent: "transport_unknown",
		},
		{
			name: "tls assertion on wss leg",
			participants: []types.Participant{
				{Name: "UAC", Bind: "127.0.0.1:15064", Transport: "wss"},
				{Name: "UAS", Bind: "127.0.0.1:15062", Transport: "udp"},
			},
			assertions: tlsAssert,
			wantAbsent: "tls_on_non_tls",
		},
		{
			name: "tls assertion on ws leg",
			participants: []types.Participant{
				{Name: "UAC", Bind: "127.0.0.1:15064", Transport: "ws"},
				{Name: "UAS", Bind: "127.0.0.1:15062", Transport: "udp"},
			},
			assertions: tlsAssert,
			wantRule:   "tls_on_non_tls",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := &types.TestDefinition{
				Participants: tt.participants,
				Steps: []types.Step{
					{From: "UAC", To: "UAS", Method: "INVITE", Assertions: tt.assertions},
				},
			}
			var rules []string
			for _, e := range Validate(td) {
				rules = append(rules, e.Rule)
			}
			if tt.wantRule != "" {
				assert.Contains(t, rules, tt.wantRule)
			}
			if tt.wantAbsent != "" {
				assert.NotContains(t, rules, tt.wantAbsent)
			}
		})
	}
}

func TestMediaDTMFAndCodec(t *testing.T) {
	mediaStep := func(dtmf map[string]string) types.Step {
		return types.Step{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{Direction: types.MediaDirectionSendRecv, DTMF: dtmf}}
	}
	tests := []struct {
		name       string
		uac        types.Participant
		step       types.Step
		wantRule   string
		wantAbsent string
	}{
		{"digits ok", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060"}, mediaStep(map[string]string{"UAC": "12*#AD"}), "", "media_dtmf_digits"},
		{"bad digit", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060"}, mediaStep(map[string]string{"UAC": "12e"}), "media_dtmf_digits", ""},
		{"unknown participant", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060"}, mediaStep(map[string]string{"NOPE": "1"}), "media_dtmf_participant", ""},
		{"passthrough participant", types.Participant{Name: "UAC", Type: types.ParticipantTypeDUT, Target: "127.0.0.1:5060"}, mediaStep(map[string]string{"UAC": "1"}), "media_dtmf_participant", ""},
		{"codec opus", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Codec: "opus"}, types.Step{}, "", "codec_unknown"},
		{"codec unknown", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Codec: "g729"}, types.Step{}, "codec_unknown", ""},
		{"video recvonly on webrtc", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Transport: "wss", Media: "webrtc", Video: "recvonly"}, types.Step{}, "", "video_requires_webrtc"},
		{"video needs webrtc", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Transport: "wss", Video: "recvonly"}, types.Step{}, "video_requires_webrtc", ""},
		{"video on udp", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Transport: "udp", Media: "webrtc", Video: "recvonly"}, types.Step{}, "video_requires_stream_transport", ""},
		{"video on default transport", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Media: "webrtc", Video: "recvonly"}, types.Step{}, "video_requires_stream_transport", ""},
		{"video on tls", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Transport: "tls", Media: "webrtc", Video: "recvonly"}, types.Step{}, "", "video_requires_stream_transport"},
		{"video on placeholder transport", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Transport: "{sip_transport}", Media: "webrtc", Video: "recvonly"}, types.Step{}, "", "video_requires_stream_transport"},
		{"video unknown", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Media: "webrtc", Video: "sendrecv"}, types.Step{}, "video_unknown", ""},
		{"video placeholder", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Transport: "wss", Media: "webrtc", Video: "{video}"}, types.Step{}, "", "video_unknown"},
		{"media placeholder", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Media: "{media}"}, types.Step{}, "", "media_unknown"},
		{"codec placeholder", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Codec: "{codec}"}, types.Step{}, "", "codec_unknown"},
		{"video with media placeholder", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Media: "{media}", Video: "recvonly"}, types.Step{}, "", "video_requires_webrtc"},
		{"media placeholder still checks codec", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Media: "{media}", Codec: "g729"}, types.Step{}, "codec_unknown", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := &types.TestDefinition{
				Participants: []types.Participant{tt.uac, {Name: "UAS", Bind: "127.0.0.1:15062"}},
				Steps:        []types.Step{{From: "UAC", To: "UAS", Method: "INVITE"}},
			}
			if tt.step.Type == types.StepTypeMedia {
				td.Steps = append(td.Steps, tt.step)
			}
			var rules []string
			for _, e := range Validate(td) {
				rules = append(rules, e.Rule)
			}
			if tt.wantRule != "" {
				assert.Contains(t, rules, tt.wantRule)
			}
			if tt.wantAbsent != "" {
				assert.NotContains(t, rules, tt.wantAbsent)
			}
		})
	}
}

// TestParticipantsAfterResolution: a value a setup variable resolved to is
// checked by Participants as a literal would have been by Validate.
func TestParticipantsAfterResolution(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC", Bind: "127.0.0.1:15060", Transport: "udp", Media: "webrtc", Video: "recvonly", Codec: "g729"},
			{Name: "UAS", Bind: "127.0.0.1:15062"},
		},
		Steps:     []types.Step{{From: "UAC", To: "UAS", Method: "INVITE"}},
		Benchmark: &types.BenchmarkConfig{},
	}
	var rules []string
	for _, e := range Participants(td) {
		rules = append(rules, e.Rule)
	}
	for _, want := range []string{"media_webrtc_benchmark", "video_requires_stream_transport", "codec_unknown"} {
		assert.Contains(t, rules, want)
	}

	t.Run("placeholder nothing resolved", func(t *testing.T) {
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Bind: "127.0.0.1:15060", Transport: "wss", Media: "{media}", Video: "{video}"}},
		}
		var msgs []string
		for _, e := range Participants(td) {
			if e.Rule == "unresolved_placeholder" {
				msgs = append(msgs, e.Message)
			}
		}
		require.Len(t, msgs, 2)
		assert.Contains(t, msgs[0], "media={media}")
		assert.Contains(t, msgs[1], "video={video}")
		for _, e := range Validate(td) {
			assert.NotContains(t, []string{"media_unknown", "video_unknown", "unresolved_placeholder"}, e.Rule, "Validate defers the placeholders")
		}
	})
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
				{Domain: types.AssertSDP, Subject: "video", Operator: types.AssertEquals, Value: "declined"},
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

func TestValidMediaCheck_RTCPMuxNegotiated(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAC"},
		},
		Steps: []types.Step{
			{Type: types.StepTypeMedia, From: "UAC", To: "DUT", Media: &types.MediaConfig{
				Assertions: []types.MediaAssertRule{
					{Participant: "UAC", Checks: []string{"rtcp_mux_negotiated"}},
				},
			}},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.NotContains(t, rules, "media_assert_check",
		"rtcp_mux_negotiated must be a recognized check name")
}

func TestValidMediaCheck_CNGenerated(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAC"},
		},
		Steps: []types.Step{
			{Type: types.StepTypeMedia, From: "UAC", To: "DUT", Media: &types.MediaConfig{
				Assertions: []types.MediaAssertRule{
					{Participant: "UAC", Checks: []string{"cn_generated"}},
				},
			}},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.NotContains(t, rules, "media_assert_check",
		"cn_generated must be a recognized check name")
}

func TestValidMediaCheck_DTMFTelephoneEvent(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "DUT", Type: types.ParticipantTypeDUT},
			{Name: "UAS"},
		},
		Steps: []types.Step{
			{Type: types.StepTypeMedia, From: "DUT", To: "UAS", Media: &types.MediaConfig{
				Assertions: []types.MediaAssertRule{
					{Participant: "UAS", Checks: []string{"dtmf_telephone_event"}},
				},
			}},
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.NotContains(t, rules, "media_assert_check",
		"dtmf_telephone_event must be a recognized check name")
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
		assert.NotEqual(t, "assert_operator", e.Rule)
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
		if e.Rule == "assert_operator" {
			found = true
		}
	}
	assert.True(t, found, "expected assert_operator error, got: %v", errs)
}

func TestSDPModeDelayedWithGeneratedPart(t *testing.T) {
	tests := []struct {
		name     string
		mode     string
		parts    []types.BodyPart
		wantRule bool
	}{
		{
			name:     "delayed plus generated SDP part is a contradiction",
			mode:     types.SDPModeDelayed,
			parts:    []types.BodyPart{{ContentType: "application/sdp", Generated: true}},
			wantRule: true,
		},
		{
			name:     "delayed plus a non-SDP part is legal",
			mode:     types.SDPModeDelayed,
			parts:    []types.BodyPart{{ContentType: "application/pidf+xml", Content: "<presence/>"}},
			wantRule: false,
		},
		{
			name:     "none plus generated SDP part is a contradiction",
			mode:     types.SDPModeNone,
			parts:    []types.BodyPart{{ContentType: "application/sdp", Generated: true}},
			wantRule: true,
		},
		{
			name:     "early plus generated SDP part is the canonical shape",
			mode:     types.SDPModeEarly,
			parts:    []types.BodyPart{{ContentType: "application/sdp", Generated: true}},
			wantRule: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			td := &types.TestDefinition{
				Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}},
				Steps: []types.Step{{
					From:           "UAC",
					To:             "UAS",
					Method:         "INVITE",
					Type:           types.StepTypeSend,
					SDP:            &types.SDPConfig{Mode: tc.mode},
					StructuredBody: &types.BodyConfig{Parts: tc.parts},
				}},
			}
			var rules []string
			for _, e := range Validate(td) {
				rules = append(rules, e.Rule)
			}
			if tc.wantRule {
				assert.Contains(t, rules, "sdp_mode_generated_part")
			} else {
				assert.NotContains(t, rules, "sdp_mode_generated_part")
			}
		})
	}
}

func TestSDPModeNoneOnACKOnly(t *testing.T) {
	for _, tc := range []struct {
		method   string
		wantRule bool
	}{{"ACK", false}, {"INVITE", true}, {"UPDATE", true}} {
		t.Run(tc.method, func(t *testing.T) {
			td := &types.TestDefinition{
				Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}},
				Steps: []types.Step{{
					From: "UAC", To: "UAS", Method: tc.method, Type: types.StepTypeSend,
					SDP: &types.SDPConfig{Mode: types.SDPModeNone},
				}},
			}
			var rules []string
			for _, e := range Validate(td) {
				rules = append(rules, e.Rule)
			}
			if tc.wantRule {
				assert.Contains(t, rules, "sdp_mode_none_ack")
			} else {
				assert.NotContains(t, rules, "sdp_mode_none_ack")
			}
		})
	}
}

func TestSDPModeNoneFromWebRTC(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{{Name: "UAC", Media: "webrtc"}, {Name: "UAS"}},
		Steps: []types.Step{{
			From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend,
			SDP: &types.SDPConfig{Mode: types.SDPModeNone},
		}},
	}
	var rules []string
	for _, e := range Validate(td) {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "sdp_mode_none_webrtc")
}

func TestAdvertiseAddrs(t *testing.T) {
	tests := []struct {
		name      string
		p         types.Participant
		wantRules []string
	}{
		{
			name: "valid host and port",
			p:    types.Participant{Name: "UAC", Bind: "10.0.1.7:15060", AdvertiseSIP: "52.1.2.3:5060", AdvertiseMedia: "52.1.2.4"},
		},
		{
			name: "valid host only",
			p:    types.Participant{Name: "UAC", Bind: "10.0.1.7:15060", AdvertiseSIP: "sbc.example.com", AdvertiseMedia: "52.1.2.4"},
		},
		{
			name:      "a hostname advertise_sip alone leaves no SDP address",
			p:         types.Participant{Name: "UAC", Bind: "10.0.1.7:15060", AdvertiseSIP: "sbc.example.com"},
			wantRules: []string{"advertise_required"},
		},
		{
			name: "unresolved placeholders are not validated",
			p:    types.Participant{Name: "UAC", Bind: "10.0.1.7:15060", AdvertiseSIP: "{public_ip}", AdvertiseMedia: "{public_ip}"},
		},
		{
			name: "bracketed IPv6 host without a port",
			p:    types.Participant{Name: "UAC", Bind: "[::1]:15060", AdvertiseSIP: "[2001:db8::1]"},
		},
		{
			name: "IPv6 advertise_media",
			p:    types.Participant{Name: "UAC", Bind: "[::1]:15060", AdvertiseMedia: "2001:db8::1"},
		},
		{
			name:      "wildcard bind with no advertise_sip",
			p:         types.Participant{Name: "UAC", Bind: "0.0.0.0:15060"},
			wantRules: []string{"advertise_required"},
		},
		{
			name:      "empty-host bind with no advertise_sip",
			p:         types.Participant{Name: "UAC", Bind: ":15060"},
			wantRules: []string{"advertise_required"},
		},
		{
			name: "wildcard bind with advertise_sip is fine",
			p:    types.Participant{Name: "UAC", Bind: "0.0.0.0:15060", AdvertiseSIP: "52.1.2.3", AdvertiseMedia: "52.1.2.3"},
		},
		{
			name:      "wildcard bind advertising a hostname needs advertise_media",
			p:         types.Participant{Name: "UAC", Bind: "0.0.0.0:15060", AdvertiseSIP: "sbc.example.com"},
			wantRules: []string{"advertise_required"},
		},
		{
			name: "wildcard bind advertising a hostname plus advertise_media is fine",
			p:    types.Participant{Name: "UAC", Bind: "0.0.0.0:15060", AdvertiseSIP: "sbc.example.com", AdvertiseMedia: "52.1.2.4"},
		},
		{
			name: "wildcard bind advertising an IP needs no advertise_media",
			p:    types.Participant{Name: "UAC", Bind: "0.0.0.0:15060", AdvertiseSIP: "52.1.2.3"},
		},
		{
			name: "an unresolved advertise_sip on a wildcard bind is not judged",
			p:    types.Participant{Name: "UAC", Bind: "0.0.0.0:15060", AdvertiseSIP: "{public_ip}"},
		},
		{
			name: "an unresolved bind is not judged",
			p:    types.Participant{Name: "UAC", Bind: "{bind_addr}"},
		},
		{
			name:      "non-numeric port",
			p:         types.Participant{Name: "UAC", Bind: "10.0.1.7:15060", AdvertiseSIP: "52.1.2.3:sip"},
			wantRules: []string{"advertise_sip"},
		},
		{
			name:      "advertise_media with a port",
			p:         types.Participant{Name: "UAC", Bind: "10.0.1.7:15060", AdvertiseMedia: "52.1.2.4:16000"},
			wantRules: []string{"advertise_media"},
		},
		{
			name:      "advertise_media hostname",
			p:         types.Participant{Name: "UAC", Bind: "10.0.1.7:15060", AdvertiseMedia: "media.example.com"},
			wantRules: []string{"advertise_media"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := &types.TestDefinition{
				Participants: []types.Participant{tt.p},
				Steps:        []types.Step{{Index: 1, From: "UAC", To: "UAC", Method: "INVITE", Type: types.StepTypeSend}},
			}
			var rules []string
			for _, e := range Validate(td) {
				rules = append(rules, e.Rule)
			}
			for _, want := range tt.wantRules {
				assert.Contains(t, rules, want)
			}
			if len(tt.wantRules) == 0 {
				assert.NotContains(t, rules, "advertise_sip")
				assert.NotContains(t, rules, "advertise_media")
				assert.NotContains(t, rules, "advertise_required")
			}
		})
	}
}

func TestRetransmitAndCopiesRules(t *testing.T) {
	dut := types.Participant{Name: "DUT", Type: types.ParticipantTypeDUT}
	tests := []struct {
		name     string
		step     types.Step
		bench    bool
		wantRule string
	}{
		{"retransmit an INVITE", types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Retransmit: 1}, false, ""},
		{"retransmit an ACK", types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend, Retransmit: 1}, false, "retransmit_step"},
		{"retransmit a CANCEL", types.Step{From: "UAC", To: "UAS", Method: "CANCEL", Type: types.StepTypeSend, Retransmit: 1}, false, "retransmit_step"},
		{"retransmit from the DUT", types.Step{From: "DUT", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Retransmit: 1}, false, "retransmit_step"},
		{"retransmit a response", types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, Retransmit: 1}, false, "retransmit_step"},
		{"copies at a controlled receiver", types.Step{From: "DUT", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Value: "1"}}}, false, ""},
		{"copies on an ACK", types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Value: "1"}}}, false, "assert_copies_step"},
		{"copies at the DUT", types.Step{From: "UAC", To: "DUT", Method: "INVITE", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Value: "1"}}}, false, "assert_copies_step"},
		{"copies from a setup variable", types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Value: "{expected_copies}"}}}, false, ""},
		{"retransmit over TLS", types.Step{From: "TLSUAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Retransmit: 1}, false, "retransmit_transport"},
		{"copies not a count", types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Value: "two"}}}, false, "assert_copies_value"},
		{"copies in a benchmark", types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Value: "1"}}}, true, "assert_copies_benchmark"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			td := &types.TestDefinition{
				Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}, dut, {Name: "TLSUAC", Transport: "tls"}},
				Steps:        []types.Step{tc.step},
			}
			if tc.bench {
				td.Benchmark = &types.BenchmarkConfig{}
			}
			var rules []string
			for _, e := range Validate(td) {
				rules = append(rules, e.Rule)
			}
			for _, r := range []string{"retransmit_step", "retransmit_transport", "assert_copies_step", "assert_copies_value", "assert_copies_benchmark"} {
				if r == tc.wantRule {
					assert.Contains(t, rules, r)
				} else {
					assert.NotContains(t, rules, r)
				}
			}
		})
	}
}

func TestFromHost(t *testing.T) {
	tests := []struct {
		name     string
		host     string
		wantRule bool
	}{
		{name: "hostname", host: "anonymous.invalid"},
		{name: "hostname with port", host: "anonymous.invalid:5080"},
		{name: "IPv4 with port", host: "192.0.2.1:5060"},
		{name: "bracketed IPv6 with port", host: "[2001:db8::1]:5060"},
		{name: "unresolved placeholder is deferred", host: "{from_host}"},
		{name: "empty", host: "", wantRule: true},
		{name: "space in host", host: "bad host", wantRule: true},
		{name: "non-numeric port", host: "anonymous.invalid:sip", wantRule: true},
		{name: "port out of range", host: "anonymous.invalid:70000", wantRule: true},
		{name: "missing host", host: ":5060", wantRule: true},
		{name: "stray brace is not a placeholder", host: "{host", wantRule: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := &types.TestDefinition{
				Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}},
				Steps: []types.Step{{
					Index: 1, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
					Headers: map[string]string{"From-Host": tt.host},
				}},
			}
			var rules []string
			for _, e := range Validate(td) {
				rules = append(rules, e.Rule)
			}
			if tt.wantRule {
				assert.Contains(t, rules, "from_host")
			} else {
				assert.NotContains(t, rules, "from_host")
			}
		})
	}
}

// TestAssertOperatorRule: an operator its subject does not evaluate fails
// validation; a bare value (equals) on a subject that takes equals passes.
func TestAssertOperatorRule(t *testing.T) {
	tests := []struct {
		name string
		rule types.AssertRule
		want bool
	}{
		{"codec contains", types.AssertRule{Domain: types.AssertSDP, Subject: "codec", Operator: types.AssertContains, Value: "PCMU"}, false},
		{"codec misspelled operator", types.AssertRule{Domain: types.AssertSDP, Subject: "codec", Operator: types.AssertEquals, Value: "not_contains PCMU"}, true},
		{"bare direction", types.AssertRule{Domain: types.AssertSDP, Subject: "direction", Operator: types.AssertEquals, Value: "sendrecv"}, false},
		{"crypto matches", types.AssertRule{Domain: types.AssertSDP, Subject: "crypto", Operator: types.AssertMatches, Value: "AES*"}, true},
		{"telephone-event absent", types.AssertRule{Domain: types.AssertSDP, Subject: "telephone-event", Operator: types.AssertAbsent}, false},
		{"allow equals", types.AssertRule{Domain: types.AssertAllow, Operator: types.AssertEquals, Value: "INVITE"}, true},
		{"body type contains", types.AssertRule{Domain: types.AssertBody, Subject: "type", Operator: types.AssertContains, Value: "sdp"}, false},
		{"header format", types.AssertRule{Domain: types.AssertHeader, Subject: "CSeq", Operator: types.AssertFormat, Value: "^[0-9]+ INVITE$"}, false},
		{"tls version count", types.AssertRule{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertCount, Value: "1"}, true},
		{"part content count", types.AssertRule{Domain: types.AssertBody, Subject: "content", Selector: "application/sdp", Operator: types.AssertCount, Value: "1"}, false},
		{"part header count", types.AssertRule{Domain: types.AssertBody, Subject: "header:Content-ID", Selector: "application/sdp", Operator: types.AssertCount, Value: "1"}, true},
		{"parts contains", types.AssertRule{Domain: types.AssertBody, Subject: "parts", Operator: types.AssertContains, Value: "x"}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			td := &types.TestDefinition{
				Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}},
				Steps:        []types.Step{{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, Assertions: []types.AssertRule{tc.rule}}},
			}
			var rules []string
			for _, e := range Validate(td) {
				rules = append(rules, e.Rule)
			}
			if tc.want {
				assert.Contains(t, rules, "assert_operator")
			} else {
				assert.NotContains(t, rules, "assert_operator")
			}
		})
	}
}

// TestAssertOperatorSingleDiagnostic: one unsupported operator is one error,
// whichever domain it is in.
func TestAssertOperatorSingleDiagnostic(t *testing.T) {
	for _, rule := range []types.AssertRule{
		{Domain: types.AssertHeader, Subject: "X-Test", Operator: types.AssertStable},
		{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertContains, Value: "1.3"},
		{Domain: types.AssertBody, Subject: "content", Operator: types.AssertFormat, Value: "x"},
	} {
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Transport: "tls"}, {Name: "UAS", Transport: "tls"}},
			Steps:        []types.Step{{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, Assertions: []types.AssertRule{rule}}},
		}
		errs := Validate(td)
		assert.Len(t, errs, 1, "%s.%s %s: %v", rule.Domain, rule.Subject, rule.Operator, errs)
	}
}

// TestAssertRURIStep: @assert.ruri on a response step is refused.
func TestAssertRURIStep(t *testing.T) {
	ruri := []types.AssertRule{{Domain: types.AssertRURI, Subject: "Request-URI", Operator: types.AssertContains, Value: "x"}}
	for _, tc := range []struct {
		step types.Step
		want bool
	}{
		{types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Assertions: ruri}, false},
		{types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, Assertions: ruri}, true},
	} {
		td := &types.TestDefinition{Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}}, Steps: []types.Step{tc.step}}
		var rules []string
		for _, e := range Validate(td) {
			rules = append(rules, e.Rule)
		}
		if tc.want {
			assert.Contains(t, rules, "assert_ruri_step")
		} else {
			assert.NotContains(t, rules, "assert_ruri_step")
		}
	}
}

// TestSRTPCheckParticipant: srtp_secure and srtcp_present read the SDES tap,
// which only an srtp=sdes participant has.
func TestSRTPCheckParticipant(t *testing.T) {
	for _, tc := range []struct {
		srtp string
		want bool
	}{{"sdes", false}, {"", true}, {"{media_security}", false}} {
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", SRTP: tc.srtp}, {Name: "UAS", SRTP: "sdes"}},
			Steps: []types.Step{{Type: types.StepTypeMedia, From: "UAC", To: "UAS", Media: &types.MediaConfig{
				Assertions: []types.MediaAssertRule{{Participant: "UAC", Checks: []string{"srtp_secure", "srtcp_present"}}},
			}}},
		}
		var n int
		for _, e := range Validate(td) {
			if e.Rule == "srtp_check_participant" {
				n++
			}
		}
		if tc.want {
			assert.Equal(t, 2, n, "srtp=%q", tc.srtp)
		} else {
			assert.Zero(t, n, "srtp=%q", tc.srtp)
		}
	}
}

// TestSRTPRekeyNeedsSDES: @srtp.rekey true has nothing to re-key without a
// controlled SDES participant.
func TestSRTPRekeyNeedsSDES(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rekey bool
		parts []types.Participant
		want  bool
	}{
		{"off", false, []types.Participant{{Name: "UAC"}}, false},
		{"no sdes", true, []types.Participant{{Name: "UAC"}, {Name: "UAS"}}, true},
		{"sdes only on the DUT", true, []types.Participant{{Name: "UAC"}, {Name: "DUT", Type: types.ParticipantTypeDUT, SRTP: "sdes"}}, true},
		{"controlled sdes", true, []types.Participant{{Name: "UAC", SRTP: "sdes"}}, false},
		{"sdes placeholder", true, []types.Participant{{Name: "UAC", SRTP: "{media_security}"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			td := &types.TestDefinition{Participants: tc.parts, MediaDefaults: &types.MediaDefaults{SRTPRekey: tc.rekey}}
			got := slices.ContainsFunc(Validate(td), func(e Error) bool { return e.Rule == "srtp_rekey" })
			assert.Equal(t, tc.want, got)
		})
	}
	// A placeholder resolved by setup is checked again.
	td := &types.TestDefinition{Participants: []types.Participant{{Name: "UAC", SRTP: ""}}, MediaDefaults: &types.MediaDefaults{SRTPRekey: true}}
	assert.True(t, slices.ContainsFunc(Participants(td), func(e Error) bool { return e.Rule == "srtp_rekey" }), "resolved to no SDES")
}

// TestMediaNeedsPlaceholders: an srtp placeholder defers only the SRTP
// checks, and once setup resolves it Participants decides.
func TestMediaNeedsPlaceholders(t *testing.T) {
	td := func(srtp string, rtcpMux bool, check string) *types.TestDefinition {
		return &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", SRTP: srtp, RTCPMux: rtcpMux}, {Name: "UAS"}},
			Steps: []types.Step{{Type: types.StepTypeMedia, From: "UAC", To: "UAS", Media: &types.MediaConfig{
				Assertions: []types.MediaAssertRule{{Participant: "UAC", Checks: []string{check}}},
			}}},
		}
	}
	rules := func(errs []Error) []string {
		var out []string
		for _, e := range errs {
			out = append(out, e.Rule)
		}
		return out
	}
	assert.Contains(t, rules(Validate(td("{mode}", false, "rtcp_mux"))), "rtcp_mux_check_participant", "an srtp placeholder does not exempt rtcp_mux")
	assert.NotContains(t, rules(Validate(td("{mode}", false, "srtp_secure"))), "srtp_check_participant")
	assert.Contains(t, rules(Participants(td("", false, "srtp_secure"))), "srtp_check_participant", "resolved to no SDES")
	assert.NotContains(t, rules(Participants(td("sdes", false, "srtp_secure"))), "srtp_check_participant")
}

// TestUnplacedAssertions: every assertion the parser could not place is an
// error, not a warning that leaves the step unchecked.
func TestUnplacedAssertions(t *testing.T) {
	td := &types.TestDefinition{Participants: []types.Participant{{Name: "UAC"}}, Unplaced: []string{"a", "b"}}
	var n int
	for _, e := range Validate(td) {
		if e.Rule == "assert_unplaced" {
			n++
		}
	}
	assert.Equal(t, 2, n)
}

// TestHeaderSubjectRules: a malformed NAME[SEL].PART subject and a {msg.…}
// reference that cannot resolve fail validate; well-formed ones pass.
func TestHeaderSubjectRules(t *testing.T) {
	for _, tc := range []struct {
		rule types.AssertRule
		want string
	}{
		{types.AssertRule{Domain: types.AssertHeader, Subject: "Record-Route[*].host", Operator: types.AssertEquals, Value: "{msg.Contact.host}"}, ""},
		{types.AssertRule{Domain: types.AssertRURI, Subject: "Request-URI.user", Operator: types.AssertFormat, Value: `^\+`}, ""},
		{types.AssertRule{Domain: types.AssertHeader, Subject: "Contact[1].nope", Operator: types.AssertPresent}, "assert_header_subject"},
		{types.AssertRule{Domain: types.AssertRURI, Subject: "Request-URI[0]", Operator: types.AssertPresent}, "assert_header_subject"},
		{types.AssertRule{Domain: types.AssertHeader, Subject: "Contact.host", Operator: types.AssertEquals, Value: "{msg.Record-Route[*].host}"}, "assert_msg_ref"},
		{types.AssertRule{Domain: types.AssertTLS, Subject: "sni", Operator: types.AssertEquals, Value: "{msg.Contact[x].host}"}, "assert_msg_ref"},
		{types.AssertRule{Domain: types.AssertHeader, Subject: "Contact[*].host", Operator: types.AssertCount, Value: "1"}, "assert_operator"},
		{types.AssertRule{Domain: types.AssertHeader, Subject: "Diversion[*].host", Operator: types.AssertFormat, Value: "["}, "assert_pattern"},
		{types.AssertRule{Domain: types.AssertHeader, Subject: "Contact.user", Operator: types.AssertFormat, Value: `^\+1[0-9]{10}$`}, ""},
		{types.AssertRule{Domain: types.AssertHeader, Subject: "Contact.host", Operator: types.AssertFormat, Value: "^{sbc}$"}, ""},
	} {
		step := types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Assertions: []types.AssertRule{tc.rule}}
		td := &types.TestDefinition{Participants: []types.Participant{{Name: "UAC", Transport: "tls"}, {Name: "UAS", Transport: "tls"}}, Steps: []types.Step{step}}
		var rules []string
		for _, e := range Validate(td) {
			rules = append(rules, e.Rule)
		}
		if tc.want == "" {
			assert.Empty(t, rules, "%+v", tc.rule)
		} else {
			assert.Contains(t, rules, tc.want, "%+v", tc.rule)
		}
	}
}

// TestMediaChecksAreEvaluated: every media check validate accepts is one the
// evaluator implements.
func TestMediaChecksAreEvaluated(t *testing.T) {
	for check := range validMediaChecks {
		res := mediapkg.EvaluateCheck(check, mediapkg.Stats{})
		if strings.Contains(res.Error, "unknown media check") {
			cross := mediapkg.EvaluateCrossLegCheck(check, mediapkg.Stats{}, mediapkg.Stats{})
			assert.NotContains(t, cross.Error, "unknown", "validate accepts %q but no evaluator implements it", check)
		}
	}
}

// TestRTPCodecValue: rtp_codec takes an audio codec, not telephone-event or CN.
func TestRTPCodecValue(t *testing.T) {
	for _, tc := range []struct {
		codec string
		want  bool
	}{{"PCMA", false}, {"telephone-event", true}, {"CN", true}, {"", true}} {
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}},
			Steps: []types.Step{{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{
				Assertions: []types.MediaAssertRule{{Participant: "UAS", Properties: map[string]string{"rtp_codec": tc.codec}}},
			}}},
		}
		var rules []string
		for _, e := range Validate(td) {
			rules = append(rules, e.Rule)
		}
		if tc.want {
			assert.Contains(t, rules, "media_rtp_codec", tc.codec)
		} else {
			assert.NotContains(t, rules, "media_rtp_codec", tc.codec)
		}
	}
}

// TestRTCPMuxRules: rtcp_mux=true is for plain RTP, @sdp.rtcp-mux false
// contradicts it, and the rtcp_mux check needs it on every target.
func TestRTCPMuxRules(t *testing.T) {
	off := false
	plain := types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", RTCPMux: true}
	check := func(who string) types.Step {
		return types.Step{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{
			Direction: types.MediaDirectionSendRecv, Assertions: []types.MediaAssertRule{{Participant: who, Checks: []string{"rtcp_mux"}}},
		}}
	}
	tests := []struct {
		name       string
		uac, uas   types.Participant
		step       types.Step
		wantRule   string
		wantAbsent string
	}{
		{"plain rtp", plain, types.Participant{}, types.Step{}, "", "rtcp_mux_webrtc"},
		{"with webrtc", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Transport: "wss", Media: "webrtc", RTCPMux: true}, types.Participant{}, types.Step{}, "rtcp_mux_webrtc", ""},
		{"with media placeholder", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Media: "{media}", RTCPMux: true}, types.Participant{}, types.Step{}, "", "rtcp_mux_webrtc"},
		{"sdp edit drops it", plain, types.Participant{}, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, SDP: &types.SDPConfig{RTCPMux: &off}}, "rtcp_mux_sdp_false", ""},
		{"sdp edit from the other side", plain, types.Participant{}, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, SDP: &types.SDPConfig{RTCPMux: &off}}, "", "rtcp_mux_sdp_false"},
		{"check on a muxing participant", plain, types.Participant{}, check("UAC"), "", "rtcp_mux_check_participant"},
		{"check without the attribute", plain, types.Participant{}, check("UAS"), "rtcp_mux_check_participant", ""},
		{"check both with one muxing", plain, types.Participant{}, check("both"), "rtcp_mux_check_participant", ""},
		{"check both with both muxing", plain, types.Participant{Name: "UAS", Bind: "127.0.0.1:15062", RTCPMux: true}, check("both"), "", "rtcp_mux_check_participant"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uas := tt.uas
			if uas.Name == "" {
				uas = types.Participant{Name: "UAS", Bind: "127.0.0.1:15062"}
			}
			td := &types.TestDefinition{
				Participants: []types.Participant{tt.uac, uas},
				Steps:        []types.Step{{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}},
			}
			if tt.step.From != "" {
				td.Steps = append(td.Steps, tt.step)
			}
			var rules []string
			for _, e := range Validate(td) {
				rules = append(rules, e.Rule)
			}
			if tt.wantRule != "" {
				assert.Contains(t, rules, tt.wantRule)
			}
			if tt.wantAbsent != "" {
				assert.NotContains(t, rules, tt.wantAbsent)
			}
		})
	}

	td := &types.TestDefinition{Participants: []types.Participant{
		{Name: "UAC", Bind: "127.0.0.1:15060", Transport: "wss", Media: "webrtc", RTCPMux: true},
		{Name: "UAS", Bind: "127.0.0.1:15062"},
	}}
	var rules []string
	for _, e := range Participants(td) {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "rtcp_mux_webrtc", "a resolved media=webrtc is checked too")
}

// TestRTCPMuxCheckUnscopedBoth: with no Note, both reads the controlled
// participants of the active dialog's steps so far, as the runner does.
func TestRTCPMuxCheckUnscopedBoth(t *testing.T) {
	media := types.Step{Type: types.StepTypeMedia, Media: &types.MediaConfig{
		Direction: types.MediaDirectionSendRecv, Assertions: []types.MediaAssertRule{{Participant: "both", Checks: []string{"rtcp_mux"}}},
	}}
	invite := func(dlg, from, to string) types.Step {
		return types.Step{Dialog: dlg, From: from, To: to, Method: "INVITE", Type: types.StepTypeSend}
	}
	tests := []struct {
		name  string
		steps []types.Step
		want  bool
	}{
		{"active leg muxes, other dialog does not", []types.Step{invite("b", "DUT", "UAS"), invite("a", "UAC", "DUT"), media}, false},
		{"active dialog holds the plain participant", []types.Step{invite("a", "UAC", "DUT"), invite("b", "DUT", "UAS"), media}, true},
		{"no dialog reads none", []types.Step{invite("", "UAC", "DUT"), invite("", "DUT", "UAS"), media}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := &types.TestDefinition{
				Participants: []types.Participant{
					{Name: "UAC", Bind: "127.0.0.1:15060", RTCPMux: true},
					{Name: "DUT", Type: types.ParticipantTypeDUT, Target: "127.0.0.1:5060"},
					{Name: "UAS", Bind: "127.0.0.1:15062"},
				},
				Steps: tt.steps,
			}
			var rules []string
			for _, e := range Validate(td) {
				rules = append(rules, e.Rule)
			}
			if tt.want {
				assert.Contains(t, rules, "rtcp_mux_check_participant")
			} else {
				assert.NotContains(t, rules, "rtcp_mux_check_participant")
			}
		})
	}
}

// TestReadsRTPAgreesWithEvaluators: a single-leg check is in ReadsRTP exactly
// when what this side received over RTP changes its outcome; such a check
// needs a reader, which nothing else starts.
func TestReadsRTPAgreesWithEvaluators(t *testing.T) {
	sent := mediapkg.Stats{SSRCSent: []uint32{7}, PacketsSent: 50, EnergySent: 9000, VoicedSent: 40, CNSent: true, PayloadSent: map[uint8]int{0: 50}}
	received := sent
	received.SSRCRecv = []uint32{0, 9}
	received.PacketsRecv = 50
	received.EnergyRecv = 9000
	received.VoicedRecv = 40
	received.CNDetected = true
	received.Clipping = true
	received.PayloadRecv = map[uint8]int{0: 50}
	received.DTMFEvents = []mediapkg.DTMFEvent{{Event: 1, EndOfEvent: true}}
	for check := range validMediaChecks {
		if mediapkg.IsCrossLegCheck(check) {
			continue
		}
		before, after := mediapkg.EvaluateCheck(check, sent), mediapkg.EvaluateCheck(check, received)
		changes := before.Passed != after.Passed || before.Actual != after.Actual
		assert.Equal(t, changes, mediapkg.ReadsRTP(check), "check %q", check)
	}
}

func TestMediaVerifyEcho(t *testing.T) {
	for _, tc := range []struct {
		verify types.MediaVerify
		echo   bool
		want   bool
	}{{types.MediaVerifyBoth, true, true}, {types.MediaVerifyBoth, false, false}, {"", true, false}} {
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Bind: "127.0.0.1:15060"}, {Name: "UAS", Bind: "127.0.0.1:15062"}},
			Steps: []types.Step{{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{
				Direction: types.MediaDirectionSendRecv, Verify: tc.verify, EchoMode: tc.echo,
			}}},
		}
		var rules []string
		for _, e := range Validate(td) {
			rules = append(rules, e.Rule)
		}
		assert.Equal(t, tc.want, slices.Contains(rules, "media_verify_echo"), "verify=%q echo=%v", tc.verify, tc.echo)
	}
}

func TestParticipantRTCP(t *testing.T) {
	for _, tc := range []struct {
		p    types.Participant
		want bool
	}{
		{types.Participant{Name: "UAS", RTCP: "off"}, false},
		{types.Participant{Name: "UAS", RTCP: "OFF"}, false},
		{types.Participant{Name: "UAS", RTCP: "{trunk_rtcp}"}, false},
		{types.Participant{Name: "UAS", RTCP: "none"}, true},
		{types.Participant{Name: "UAS", RTCP: "off", RTCPMux: true}, true},
		{types.Participant{Name: "UAS", RTCP: "off", Media: "webrtc"}, true},
	} {
		var rules []string
		for _, e := range Validate(&types.TestDefinition{Participants: []types.Participant{tc.p}}) {
			rules = append(rules, e.Rule)
		}
		if tc.want {
			assert.Contains(t, rules, "participant_rtcp", "%+v", tc.p)
		} else {
			assert.NotContains(t, rules, "participant_rtcp", "%+v", tc.p)
		}
	}
}

func TestOnsetAndPreviewRules(t *testing.T) {
	media := func(bound string, to string) types.Step {
		return types.Step{Type: types.StepTypeMedia, From: "UAC", To: to, Media: &types.MediaConfig{
			Assertions: []types.MediaAssertRule{{Participant: "UAC", Properties: map[string]string{"onset": bound}}},
		}}
	}
	parts := []types.Participant{{Name: "UAC"}, {Name: "UAS"}, {Name: "DUT", Type: types.ParticipantTypeDUT}}
	rules := func(steps ...types.Step) []string {
		var out []string
		for _, e := range Validate(&types.TestDefinition{Participants: parts, Steps: steps}) {
			out = append(out, e.Rule)
		}
		return out
	}
	assert.NotContains(t, rules(media("100ms", "UAS")), "media_onset")
	assert.Contains(t, rules(media("soon", "UAS")), "media_onset")
	assert.Contains(t, rules(media("100ms", "DUT")), "media_onset", "the peer must be controlled")

	preview := func(code int, reliable bool) types.Step {
		return types.Step{Type: types.StepTypeResponse, From: "UAS", To: "UAC", StatusCode: code, Reliable: reliable, SDP: &types.SDPConfig{Preview: true}}
	}
	assert.NotContains(t, rules(preview(183, false)), "sdp_preview_step")
	assert.Contains(t, rules(preview(200, false)), "sdp_preview_step")
	assert.Contains(t, rules(preview(183, true)), "sdp_preview_step")
}

func TestCheckEvery(t *testing.T) {
	header := types.AssertRule{Domain: types.AssertHeader, Subject: "Contact[*].host", Operator: types.AssertEquals, Value: "sbc"}
	ruri := types.AssertRule{Domain: types.AssertRURI, Subject: "Request-URI.user", Operator: types.AssertFormat, Value: `^\+`}
	for _, tc := range []struct {
		name string
		e    types.EveryAssertion
		want bool
	}{
		{"valid", types.EveryAssertion{Filter: []string{"requests", "2xx", "INVITE", "180"}, Rule: header}, false},
		{"at a controlled participant", types.EveryAssertion{At: "UAS", Filter: []string{"requests"}, Rule: header}, false},
		{"at the DUT", types.EveryAssertion{At: "DUT", Filter: []string{"requests"}, Rule: header}, true},
		{"at nobody", types.EveryAssertion{At: "X", Filter: []string{"requests"}, Rule: header}, true},
		{"bad filter term", types.EveryAssertion{Filter: []string{"7xx"}, Rule: header}, true},
		{"ruri over responses", types.EveryAssertion{Filter: []string{"INVITE", "2xx"}, Rule: ruri}, true},
		{"ruri over requests", types.EveryAssertion{Filter: []string{"INVITE"}, Rule: ruri}, false},
		{"bad subject", types.EveryAssertion{Filter: []string{"requests"}, Rule: types.AssertRule{Domain: types.AssertHeader, Subject: "Contact.hostype", Operator: types.AssertPresent}}, true},
		{"bad operator", types.EveryAssertion{Filter: []string{"requests"}, Rule: types.AssertRule{Domain: types.AssertHeader, Subject: "Contact[*].host", Operator: types.AssertCount, Value: "1"}}, true},
		{"bad pattern", types.EveryAssertion{Filter: []string{"requests"}, Rule: types.AssertRule{Domain: types.AssertHeader, Subject: "X-A", Operator: types.AssertFormat, Value: "("}}, true},
		{"bad count", types.EveryAssertion{Filter: []string{"requests"}, Rule: types.AssertRule{Domain: types.AssertHeader, Subject: "Via", Operator: types.AssertCount, Value: "nope"}}, true},
	} {
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}, {Name: "DUT", Type: types.ParticipantTypeDUT}},
			Every:        []types.EveryAssertion{tc.e},
		}
		var rules []string
		for _, e := range Validate(td) {
			rules = append(rules, e.Rule)
		}
		if tc.want {
			assert.Contains(t, rules, "assert_every", tc.name)
		} else {
			assert.NotContains(t, rules, "assert_every", tc.name)
		}
	}
}

func TestCheckEveryBenchmark(t *testing.T) {
	td := &types.TestDefinition{Benchmark: &types.BenchmarkConfig{}, Every: []types.EveryAssertion{{Filter: []string{"requests"},
		Rule: types.AssertRule{Domain: types.AssertHeader, Subject: "Via", Operator: types.AssertPresent}}}}
	var found bool
	for _, e := range checkEvery(td) {
		found = found || strings.Contains(e.Message, "benchmark")
	}
	assert.True(t, found)
}

func TestRTPContinuousRules(t *testing.T) {
	step := func(ma types.MediaAssertRule) types.Step {
		return types.Step{Type: types.StepTypeMedia, From: "UAC", To: "DUT", Media: &types.MediaConfig{Assertions: []types.MediaAssertRule{ma}}}
	}
	unscoped := types.Step{Type: types.StepTypeMedia, Media: &types.MediaConfig{Assertions: []types.MediaAssertRule{{Participant: "both", Properties: map[string]string{"rtp_continuous": "200ms"}}}}}
	check := func(who string) types.MediaAssertRule {
		return types.MediaAssertRule{Participant: who, Checks: []string{"rtp_continuous"}}
	}
	prop := func(who, bound string) types.MediaAssertRule {
		return types.MediaAssertRule{Participant: who, Properties: map[string]string{"rtp_continuous": bound}}
	}
	parts := []types.Participant{{Name: "UAC"}, {Name: "WEB", Media: "webrtc"}, {Name: "DUT", Type: types.ParticipantTypeDUT}}
	tests := []struct {
		name  string
		ma    types.MediaAssertRule
		bench bool
		want  bool
	}{
		{"check on a controlled participant", check("UAC"), false, false},
		{"bound", prop("UAC", "100ms"), false, false},
		{"both skips the DUT leg", check("both"), false, false},
		{"bad bound", prop("UAC", "soon"), false, true},
		{"zero bound", prop("UAC", "0s"), false, true},
		{"on the DUT", check("DUT"), false, true},
		{"on media=webrtc", check("WEB"), false, true},
		{"in a benchmark", check("UAC"), true, true},
	}
	var rules []string
	for _, e := range Validate(&types.TestDefinition{Participants: parts, Steps: []types.Step{unscoped}}) {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "media_rtp_continuous", "an unscoped property resolves to every controlled participant, the webrtc one too")
	for _, tt := range tests {
		td := &types.TestDefinition{Participants: parts, Steps: []types.Step{step(tt.ma)}}
		if tt.bench {
			td.Benchmark = &types.BenchmarkConfig{}
		}
		var rules []string
		for _, e := range Validate(td) {
			rules = append(rules, e.Rule)
		}
		if tt.want {
			assert.Contains(t, rules, "media_rtp_continuous", tt.name)
		} else {
			assert.NotContains(t, rules, "media_rtp_continuous", tt.name)
		}
	}
}

// TestRTPContinuousActiveDialog: an unscoped check resolves to the active
// dialog's participants, as the runner does, so a webrtc endpoint outside
// it is not judged.
func TestRTPContinuousActiveDialog(t *testing.T) {
	parts := []types.Participant{{Name: "UAC"}, {Name: "WEB", Media: "webrtc"}, {Name: "DUT", Type: types.ParticipantTypeDUT}}
	steps := []types.Step{
		{Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE", Dialog: "call"},
		{Type: types.StepTypeMedia, Media: &types.MediaConfig{Assertions: []types.MediaAssertRule{{Participant: "both", Checks: []string{"rtp_continuous"}}}}},
	}
	for _, e := range Validate(&types.TestDefinition{Participants: parts, Steps: steps}) {
		assert.NotEqual(t, "media_rtp_continuous", e.Rule, e.Message)
	}
}

func TestSendCNRequiresCN(t *testing.T) {
	tests := []struct {
		name string
		cn   bool
		want bool
	}{
		{name: "send_cn without cn=true", want: true},
		{name: "send_cn with cn=true", cn: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := &types.TestDefinition{
				Participants:  []types.Participant{{Name: "UAC", Bind: "127.0.0.1:15060", Transport: "udp", CN: tt.cn}},
				MediaDefaults: &types.MediaDefaults{SendCN: true},
			}
			got := false
			for _, e := range Validate(td) {
				if e.Rule == "send_cn_requires_cn" {
					got = true
				}
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestSSRCConstantRules: ssrc_constant reads sipmaid's transport, as
// rtp_continuous does, so the same legs and runs are refused.
func TestSSRCConstantRules(t *testing.T) {
	parts := []types.Participant{{Name: "UAC"}, {Name: "WEB", Media: "webrtc"}, {Name: "DUT", Type: types.ParticipantTypeDUT}}
	tests := []struct {
		name  string
		who   string
		bench bool
		want  bool
	}{
		{"controlled participant", "UAC", false, false},
		{"both skips the DUT leg", "both", false, false},
		{"on the DUT", "DUT", false, true},
		{"on media=webrtc", "WEB", false, true},
		{"in a benchmark", "UAC", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ma := types.MediaAssertRule{Participant: tt.who, Checks: []string{"ssrc_constant"}}
			td := &types.TestDefinition{Participants: parts, Steps: []types.Step{
				{Type: types.StepTypeMedia, From: "UAC", To: "DUT", Media: &types.MediaConfig{Assertions: []types.MediaAssertRule{ma}}},
			}}
			if tt.bench {
				td.Benchmark = &types.BenchmarkConfig{}
			}
			var rules []string
			for _, e := range Validate(td) {
				rules = append(rules, e.Rule)
			}
			assert.Equal(t, tt.want, slices.Contains(rules, "media_ssrc_constant"), "rules: %v", rules)
			assert.NotContains(t, rules, "media_assert_check")
		})
	}
	// A participant on two INVITE dialogs has one media stream for both.
	two := &types.TestDefinition{Participants: parts, Steps: []types.Step{
		{Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE", Dialog: "a"},
		{Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE", Dialog: "b"},
		{Type: types.StepTypeMedia, From: "UAC", To: "DUT", Media: &types.MediaConfig{Assertions: []types.MediaAssertRule{{Participant: "UAC", Checks: []string{"ssrc_constant"}}}}},
	}}
	var rules []string
	for _, e := range Validate(two) {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "media_ssrc_constant")

	// Steps before any @dialog run in "default": naming it later is one dialog.
	same := &types.TestDefinition{Participants: parts, Steps: []types.Step{
		{Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE"},
		{Type: types.StepTypeSend, From: "UAC", To: "DUT", Method: "INVITE", Dialog: "default"},
		{Type: types.StepTypeMedia, From: "UAC", To: "DUT", Media: &types.MediaConfig{Assertions: []types.MediaAssertRule{{Participant: "UAC", Checks: []string{"ssrc_constant"}}}}},
	}}
	for _, e := range Validate(same) {
		assert.NotEqual(t, "media_ssrc_constant", e.Rule, e.Message)
	}
}

// TestTrackedMediaAfterSetup: a media mode setup resolves to webrtc is
// refused by the post-setup pass, for both transport-read checks.
func TestTrackedMediaAfterSetup(t *testing.T) {
	for _, check := range []string{"rtp_continuous", "ssrc_constant"} {
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Media: "webrtc"}, {Name: "DUT", Type: types.ParticipantTypeDUT}},
			Steps:        []types.Step{{Type: types.StepTypeMedia, From: "UAC", To: "DUT", Media: &types.MediaConfig{Assertions: []types.MediaAssertRule{{Participant: "UAC", Checks: []string{check}}}}}},
		}
		var rules []string
		for _, e := range Participants(td) {
			rules = append(rules, e.Rule)
		}
		assert.Contains(t, rules, "media_"+check)
	}
}

func TestSessionRefreshRules(t *testing.T) {
	tests := []struct {
		name  string
		mode  string
		bench bool
		want  bool
	}{
		{"answer", "answer", false, false},
		{"unknown mode", "refresh", false, true},
		{"in a benchmark", "answer", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := &types.TestDefinition{SessionRefresh: tt.mode}
			if tt.bench {
				td.Benchmark = &types.BenchmarkConfig{}
			}
			var rules []string
			for _, e := range Validate(td) {
				rules = append(rules, e.Rule)
			}
			assert.Equal(t, tt.want, slices.Contains(rules, "session_refresh"), "rules: %v", rules)
		})
	}
}
