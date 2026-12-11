package validate

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hasRule reports whether errs holds an error for rule.
func hasRule(errs []Error, rule string) bool {
	return slices.ContainsFunc(errs, func(e Error) bool { return e.Rule == rule })
}

// ruleNames lists the rule of every error, in order.
func ruleNames(errs []Error) []string {
	rules := make([]string, 0, len(errs))
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	return rules
}

// ruleCase is a scenario with the rules Validate must and must not report.
type ruleCase struct {
	name         string
	td           *types.TestDefinition
	want, absent []string
}

func checkRules(t *testing.T, cases []ruleCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := Validate(tc.td)
			for _, r := range tc.want {
				assert.True(t, hasRule(errs, r), "expected %s error, got: %+v", r, errs)
			}
			for _, r := range tc.absent {
				assert.False(t, hasRule(errs, r), "unexpected %s error in %+v", r, errs)
			}
		})
	}
}

var dutPart = types.Participant{Name: "DUT", Type: types.ParticipantTypeDUT}

func controlled(names ...string) []types.Participant {
	out := make([]types.Participant, len(names))
	for i, n := range names {
		out[i] = types.Participant{Name: n}
	}
	return out
}

// mediaStepTD is a scenario with one media step from..to carrying rule.
func mediaStepTD(from, to string, rule types.MediaAssertRule, participants ...types.Participant) *types.TestDefinition {
	return &types.TestDefinition{
		Participants: participants,
		Steps: []types.Step{{Type: types.StepTypeMedia, From: from, To: to,
			Media: &types.MediaConfig{Assertions: []types.MediaAssertRule{rule}}}},
	}
}

// benchmarkTD is a DUT scenario with generated numbers and benchmark config b.
func benchmarkTD(b *types.BenchmarkConfig) *types.TestDefinition {
	gen := func() *types.GenerateConfig {
		return &types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+1NXXNXXXXXX"}
	}
	return &types.TestDefinition{Participants: []types.Participant{dutPart}, From: gen(), To: gen(), Benchmark: b}
}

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
	checkRules(t, []ruleCase{{
		name: "uppercase dialog name",
		td: &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Type: types.ParticipantTypeDUT}},
			Steps:        []types.Step{{Dialog: "INVALID", Method: "INVITE"}},
		},
		want: []string{"dialog_name"},
	}})
}

// TestMediaAssertCrossLegArity pins the cluster-5 #2 rule: a cross-leg media
// check (rtcp_passthrough, rtcp_terminated) needs Participant "both". A single
// named participant, a third declared one, and an empty one all trip it.
func TestMediaAssertCrossLegArity(t *testing.T) {
	const arity = "media_assert_crossleg_arity"
	rule := func(participant, check string) types.MediaAssertRule {
		return types.MediaAssertRule{Participant: participant, Checks: []string{check}}
	}
	checkRules(t, []ruleCase{
		{"rejects a single participant", mediaStepTD("UAC", "UAS", rule("UAC", "rtcp_passthrough"), controlled("UAC", "UAS")...), []string{arity}, nil},
		{"rejects a third declared participant", mediaStepTD("UAC", "UAS", rule("MIDDLE", "rtcp_passthrough"), controlled("UAC", "UAS", "MIDDLE")...), []string{arity}, nil},
		{"rejects an empty participant", mediaStepTD("UAC", "UAS", rule("", "rtcp_terminated"), controlled("UAC", "UAS")...), []string{arity}, nil},
		{"accepts both", mediaStepTD("UAC", "UAS", rule("both", "rtcp_terminated"), controlled("UAC", "UAS")...), nil, []string{arity}},
	})
	// A benchmark runs each participant in its own role, so no runner holds
	// both collectors.
	bench := mediaStepTD("UAC", "UAS", rule("both", "rtcp_passthrough"), controlled("UAC", "UAS")...)
	bench.Benchmark = &types.BenchmarkConfig{}
	assert.Contains(t, ruleNames(Validate(bench)), "media_assert_crossleg_benchmark")
}

func TestUndeclaredParticipant(t *testing.T) {
	checkRules(t, []ruleCase{{
		name: "step to an undeclared participant",
		td: &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Type: types.ParticipantTypeDUT}},
			Steps:        []types.Step{{From: "UAC", To: "UNKNOWN", Method: "INVITE"}},
		},
		want: []string{"participant_undeclared"},
	}})
}

func TestBenchmarkRequiresFromTo(t *testing.T) {
	checkRules(t, []ruleCase{{
		name: "no generated numbers",
		td: &types.TestDefinition{
			Participants: []types.Participant{dutPart},
			Benchmark:    &types.BenchmarkConfig{CPS: 500, Concurrency: 200, Duration: 5 * time.Minute},
		},
		want: []string{"benchmark_from_to"},
	}})
}

func TestBenchmarkStopCondition(t *testing.T) {
	checkRules(t, []ruleCase{
		{"calls without a duration is a stop condition", benchmarkTD(&types.BenchmarkConfig{CPS: 10, Concurrency: 5, Calls: 500}), nil, []string{"benchmark_stop_condition"}},
		{"neither duration nor calls", benchmarkTD(&types.BenchmarkConfig{CPS: 10, Concurrency: 5}), []string{"benchmark_stop_condition"}, nil},
		// A negative on one field is rejected even when the other is positive,
		// rather than being masked as "unset".
		{"negative duration beside calls", benchmarkTD(&types.BenchmarkConfig{CPS: 10, Concurrency: 5, Calls: 500, Duration: -30 * time.Second}), []string{"benchmark_negative"}, nil},
	})
}

func TestBenchmarkMediaSample(t *testing.T) {
	sample := func(p *float64) *types.TestDefinition {
		return benchmarkTD(&types.BenchmarkConfig{CPS: 10, Concurrency: 5, Calls: 50, MediaSamplePct: p})
	}
	checkRules(t, []ruleCase{
		{"absent", sample(nil), nil, []string{"benchmark_media_sample"}},
		{"zero", sample(new(0.0)), nil, []string{"benchmark_media_sample"}},
		{"negative", sample(new(-1.0)), []string{"benchmark_media_sample"}, nil},
		{"over 100", sample(new(101.0)), []string{"benchmark_media_sample"}, nil},
		{"not a number", sample(new(math.NaN())), []string{"benchmark_media_sample"}, nil},
	})
}

func TestBenchmarkTiers(t *testing.T) {
	checkRules(t, []ruleCase{
		// Ramp mode: tiers supply cps/duration, so no base cps/concurrency needed.
		{"tiers supply cps and duration",
			benchmarkTD(&types.BenchmarkConfig{Tiers: []types.RampTier{{CPS: 1000, Concurrency: 10000, Duration: 60 * time.Second}}}),
			nil, []string{"benchmark_required", "benchmark_stop_condition", "benchmark_tier"}},
		{"tier without a duration", benchmarkTD(&types.BenchmarkConfig{Tiers: []types.RampTier{{CPS: 1000}}}), []string{"benchmark_tier"}, nil},
		// Not silently run at cps.
		{"tier with negative concurrency",
			benchmarkTD(&types.BenchmarkConfig{Tiers: []types.RampTier{{CPS: 1000, Concurrency: -10000, Duration: 60 * time.Second}}}),
			[]string{"benchmark_tier"}, nil},
	})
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
	rules := ruleNames(Validate(td))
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
	rules := ruleNames(Validate(td))
	assert.Contains(t, rules, "dialog_ref")
}

func TestAtLeastOnePassthrough(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
	}
	rules := ruleNames(Validate(td))
	assert.Contains(t, rules, "passthrough_required")
}

func TestDuplicateBindAddress(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC", Bind: "127.0.0.1:15060"},
			{Name: "UAS", Bind: "127.0.0.1:15060"},
		},
	}
	rules := ruleNames(Validate(td))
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
	rules := ruleNames(Validate(td))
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
			rules := ruleNames(Validate(td))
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
	// holdStep holds names, each playing a WAV.
	holdStep := func(names ...string) types.Step {
		plays := map[string]string{}
		for _, n := range names {
			plays[n] = "audio/tone-440.wav"
		}
		return types.Step{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{Direction: types.MediaDirectionSendRecv, PlayFiles: plays, Hold: names}}
	}
	holdPlaying := func(unnamed string, plays map[string]string, names ...string) types.Step {
		return types.Step{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{Direction: types.MediaDirectionSendRecv, PlayFile: unnamed, PlayFiles: plays, Hold: names}}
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
		{"hold ok", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060"}, holdStep("UAC", "UAS"), "", "media_hold"},
		{"hold unknown participant", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060"}, holdStep("NOPE"), "media_hold", ""},
		{"hold passthrough participant", types.Participant{Name: "UAC", Type: types.ParticipantTypeDUT, Target: "127.0.0.1:5060"}, holdStep("UAC"), "media_hold", ""},
		{"hold the unnamed play's sender", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060"}, holdPlaying("audio/tone-440.wav", nil, "UAC"), "", "media_hold"},
		{"hold with nothing played", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060"}, holdPlaying("", map[string]string{"UAS": "audio/tone-440.wav"}, "UAC"), "media_hold", ""},
		{"hold another side's unnamed play", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060"}, holdPlaying("audio/tone-440.wav", nil, "UAS"), "media_hold", ""},
		{"hold an Opus file", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060"}, holdPlaying("", map[string]string{"UAC": "audio/tone.opus"}, "UAC"), "media_hold", ""},
		{"hold an unnamed Opus play beside a named WAV", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060"}, holdPlaying("audio/tone.opus", map[string]string{"UAC": "audio/tone-440.wav"}, "UAC"), "media_hold", ""},
		{"hold on an Opus participant", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Codec: "opus"}, holdStep("UAC"), "media_hold", ""},
		{"codec opus", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Codec: "opus"}, types.Step{}, "", "codec_unknown"},
		{"codec g722", types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", Codec: "g722"}, types.Step{}, "", "codec_unknown"},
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
			rules := ruleNames(Validate(td))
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
			{Name: "UAS", Bind: "127.0.0.1:15062", ClockSkew: "-1000"},
		},
		Steps:     []types.Step{{From: "UAC", To: "UAS", Method: "INVITE"}},
		Benchmark: &types.BenchmarkConfig{},
	}
	rules := ruleNames(Participants(td))
	for _, want := range []string{"media_webrtc_benchmark", "video_requires_stream_transport", "codec_unknown", "participant_clock_skew"} {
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
	rules := ruleNames(Validate(td))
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
	rules := ruleNames(Validate(td))
	assert.Contains(t, rules, "assert_sdp_subject")
}

func TestSetupParamsJSON(t *testing.T) {
	withSetup := func(run, raw string) *types.TestDefinition {
		return &types.TestDefinition{Participants: []types.Participant{dutPart},
			Setup: &types.SetupConfig{Run: run, Params: map[string]string{"_raw": raw}}}
	}
	withTeardown := func(run, raw string) *types.TestDefinition {
		return &types.TestDefinition{Participants: []types.Participant{dutPart},
			Teardown: &types.SetupConfig{Run: run, Params: map[string]string{"_raw": raw}}}
	}
	checkRules(t, []ruleCase{
		{"malformed setup params", withSetup("test.provision", "{invalid json"), []string{"setup_params_json"}, nil},
		{"valid setup params", withSetup("test.provision", `{"api_url": "https://example.com"}`), nil, []string{"setup_params_json"}},
		{"malformed teardown params", withTeardown("test.cleanup", "not json at all"), []string{"teardown_params_json"}, nil},
	})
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

func TestMediaAssertPropertyAndCheckNames(t *testing.T) {
	uasRule := func(r types.MediaAssertRule) *types.TestDefinition {
		r.Participant = "UAS"
		return mediaStepTD("DUT", "UAS", r, dutPart, types.Participant{Name: "UAS"})
	}
	uacRule := func(check string) *types.TestDefinition {
		return mediaStepTD("UAC", "DUT", types.MediaAssertRule{Participant: "UAC", Checks: []string{check}}, dutPart, types.Participant{Name: "UAC"})
	}
	checkRules(t, []ruleCase{
		{"unknown property", uasRule(types.MediaAssertRule{Properties: map[string]string{"codce": "PCMU"}}), []string{"media_assert_property"}, nil},
		{"unknown check", uasRule(types.MediaAssertRule{Checks: []string{"ssrc_stabl"}}), []string{"media_assert_check"}, nil},
		{"rtcp_mux_negotiated is a check", uacRule("rtcp_mux_negotiated"), nil, []string{"media_assert_check"}},
		{"cn_generated is a check", uacRule("cn_generated"), nil, []string{"media_assert_check"}},
		{"cn_in_speech_absent is a check", uacRule("cn_in_speech_absent"), nil, []string{"media_assert_check"}},
		{"dtmf_telephone_event is a check", uasRule(types.MediaAssertRule{Checks: []string{"dtmf_telephone_event"}}), nil, []string{"media_assert_check"}},
		{"valid properties and checks",
			uasRule(types.MediaAssertRule{Properties: map[string]string{"codec": "PCMU", "srtp": "sdes"}, Checks: []string{"ssrc_stable", "bidirectional"}}),
			nil, []string{"media_assert_property", "media_assert_check"}},
	})
}

func TestMediaAssertBothAmbiguity(t *testing.T) {
	both := types.MediaAssertRule{Participant: "both", Checks: []string{"bidirectional"}}
	const ambiguous = "media_assert_both_ambiguous"
	checkRules(t, []ruleCase{
		{"no scope among three controlled participants", mediaStepTD("", "", both, dutPart, types.Participant{Name: "UAC"}, types.Participant{Name: "UAS"}, types.Participant{Name: "PROXY"}), []string{ambiguous}, nil},
		// Note over UAC,UAS sets From=UAC, To=UAS.
		{"note-scoped", mediaStepTD("UAC", "UAS", both, dutPart, types.Participant{Name: "UAC"}, types.Participant{Name: "UAS"}, types.Participant{Name: "PROXY"}), nil, []string{ambiguous}},
		{"two controlled", mediaStepTD("UAC", "UAS", both, dutPart, types.Participant{Name: "UAC"}, types.Participant{Name: "UAS"}), nil, []string{ambiguous}},
	})
}

// --- TLS assertion validation ---

func TestTLSAssertionRules(t *testing.T) {
	tlsRule := func(subject string, op types.AssertOp, value string) *types.TestDefinition {
		return &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Type: types.ParticipantTypeSIP, Transport: "tls"}, {Name: "UAS", Type: types.ParticipantTypeDUT}},
			Steps: []types.Step{{
				From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
				Assertions: []types.AssertRule{{Domain: types.AssertTLS, Subject: subject, Operator: op, Value: value}},
			}},
		}
	}
	checkRules(t, []ruleCase{
		{"valid", tlsRule("version", types.AssertEquals, "1.3"), nil, []string{"tls_unknown_subject", "assert_operator"}},
		{"unknown subject", tlsRule("foobar", types.AssertEquals, "x"), []string{"tls_unknown_subject"}, nil},
		// "version" does not support "contains".
		{"unsupported operator", tlsRule("version", types.AssertContains, "1.3"), []string{"assert_operator"}, nil},
	})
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
			rules := ruleNames(Validate(td))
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
			rules := ruleNames(Validate(td))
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
	rules := ruleNames(Validate(td))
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
			rules := ruleNames(Validate(td))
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

func TestCopiesRules(t *testing.T) {
	dut := types.Participant{Name: "DUT", Type: types.ParticipantTypeDUT}
	tests := []struct {
		name     string
		step     types.Step
		bench    bool
		wantRule string
	}{
		{"copies at a controlled receiver", types.Step{From: "DUT", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Value: "1"}}}, false, ""},
		{"copies on an ACK", types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Value: "1"}}}, false, "assert_copies_step"},
		{"copies at the DUT", types.Step{From: "UAC", To: "DUT", Method: "INVITE", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Value: "1"}}}, false, "assert_copies_step"},
		{"copies from a setup variable", types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Value: "{expected_copies}"}}}, false, ""},
		{"copies not a count", types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Value: "two"}}}, false, "assert_copies_value"},
		{"copies on a response at a controlled receiver", types.Step{From: "DUT", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Operator: types.AssertRange, Value: ">=11"}}}, false, ""},
		{"copies on a response at the DUT", types.Step{From: "UAS", To: "DUT", StatusCode: 200, Type: types.StepTypeResponse,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Value: "1"}}}, false, "assert_copies_step"},
		{"copies range not a bound", types.Step{From: "DUT", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Operator: types.AssertRange, Value: ">=many"}}}, false, "assert_copies_value"},
		{"copies range from a setup variable", types.Step{From: "DUT", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Operator: types.AssertRange, Value: ">={min_copies}"}}}, false, ""},
		{"copies of zero", types.Step{From: "DUT", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Operator: types.AssertEquals, Value: "0"}}}, false, "assert_copies_value"},
		{"copies from a setup variable with a bad operator", types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertCopies, Operator: types.AssertContains, Value: "{expected_copies}"}}}, false, "assert_copies_value"},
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
			rules := ruleNames(Validate(td))
			for _, r := range []string{"assert_copies_step", "assert_copies_value", "assert_copies_benchmark"} {
				if r == tc.wantRule {
					assert.Contains(t, rules, r)
				} else {
					assert.NotContains(t, rules, r)
				}
			}
		})
	}
}

// A @retransmit copy needs an original above it and a controlled end over
// UDP, and carries nothing that would change its bytes.
func TestRetransmitRules(t *testing.T) {
	t.Parallel()

	invite := types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}
	ok200 := types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}
	copyOf := func(s types.Step, args string) types.Step {
		s.Retransmit, s.RetransmitArgs = true, args
		return s
	}
	with := func(s types.Step, f func(*types.Step)) types.Step {
		f(&s)
		return s
	}
	tests := []struct {
		name     string
		steps    []types.Step
		wantRule string
	}{
		{"an INVITE", []types.Step{invite, copyOf(invite, "")}, ""},
		{"a 200 with a delay", []types.Step{invite, ok200, copyOf(ok200, "delay=500ms")}, ""},
		{"a copy of a copy", []types.Step{invite, copyOf(invite, ""), copyOf(invite, "delay=1s")}, ""},
		{"an ACK", []types.Step{with(invite, func(s *types.Step) { s.Method = "ACK" }), copyOf(with(invite, func(s *types.Step) { s.Method = "ACK" }), "")}, ""},
		{"from the DUT to a controlled receiver", []types.Step{
			with(invite, func(s *types.Step) { s.From = "DUT" }), copyOf(with(invite, func(s *types.Step) { s.From = "DUT" }), ""),
		}, ""},
		{"no original", []types.Step{copyOf(invite, "")}, "retransmit_original"},
		{"another method above", []types.Step{with(invite, func(s *types.Step) { s.Method = "BYE" }), copyOf(invite, "")}, "retransmit_original"},
		{"another status above", []types.Step{invite, with(ok200, func(s *types.Step) { s.StatusCode = 180 }), copyOf(ok200, "")}, "retransmit_original"},
		{"another branch above", []types.Step{invite, with(ok200, func(s *types.Step) { s.Branch = "a" }), copyOf(ok200, "")}, "retransmit_original"},
		{"count is a line each", []types.Step{invite, copyOf(invite, "count=2")}, "retransmit_args"},
		{"delay not a duration", []types.Step{invite, copyOf(invite, "delay=soon")}, "retransmit_args"},
		{"between DUTs", []types.Step{
			with(invite, func(s *types.Step) { s.From, s.To = "DUT", "DUT" }), copyOf(with(invite, func(s *types.Step) { s.From, s.To = "DUT", "DUT" }), ""),
		}, "retransmit_step"},
		{"over TLS", []types.Step{
			with(invite, func(s *types.Step) { s.From = "TLSUAC" }), copyOf(with(invite, func(s *types.Step) { s.From = "TLSUAC" }), ""),
		}, "retransmit_transport"},
		{"in a benchmark", nil, "retransmit_benchmark"},
		{"the 200 to a CANCEL", []types.Step{invite, with(ok200, func(s *types.Step) { s.StatusCode = 180 }),
			with(invite, func(s *types.Step) { s.Method = "CANCEL" }), ok200, copyOf(ok200, "")}, "retransmit_original"},
		{"a late 200 to the cancelled INVITE", []types.Step{invite, with(ok200, func(s *types.Step) { s.StatusCode = 180 }),
			with(invite, func(s *types.Step) { s.Method = "CANCEL" }), ok200, ok200, copyOf(ok200, "")}, ""},
		{"the 200 to a CANCEL from the DUT", []types.Step{
			with(invite, func(s *types.Step) { s.To = "DUT" }), with(invite, func(s *types.Step) { s.To, s.Method = "DUT", "CANCEL" }),
			with(ok200, func(s *types.Step) { s.From = "DUT" }), copyOf(with(ok200, func(s *types.Step) { s.From = "DUT" }), ""),
		}, ""},
		{"a media step", []types.Step{{Type: types.StepTypeMedia, Label: "RTP"}, copyOf(types.Step{Type: types.StepTypeMedia, Label: "RTP"}, "")}, "retransmit_step"},
		{"with a header", []types.Step{invite, with(copyOf(invite, ""), func(s *types.Step) { s.Headers = map[string]string{"X-A": "1"} })}, "retransmit_shaped"},
		{"with @reliable", []types.Step{invite, with(ok200, func(s *types.Step) { s.StatusCode = 183 }),
			with(copyOf(ok200, ""), func(s *types.Step) { s.StatusCode, s.Reliable = 183, true })}, "retransmit_shaped"},
	}
	rules := []string{"retransmit_args", "retransmit_original", "retransmit_step", "retransmit_transport", "retransmit_shaped", "retransmit_benchmark"}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			td := &types.TestDefinition{
				Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}, {Name: "DUT", Type: types.ParticipantTypeDUT}, {Name: "TLSUAC", Transport: "tls"}},
				Steps:        tc.steps,
			}
			if tc.steps == nil {
				td.Steps = []types.Step{invite, copyOf(invite, "")}
				td.Benchmark = &types.BenchmarkConfig{}
			}
			got := ruleNames(Validate(td))
			for _, r := range rules {
				if r == tc.wantRule {
					assert.Contains(t, got, r)
				} else {
					assert.NotContains(t, got, r)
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
			rules := ruleNames(Validate(td))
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
			rules := ruleNames(Validate(td))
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
		rules := ruleNames(Validate(td))
		if tc.want {
			assert.Contains(t, rules, "assert_ruri_step")
		} else {
			assert.NotContains(t, rules, "assert_ruri_step")
		}
	}
}

// TestAssertReasonStep: @assert.reason on a request step is refused, and
// it takes no presence operator.
func TestAssertReasonStep(t *testing.T) {
	rule := func(op types.AssertOp) []types.AssertRule {
		return []types.AssertRule{{Domain: types.AssertReason, Subject: types.ReasonPhrase, Operator: op, Value: "x"}}
	}
	for _, tc := range []struct {
		step types.Step
		want string
	}{
		{types.Step{From: "UAS", To: "UAC", StatusCode: 603, Type: types.StepTypeResponse, Assertions: rule(types.AssertEquals)}, ""},
		{types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Assertions: rule(types.AssertEquals)}, "assert_reason_step"},
		{types.Step{From: "UAS", To: "UAC", StatusCode: 603, Type: types.StepTypeResponse, Assertions: rule(types.AssertAbsent)}, "assert_operator"},
	} {
		td := &types.TestDefinition{Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}}, Steps: []types.Step{tc.step}}
		rules := ruleNames(Validate(td))
		if tc.want == "" {
			assert.Empty(t, rules)
		} else {
			assert.Contains(t, rules, tc.want)
		}
	}
}

// TestAssertExcludesToken: excludes takes exactly one token.
func TestAssertExcludesToken(t *testing.T) {
	for value, ok := range map[string]bool{"100rel": true, "{tag}": true, "": false, "a, b": false, "refer;x=1": false, "a b": false, `"100rel"`: false, "a=b": false} {
		step := types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
			Assertions: []types.AssertRule{{Domain: types.AssertHeader, Subject: "Supported", Operator: types.AssertExcludes, Value: value}}}
		td := &types.TestDefinition{Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}}, Steps: []types.Step{step}}
		rules := ruleNames(Validate(td))
		if ok {
			assert.NotContains(t, rules, "assert_excludes_token", value)
		} else {
			assert.Contains(t, rules, "assert_excludes_token", value)
		}
	}
}

// TestCertNamesExcludesName: a certificate name is no header token; a CN
// may hold spaces.
func TestCertNamesExcludesName(t *testing.T) {
	t.Parallel()

	step := types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		Assertions: []types.AssertRule{{Domain: types.AssertTLS, Subject: "cert_names", Operator: types.AssertExcludes, Value: "Acme Corporation"}}}
	td := &types.TestDefinition{Participants: []types.Participant{{Name: "UAC", Transport: "tls"}, {Name: "UAS", Transport: "tls"}}, Steps: []types.Step{step}}
	assert.Empty(t, ruleNames(Validate(td)))
}

// TestAssertOriginOperators: @assert.sdp.origin takes same or next with no
// value, and another assertion's value may start with either word.
func TestAssertOriginOperators(t *testing.T) {
	for line, want := range map[string]string{
		"@assert.sdp.origin same":        "",
		"@assert.sdp.origin next":        "",
		"@assert.body same as before":    "",
		"@assert.sdp.origin next 3":      "assert_origin_value",
		"@assert.sdp.origin same again":  "assert_origin_value",
		"@assert.sdp.origin equals 3":    "assert_operator",
		"@assert.reason next hop failed": "",
	} {
		td, err := parser.Parse("sequenceDiagram\n  participant UAC\n  participant UAS\n  UAS->>UAC: 486 Busy Here\n  %% " + line + "\n")
		require.NoError(t, err, line)
		rules := ruleNames(Validate(td))
		if want == "" {
			assert.Empty(t, rules, line)
		} else {
			assert.Contains(t, rules, want, line)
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
	rules := ruleNames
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
		rules := ruleNames(Validate(td))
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
	for _, check := range mediapkg.Checks() {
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
		rules := ruleNames(Validate(td))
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
			rules := ruleNames(Validate(td))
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
	rules := ruleNames(Participants(td))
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
			rules := ruleNames(Validate(td))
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
	received.CNRecv = 3
	received.AudioRecv = 50
	received.NegotiatedAudioRecv = 50
	received.Clipping = true
	received.PayloadRecv = map[uint8]int{0: 50}
	received.DTMFEvents = []mediapkg.DTMFEvent{{Event: 1, EndOfEvent: true}}
	for _, check := range mediapkg.Checks() {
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
		rules := ruleNames(Validate(td))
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
		rules := ruleNames(Validate(&types.TestDefinition{Participants: []types.Participant{tc.p}}))
		if tc.want {
			assert.Contains(t, rules, "participant_rtcp", "%+v", tc.p)
		} else {
			assert.NotContains(t, rules, "participant_rtcp", "%+v", tc.p)
		}
	}
}

func TestLevelSteadyRule(t *testing.T) {
	t.Parallel()
	media := func(bound string) types.Step {
		return types.Step{Type: types.StepTypeMedia, From: "UAC", To: "UAS", Media: &types.MediaConfig{
			Assertions: []types.MediaAssertRule{{Participant: "UAC", Properties: map[string]string{"level_steady": bound}}},
		}}
	}
	parts := []types.Participant{{Name: "UAC"}, {Name: "UAS"}}
	rules := func(step types.Step) []string {
		return ruleNames(Validate(&types.TestDefinition{Participants: parts, Steps: []types.Step{step}}))
	}
	assert.NotContains(t, rules(media("0.2dB")), "media_level_steady")
	assert.NotContains(t, rules(media("0.2dB")), "media_assert_property")
	assert.Contains(t, rules(media("flat")), "media_level_steady")
	assert.Contains(t, rules(media("-1")), "media_level_steady")
	assert.Contains(t, rules(media("NaN")), "media_level_steady")

	for _, tc := range []struct {
		name   string
		uac    types.Participant
		who    string
		reject bool
	}{
		{"DUT named", types.Participant{Name: "UAC", Type: types.ParticipantTypeDUT, Target: "127.0.0.1:5060"}, "UAC", true},
		{"DUT under both", types.Participant{Name: "UAC", Type: types.ParticipantTypeDUT, Target: "127.0.0.1:5060"}, "both", false},
		{"Opus named", types.Participant{Name: "UAC", Codec: "opus"}, "UAC", true},
		{"Opus under both", types.Participant{Name: "UAC", Codec: "opus"}, "both", true},
		{"WebRTC on PCMU", types.Participant{Name: "UAC", Media: "webrtc"}, "UAC", false},
	} {
		step := media("0.2dB")
		step.Media.Assertions[0].Participant = tc.who
		got := ruleNames(Validate(&types.TestDefinition{Participants: []types.Participant{tc.uac, {Name: "UAS"}}, Steps: []types.Step{step}}))
		if tc.reject {
			assert.Contains(t, got, "media_level_steady", tc.name)
		} else {
			assert.NotContains(t, got, "media_level_steady", tc.name)
		}
	}

	// A codec placeholder is judged once setup resolves it.
	td := &types.TestDefinition{Participants: []types.Participant{{Name: "UAC", Codec: "opus"}, {Name: "UAS"}}, Steps: []types.Step{media("0.2dB")}}
	assert.Contains(t, ruleNames(checkTrackedResolved(td)), "media_level_steady")
}

func TestFramesInOrderRule(t *testing.T) {
	t.Parallel()
	media := func(who string) types.Step {
		return types.Step{Type: types.StepTypeMedia, From: "UAC", To: "UAS", Media: &types.MediaConfig{
			Assertions: []types.MediaAssertRule{{Participant: who, Checks: []string{"frames_in_order"}}},
		}}
	}
	for _, tc := range []struct {
		name   string
		uac    types.Participant
		who    string
		reject bool
	}{
		{"G.711", types.Participant{Name: "UAC"}, "UAC", false},
		{"G.722", types.Participant{Name: "UAC", Codec: "g722"}, "UAC", false},
		{"DUT named", types.Participant{Name: "UAC", Type: types.ParticipantTypeDUT, Target: "127.0.0.1:5060"}, "UAC", true},
		{"DUT under both", types.Participant{Name: "UAC", Type: types.ParticipantTypeDUT, Target: "127.0.0.1:5060"}, "both", false},
		{"Opus named", types.Participant{Name: "UAC", Codec: "opus"}, "UAC", true},
		{"Opus under both", types.Participant{Name: "UAC", Codec: "opus"}, "both", true},
		{"WebRTC on PCMU", types.Participant{Name: "UAC", Media: "webrtc"}, "UAC", false},
	} {
		got := ruleNames(Validate(&types.TestDefinition{Participants: []types.Participant{tc.uac, {Name: "UAS"}}, Steps: []types.Step{media(tc.who)}}))
		assert.NotContains(t, got, "media_assert_check", tc.name)
		if tc.reject {
			assert.Contains(t, got, "media_frames_in_order", tc.name)
		} else {
			assert.NotContains(t, got, "media_frames_in_order", tc.name)
		}
	}

	bench := &types.TestDefinition{Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}}, Steps: []types.Step{media("UAC")},
		Benchmark: &types.BenchmarkConfig{CPS: 1, Concurrency: 1, Duration: time.Second}}
	assert.Contains(t, ruleNames(Validate(bench)), "media_frames_in_order")

	// A codec placeholder is judged once setup resolves it.
	td := &types.TestDefinition{Participants: []types.Participant{{Name: "UAC", Codec: "opus"}, {Name: "UAS"}}, Steps: []types.Step{media("UAC")}}
	assert.Contains(t, ruleNames(checkTrackedResolved(td)), "media_frames_in_order")
}

func TestOnsetAndPreviewRules(t *testing.T) {
	media := func(bound string, to string) types.Step {
		return types.Step{Type: types.StepTypeMedia, From: "UAC", To: to, Media: &types.MediaConfig{
			Assertions: []types.MediaAssertRule{{Participant: "UAC", Properties: map[string]string{"onset": bound}}},
		}}
	}
	parts := []types.Participant{{Name: "UAC"}, {Name: "UAS"}, {Name: "DUT", Type: types.ParticipantTypeDUT}}
	rules := func(steps ...types.Step) []string {
		return ruleNames(Validate(&types.TestDefinition{Participants: parts, Steps: steps}))
	}
	assert.NotContains(t, rules(media("100ms", "UAS")), "media_onset")
	assert.Contains(t, rules(media("soon", "UAS")), "media_onset")
	assert.Contains(t, rules(media("100ms", "DUT")), "media_onset", "the peer must be controlled")
	bench := &types.TestDefinition{Participants: parts, Steps: []types.Step{media("100ms", "UAS")}, Benchmark: &types.BenchmarkConfig{}}
	assert.Contains(t, ruleNames(Validate(bench)), "media_onset", "a benchmark runs each leg in its own role")
	split := &types.TestDefinition{Participants: parts, Steps: []types.Step{media("100ms", "UAS")}, Local: []string{"UAC"}}
	assert.Contains(t, ruleNames(Validate(split)), "media_onset", "--as runs each leg in its own process")
	both := &types.TestDefinition{Participants: parts, Steps: []types.Step{media("100ms", "UAS")}, Local: []string{"UAC", "UAS"}}
	assert.NotContains(t, ruleNames(Validate(both)), "media_onset", "--as naming every controlled participant is no split")
}

// TestBindConflictAs: a participant that runs elsewhere binds on its own
// host, so its bind conflicts with no local one.
func TestBindConflictAs(t *testing.T) {
	parts := []types.Participant{{Name: "UAC", Bind: "0.0.0.0:5060"}, {Name: "UAS", Bind: "0.0.0.0:5060"}}
	for _, tc := range []struct {
		local []string
		want  bool
	}{
		{nil, true},
		{[]string{"UAC", "UAS"}, true},
		{[]string{"UAC"}, false},
		{[]string{"UAS"}, false},
	} {
		rules := ruleNames(Validate(&types.TestDefinition{Participants: parts, Local: tc.local}))
		if tc.want {
			assert.Contains(t, rules, "bind_conflict", "%v", tc.local)
		} else {
			assert.NotContains(t, rules, "bind_conflict", "%v", tc.local)
		}
	}
}

// TestAsParticipant: --as names controlled participants only.
func TestAsParticipant(t *testing.T) {
	parts := []types.Participant{{Name: "UAC"}, {Name: "DUT", Type: types.ParticipantTypeDUT}}
	for _, tc := range []struct {
		local []string
		want  bool
	}{
		{[]string{"UAC"}, false},
		{[]string{"DUT"}, true},
		{[]string{"UAS"}, true},
	} {
		rules := ruleNames(Validate(&types.TestDefinition{Participants: parts, Local: tc.local}))
		if tc.want {
			assert.Contains(t, rules, "as_participant", "%v", tc.local)
		} else {
			assert.NotContains(t, rules, "as_participant", "%v", tc.local)
		}
	}
}

// TestBenchmarkDelayedOffer: a benchmark tells a sampled call by its initial
// INVITE's offer, so that INVITE cannot withhold it; a re-INVITE may.
func TestBenchmarkDelayedOffer(t *testing.T) {
	invite := func(mode string) types.Step {
		return types.Step{Type: types.StepTypeSend, Method: "INVITE", From: "UAC", To: "UAS", SDP: &types.SDPConfig{Mode: mode}}
	}
	rules := func(steps ...types.Step) []string {
		td := benchmarkTD(&types.BenchmarkConfig{CPS: 1, Concurrency: 1, Calls: 1})
		td.Participants = append(td.Participants, controlled("UAC", "UAS")...)
		td.Steps = steps
		return ruleNames(Validate(td))
	}
	assert.Contains(t, rules(invite(types.SDPModeDelayed)), "sdp_delayed_benchmark")
	assert.NotContains(t, rules(invite(types.SDPModeEarly)), "sdp_delayed_benchmark")
	assert.NotContains(t, rules(invite(types.SDPModeEarly), invite(types.SDPModeDelayed)), "sdp_delayed_benchmark")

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
		rules := ruleNames(Validate(td))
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
	rules := ruleNames(Validate(&types.TestDefinition{Participants: parts, Steps: []types.Step{unscoped}}))
	assert.Contains(t, rules, "media_rtp_continuous", "an unscoped property resolves to every controlled participant, the webrtc one too")
	for _, tt := range tests {
		td := &types.TestDefinition{Participants: parts, Steps: []types.Step{step(tt.ma)}}
		if tt.bench {
			td.Benchmark = &types.BenchmarkConfig{}
		}
		rules := ruleNames(Validate(td))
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
			rules := ruleNames(Validate(td))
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
	rules := ruleNames(Validate(two))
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
		rules := ruleNames(Participants(td))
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
			rules := ruleNames(Validate(td))
			assert.Equal(t, tt.want, slices.Contains(rules, "session_refresh"), "rules: %v", rules)
		})
	}
}

func TestCheckActions(t *testing.T) {
	step := func(a ...types.ActionCall) types.Step {
		return types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Actions: a}
	}
	for _, tc := range []struct {
		name  string
		step  types.Step
		bench bool
		want  string
	}{
		{"name and JSON", step(types.ActionCall{Name: "flip", Params: `{"a":1}`}), false, ""},
		{"no params", step(types.ActionCall{Name: "flip"}), false, ""},
		{"no name", step(types.ActionCall{}), false, "action_name"},
		{"params not JSON", step(types.ActionCall{Name: "flip", Params: "{a:1"}), false, "action_params"},
		{"benchmark", step(types.ActionCall{Name: "flip"}), true, "action_benchmark"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			td := &types.TestDefinition{Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}}, Steps: []types.Step{tc.step}}
			if tc.bench {
				td.Benchmark = &types.BenchmarkConfig{}
			}
			errs := checkActions(td)
			if tc.want == "" {
				assert.Empty(t, errs)
				return
			}
			assert.Contains(t, ruleNames(errs), tc.want)
		})
	}
}

func TestCheckWaits(t *testing.T) {
	t.Parallel()

	step := func(wait string) types.Step {
		return types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Wait: wait}
	}
	for _, tc := range []struct {
		name    string
		steps   []types.Step
		timeout time.Duration
		bench   bool
		want    string
	}{
		{"a duration", []types.Step{step("500ms")}, 0, false, ""},
		{"none", []types.Step{step("")}, 0, false, ""},
		{"not a duration", []types.Step{step("10")}, 0, false, "wait_duration"},
		{"zero", []types.Step{step("0s")}, 0, false, "wait_duration"},
		{"negative", []types.Step{step("-1s")}, 0, false, "wait_duration"},
		{"benchmark", []types.Step{step("1s")}, 0, true, "wait_benchmark"},
		{"past the default timeout", []types.Step{step("30s")}, 0, false, "wait_timeout"},
		{"together past the timeout", []types.Step{step("6s"), step("5s")}, 10 * time.Second, false, "wait_timeout"},
		{"inside the timeout", []types.Step{step("10m")}, 11 * time.Minute, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			td := &types.TestDefinition{Timeout: tc.timeout, Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}}, Steps: tc.steps}
			if tc.bench {
				td.Benchmark = &types.BenchmarkConfig{}
			}
			errs := checkWaits(td)
			if tc.want == "" {
				assert.Empty(t, errs)
				return
			}
			assert.Equal(t, []string{tc.want}, ruleNames(errs))
		})
	}
}

// TestRTPAbsentRules: rtp_absent is a check on controlled legs, not
// media=webrtc and not in a benchmark.
func TestRTPAbsentRules(t *testing.T) {
	parts := []types.Participant{{Name: "UAC"}, {Name: "WEB", Media: "webrtc"}, {Name: "DUT", Type: types.ParticipantTypeDUT}}
	check := func(who string) types.MediaAssertRule {
		return types.MediaAssertRule{Participant: who, Checks: []string{"rtp_absent"}}
	}
	for _, tt := range []struct {
		name  string
		ma    types.MediaAssertRule
		bench bool
		want  string
	}{
		{"check", check("UAC"), false, ""},
		{"on the DUT", check("DUT"), false, "media_rtp_absent"},
		{"on media=webrtc", check("WEB"), false, "media_rtp_absent"},
		{"in a benchmark", check("UAC"), true, "media_rtp_absent"},
		{"as a property", types.MediaAssertRule{Participant: "UAC", Properties: map[string]string{"rtp_absent": "1s"}}, false, "media_assert_property"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			step := types.Step{Type: types.StepTypeMedia, From: "UAC", To: "DUT", Media: &types.MediaConfig{Assertions: []types.MediaAssertRule{tt.ma}}}
			td := &types.TestDefinition{Participants: parts, Steps: []types.Step{step}}
			if tt.bench {
				td.Benchmark = &types.BenchmarkConfig{}
			}
			rules := ruleNames(Validate(td))
			if tt.want == "" {
				assert.Empty(t, rules)
				return
			}
			assert.Contains(t, rules, tt.want)
		})
	}
}

// TestRTPMaxGapRules: rtp_max_gap takes a positive bound, on controlled
// legs, not media=webrtc and not in a benchmark; it is a property only.
func TestRTPMaxGapRules(t *testing.T) {
	parts := []types.Participant{{Name: "UAC"}, {Name: "WEB", Media: "webrtc"}, {Name: "DUT", Type: types.ParticipantTypeDUT}}
	prop := func(who, bound string) types.MediaAssertRule {
		return types.MediaAssertRule{Participant: who, Properties: map[string]string{"rtp_max_gap": bound}}
	}
	for _, tt := range []struct {
		name  string
		ma    types.MediaAssertRule
		bench bool
		want  string
	}{
		{"bound", prop("UAC", "100ms"), false, ""},
		{"zero bound", prop("UAC", "0s"), false, "media_rtp_max_gap"},
		{"bad bound", prop("UAC", "soon"), false, "media_rtp_max_gap"},
		{"on the DUT", prop("DUT", "100ms"), false, "media_rtp_max_gap"},
		{"on media=webrtc", prop("WEB", "100ms"), false, "media_rtp_max_gap"},
		{"in a benchmark", prop("UAC", "100ms"), true, "media_rtp_max_gap"},
		{"as a check", types.MediaAssertRule{Participant: "UAC", Checks: []string{"rtp_max_gap"}}, false, "media_assert_check"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			step := types.Step{Type: types.StepTypeMedia, From: "UAC", To: "DUT", Media: &types.MediaConfig{Assertions: []types.MediaAssertRule{tt.ma}}}
			td := &types.TestDefinition{Participants: parts, Steps: []types.Step{step}}
			if tt.bench {
				td.Benchmark = &types.BenchmarkConfig{}
			}
			rules := ruleNames(Validate(td))
			if tt.want == "" {
				assert.NotContains(t, rules, "media_rtp_max_gap")
				return
			}
			assert.Contains(t, rules, tt.want)
		})
	}
}

func TestCheckICE(t *testing.T) {
	ice := types.Participant{Name: "UAC", Bind: "127.0.0.1:15060", ICE: true, RTCPMux: true}
	for _, tt := range []struct {
		name  string
		p     types.Participant
		step  types.Step
		bench bool
		want  string
	}{
		{"plain with rtcp_mux", ice, types.Step{}, false, ""},
		{"no rtcp_mux", types.Participant{Name: "UAC", ICE: true}, types.Step{}, false, "ice_rtcp_mux"},
		{"with webrtc", types.Participant{Name: "UAC", ICE: true, RTCPMux: true, Media: "webrtc"}, types.Step{}, false, "ice_webrtc"},
		{"with srtp", types.Participant{Name: "UAC", ICE: true, RTCPMux: true, SRTP: "sdes"}, types.Step{}, false, "ice_srtp"},
		{"in a benchmark", ice, types.Step{}, true, "ice_benchmark"},
		{"delayed offer", ice, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, SDP: &types.SDPConfig{Mode: types.SDPModeDelayed}}, false, ""},
		{"ACK delayed", ice, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend, SDP: &types.SDPConfig{Mode: types.SDPModeDelayed}}, false, "ice_sdp_mode"},
		{"ACK without its answer", ice, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend, SDP: &types.SDPConfig{Mode: types.SDPModeNone}}, false, "ice_sdp_mode"},
		{"srtp placeholder", types.Participant{Name: "UAC", ICE: true, RTCPMux: true, SRTP: "{media_security}"}, types.Step{}, false, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			td := &types.TestDefinition{Participants: []types.Participant{tt.p, {Name: "UAS"}}}
			if tt.step.From != "" {
				td.Steps = []types.Step{tt.step}
			}
			if tt.bench {
				td.Benchmark = &types.BenchmarkConfig{}
			}
			errs := checkICE(td, tt.p)
			if tt.want == "" {
				assert.Empty(t, errs)
				return
			}
			assert.Contains(t, ruleNames(errs), tt.want)
		})
	}
}

// TestSendCNBenchmark: per-participant send_cn stays out of a benchmark.
func TestSendCNBenchmark(t *testing.T) {
	p := types.Participant{Name: "UAS", Bind: "127.0.0.1:15062", CN: true, SendCN: true}
	td := &types.TestDefinition{Participants: []types.Participant{p}}
	assert.NotContains(t, ruleNames(Participants(td)), "send_cn_benchmark")
	td.Benchmark = &types.BenchmarkConfig{}
	assert.Contains(t, ruleNames(Participants(td)), "send_cn_benchmark")
}

func TestMediaPlayGap(t *testing.T) {
	for _, tc := range []struct {
		gap  string
		fail bool
	}{
		{"", false},
		{"0s", false},
		{"250ms", false},
		{"-1s", true},
		{"soon", true},
	} {
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Bind: "127.0.0.1:15060"}, {Name: "UAS", Bind: "127.0.0.1:15062"}},
			Steps: []types.Step{
				{From: "UAC", To: "UAS", Method: "INVITE"},
				{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{Direction: types.MediaDirectionSendRecv, PlayGap: tc.gap}},
			},
		}
		assert.Equal(t, tc.fail, slices.Contains(ruleNames(Validate(td)), "media_play_gap"), "playGap %q", tc.gap)
	}
}

func TestMediaPlayBurst(t *testing.T) {
	for _, tc := range []struct {
		name  string
		media types.MediaConfig
		fail  bool
	}{
		{"unset", types.MediaConfig{}, false},
		{"three on gapped plays", types.MediaConfig{PlayBurst: "3", PlayCount: 4, PlayFile: "audio/tone-440.wav"}, false},
		{"explicit gap", types.MediaConfig{PlayBurst: "3", PlayCount: 4, PlayGap: "250ms", PlayFile: "audio/tone-440.wav"}, false},
		{"zero on one play", types.MediaConfig{PlayBurst: "0"}, false},
		{"negative", types.MediaConfig{PlayBurst: "-1", PlayCount: 4, PlayFile: "audio/tone-440.wav"}, true},
		{"not a number", types.MediaConfig{PlayBurst: "some", PlayCount: 4, PlayFile: "audio/tone-440.wav"}, true},
		{"one play", types.MediaConfig{PlayBurst: "3", PlayCount: 1, PlayFile: "audio/tone-440.wav"}, true},
		{"no playCount", types.MediaConfig{PlayBurst: "3", PlayFile: "audio/tone-440.wav"}, true},
		{"back to back", types.MediaConfig{PlayBurst: "3", PlayCount: 4, PlayGap: "0s", PlayFile: "audio/tone-440.wav"}, true},
		{"wav file", types.MediaConfig{PlayBurst: "3", PlayCount: 4, PlayFiles: map[string]string{"UAC": "audio/tone-440.wav"}}, false},
		{"nothing played", types.MediaConfig{PlayBurst: "3", PlayCount: 4}, true},
		{"opus file", types.MediaConfig{PlayBurst: "3", PlayCount: 4, PlayFile: "audio/tone-1khz.opus"}, true},
		{"opus on one side", types.MediaConfig{PlayBurst: "3", PlayCount: 4, PlayFiles: map[string]string{"UAC": "audio/tone-440.wav", "UAS": "audio/TONE.OPUS"}}, true},
		{"zero on opus", types.MediaConfig{PlayBurst: "0", PlayFile: "audio/tone-1khz.opus"}, false},
	} {
		mc := tc.media
		mc.Direction = types.MediaDirectionSendRecv
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Bind: "127.0.0.1:15060"}, {Name: "UAS", Bind: "127.0.0.1:15062"}},
			Steps: []types.Step{
				{From: "UAC", To: "UAS", Method: "INVITE"},
				{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &mc},
			},
		}
		assert.Equal(t, tc.fail, slices.Contains(ruleNames(Validate(td)), "media_play_burst"), tc.name)
	}
}

func TestMediaVerify(t *testing.T) {
	for _, tc := range []struct {
		verify types.MediaVerify
		fail   bool
	}{
		{"", false},
		{types.MediaVerifyNone, false},
		{types.MediaVerifyUAC, false},
		{types.MediaVerifyUAS, false},
		{types.MediaVerifyBoth, false},
		{"boht", true},
		{"UAC", true},
		{"all", true},
	} {
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Bind: "127.0.0.1:15060"}, {Name: "UAS", Bind: "127.0.0.1:15062"}},
			Steps: []types.Step{
				{From: "UAC", To: "UAS", Method: "INVITE"},
				{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{Direction: types.MediaDirectionSendRecv, Verify: tc.verify}},
			},
		}
		assert.Equal(t, tc.fail, slices.Contains(ruleNames(Validate(td)), "media_verify"), "verify %q", tc.verify)
	}
}

// TestMediaVerifySides: a verify must compare something on every side it
// records, and an @media.expect must name one of them.
func TestMediaVerifySides(t *testing.T) {
	const wav = "audio/reference.wav"
	uac, uas := types.Participant{Name: "UAC", Bind: "127.0.0.1:15060"}, types.Participant{Name: "UAS", Bind: "127.0.0.1:15062"}
	dut := types.Participant{Name: "DUT", Type: types.ParticipantTypeDUT, Target: "127.0.0.1:5060"}
	opus := uac
	opus.Codec = "opus"
	for _, tc := range []struct {
		name     string
		ps       []types.Participant
		from, to string
		mc       types.MediaConfig
		want     string // the rule reported, "" for none
	}{
		{"peer plays", []types.Participant{uac, uas}, "UAC", "UAS", types.MediaConfig{Verify: types.MediaVerifyBoth, PlayFiles: map[string]string{"UAC": wav, "UAS": wav}}, ""},
		{"single play to the primary side", []types.Participant{uac, uas}, "UAC", "UAS", types.MediaConfig{Verify: types.MediaVerifyUAS, PlayFile: wav}, ""},
		{"single play, both sides", []types.Participant{uac, uas}, "UAC", "UAS", types.MediaConfig{Verify: types.MediaVerifyBoth, PlayFile: wav}, "media_verify_reference"},
		{"a DUT's prompt", []types.Participant{uac, dut}, "UAC", "", types.MediaConfig{Verify: types.MediaVerifyUAC, PlayFiles: map[string]string{"UAC": wav}}, "media_verify_reference"},
		{"a DUT's prompt, expected", []types.Participant{uac, dut}, "UAC", "", types.MediaConfig{Verify: types.MediaVerifyUAC, ExpectFiles: map[string]string{"UAC": wav}}, ""},
		{"only a DUT side", []types.Participant{uac, dut}, "UAC", "DUT", types.MediaConfig{Verify: types.MediaVerifyUAS, PlayFiles: map[string]string{"UAC": wav}}, "media_verify_side"},
		{"an Opus side", []types.Participant{opus, uas}, "UAC", "UAS", types.MediaConfig{Verify: types.MediaVerifyBoth, PlayFiles: map[string]string{"UAC": wav, "UAS": wav}}, "media_verify_opus"},
		{"the G.711 side of an Opus call", []types.Participant{opus, uas}, "UAC", "UAS", types.MediaConfig{Verify: types.MediaVerifyUAS, PlayFiles: map[string]string{"UAC": wav}}, ""},
		{"expect on a side not recorded", []types.Participant{uac, uas}, "UAC", "UAS", types.MediaConfig{Verify: types.MediaVerifyUAS, PlayFiles: map[string]string{"UAC": wav}, ExpectFiles: map[string]string{"UAC": wav}}, "media_expect"},
		{"expect without a file", []types.Participant{uac, dut}, "UAC", "", types.MediaConfig{Verify: types.MediaVerifyUAC, PlayFiles: map[string]string{"UAC": wav}, ExpectFiles: map[string]string{"UAC": ""}}, "media_expect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mc := tc.mc
			mc.Direction = types.MediaDirectionSendRecv
			td := &types.TestDefinition{
				Participants: tc.ps,
				Steps: []types.Step{
					{From: "UAC", To: tc.ps[1].Name, Method: "INVITE"},
					{From: tc.from, To: tc.to, Type: types.StepTypeMedia, Media: &mc},
				},
			}
			var got []string
			for _, r := range ruleNames(Validate(td)) {
				if strings.HasPrefix(r, "media_verify_") || r == "media_expect" {
					got = append(got, r)
				}
			}
			if tc.want == "" {
				assert.Empty(t, got)
				return
			}
			assert.Contains(t, got, tc.want)
		})
	}
}

// TestMediaVerifyOpusResolved: a {var} codec is checked once setup resolves
// it to opus.
func TestMediaVerifyOpusResolved(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{{Name: "UAC", Bind: "127.0.0.1:15060", Codec: "{codec}"}, {Name: "UAS", Bind: "127.0.0.1:15062"}},
		Steps: []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE"},
			{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{
				Direction: types.MediaDirectionSendRecv, Verify: types.MediaVerifyUAC, PlayFiles: map[string]string{"UAS": "audio/reference.wav"},
			}},
		},
	}
	assert.NotContains(t, ruleNames(Validate(td)), "media_verify_opus", "unresolved")
	td.Participants[0].Codec = "opus"
	assert.Contains(t, ruleNames(Participants(td)), "media_verify_opus", "resolved")
}

func TestMediaVerifyMin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		min    string
		verify types.MediaVerify
		fail   bool
	}{
		{"unset", "", "", false},
		{"in range", "0.95", types.MediaVerifyUAS, false},
		{"one", "1", types.MediaVerifyBoth, false},
		{"zero", "0", types.MediaVerifyUAS, true},
		{"above one", "1.01", types.MediaVerifyUAS, true},
		{"negative", "-0.5", types.MediaVerifyUAS, true},
		{"not a number", "high", types.MediaVerifyUAS, true},
		{"NaN", "NaN", types.MediaVerifyUAS, true},
		{"without verify", "0.9", "", true},
		{"verify none", "0.9", types.MediaVerifyNone, true},
	} {
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Bind: "127.0.0.1:15060"}, {Name: "UAS", Bind: "127.0.0.1:15062"}},
			Steps: []types.Step{
				{From: "UAC", To: "UAS", Method: "INVITE"},
				{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{Direction: types.MediaDirectionSendRecv, Verify: tc.verify, VerifyMin: tc.min}},
			},
		}
		assert.Equal(t, tc.fail, slices.Contains(ruleNames(Validate(td)), "media_verify_min"), tc.name)
	}
}

func TestAssertRefreshes(t *testing.T) {
	rule := func(op types.AssertOp, v string) []types.AssertRule {
		return []types.AssertRule{{Domain: types.AssertRefreshes, Subject: "refreshes", Operator: op, Value: v}}
	}
	td := func(mode string, rules []types.AssertRule) *types.TestDefinition {
		return &types.TestDefinition{SessionRefresh: mode, Refreshes: rules}
	}
	checkRules(t, []ruleCase{
		{"count with answer", td("answer", rule(types.AssertCount, "2")), nil, []string{"assert_refreshes"}},
		{"without @session.refresh", td("", rule(types.AssertCount, "2")), []string{"assert_refreshes"}, nil},
		{"bad value", td("answer", rule(types.AssertRange, "two")), []string{"assert_refreshes"}, nil},
		{"unsupported operator", td("answer", rule(types.AssertEquals, "2")), []string{"assert_refreshes"}, nil},
		{"a {var} bound waits for setup", td("answer", rule(types.AssertCount, "{expected}")), nil, []string{"assert_refreshes"}},
		{"a {var} bound on an unsupported operator", td("answer", rule(types.AssertEquals, "{expected}")), []string{"assert_refreshes"}, nil},
	})
}

// TestAsSplitRules: a participant running elsewhere needs an address, and an
// @assert.every in a split needs at=.
func TestAsSplitRules(t *testing.T) {
	every := []types.EveryAssertion{{Filter: []string{"INVITE"}}}
	for _, tc := range []struct {
		name  string
		td    types.TestDefinition
		rule  string
		wants bool
	}{
		{"remote with no address", types.TestDefinition{Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}}, Local: []string{"UAC"}}, "as_remote_address", true},
		{"remote with a target", types.TestDefinition{Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS", Target: "{uas}:5060"}}, Local: []string{"UAC"}}, "as_remote_address", false},
		{"no split, no address needed", types.TestDefinition{Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}}}, "as_remote_address", false},
		{"every without at= in a split", types.TestDefinition{Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS", Bind: "127.0.0.1:5062"}}, Local: []string{"UAC"}, Every: every}, "as_every_at", true},
		{"every without at=, no split", types.TestDefinition{Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS"}}, Every: every}, "as_every_at", false},
		{"refreshes in a split", types.TestDefinition{Participants: []types.Participant{{Name: "UAC"}, {Name: "UAS", Bind: "127.0.0.1:5062"}}, Local: []string{"UAC"}, Refreshes: []types.AssertRule{{}}}, "as_refreshes", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := ruleNames(Validate(&tc.td))
			if tc.rule == "as_remote_address" {
				assert.Equal(t, slices.Contains(rules, tc.rule), slices.Contains(ruleNames(Participants(&tc.td)), tc.rule),
					"Participants reruns the address check after variables resolve")
			}
			if tc.wants {
				assert.Contains(t, rules, tc.rule)
			} else {
				assert.NotContains(t, rules, tc.rule)
			}
		})
	}
}

func TestParticipantClockSkew(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		p    types.Participant
		fail bool
	}{
		{"unset", types.Participant{Name: "UAS", Bind: "127.0.0.1:15062"}, false},
		{"slow", types.Participant{Name: "UAS", Bind: "127.0.0.1:15062", ClockSkew: "-2500ppm"}, false},
		{"fast", types.Participant{Name: "UAS", Bind: "127.0.0.1:15062", ClockSkew: "100ppm"}, false},
		{"no unit", types.Participant{Name: "UAS", Bind: "127.0.0.1:15062", ClockSkew: "-2500"}, true},
		{"beyond 5%", types.Participant{Name: "UAS", Bind: "127.0.0.1:15062", ClockSkew: "60000ppm"}, true},
		{"placeholder", types.Participant{Name: "UAS", Bind: "127.0.0.1:15062", ClockSkew: "{skew}"}, false},
		{"passthrough", types.Participant{Name: "UAS", Type: types.ParticipantTypeDUT, Target: "127.0.0.1:5060", ClockSkew: "-1000ppm"}, true},
	} {
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Bind: "127.0.0.1:15060"}, tc.p},
			Steps:        []types.Step{{From: "UAC", To: "UAS", Method: "INVITE"}},
		}
		assert.Equal(t, tc.fail, slices.Contains(ruleNames(Validate(td)), "participant_clock_skew"), tc.name)
	}
}

func TestMediaPlayLate(t *testing.T) {
	for _, tc := range []struct {
		name  string
		media types.MediaConfig
		fail  bool
	}{
		{"unset", types.MediaConfig{}, false},
		{"every 25th", types.MediaConfig{PlayLate: "25", PlayFile: "audio/tone-440.wav"}, false},
		{"on gapped plays", types.MediaConfig{PlayLate: "10", PlayCount: 4, PlayGap: "500ms", PlayFile: "audio/tone-440.wav"}, false},
		{"zero, nothing played", types.MediaConfig{PlayLate: "0"}, false},
		{"one", types.MediaConfig{PlayLate: "1", PlayFile: "audio/tone-440.wav"}, true},
		{"negative", types.MediaConfig{PlayLate: "-2", PlayFile: "audio/tone-440.wav"}, true},
		{"not a number", types.MediaConfig{PlayLate: "often", PlayFile: "audio/tone-440.wav"}, true},
		{"nothing played", types.MediaConfig{PlayLate: "25"}, true},
		{"wav on one side", types.MediaConfig{PlayLate: "25", PlayFiles: map[string]string{"UAC": "audio/tone-440.wav"}}, false},
		{"opus file", types.MediaConfig{PlayLate: "25", PlayFile: "audio/tone-1khz.opus"}, true},
	} {
		mc := tc.media
		mc.Direction = types.MediaDirectionSendRecv
		td := &types.TestDefinition{
			Participants: []types.Participant{{Name: "UAC", Bind: "127.0.0.1:15060"}, {Name: "UAS", Bind: "127.0.0.1:15062"}},
			Steps: []types.Step{
				{From: "UAC", To: "UAS", Method: "INVITE"},
				{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &mc},
			},
		}
		assert.Equal(t, tc.fail, slices.Contains(ruleNames(Validate(td)), "media_play_late"), tc.name)
	}
}

// TestCheckOptions: @options.answer takes a final code or none for a
// controlled participant, not on a benchmark's step; @assert.options needs
// it, a controlled name and a count, and no benchmark.
func TestCheckOptions(t *testing.T) {
	t.Parallel()

	answer := func(name, value string) []types.OptionsAnswer {
		return []types.OptionsAnswer{{Participant: name, Value: value}}
	}
	count := func(name, op, value string) []types.AssertRule {
		return []types.AssertRule{{Domain: types.AssertOptions, Subject: name, Operator: types.AssertOp(op), Value: value}}
	}
	for _, tc := range []struct {
		name  string
		td    types.TestDefinition
		bench bool
		want  []string
	}{
		{"a code", types.TestDefinition{OptionsAnswer: answer("", "503")}, false, nil},
		{"none for one", types.TestDefinition{OptionsAnswer: answer("UAS", "none")}, false, nil},
		{"provisional", types.TestDefinition{OptionsAnswer: answer("", "180")}, false, []string{"options_answer_value"}},
		{"empty", types.TestDefinition{OptionsAnswer: answer("", "")}, false, []string{"options_answer_value"}},
		{"unknown participant", types.TestDefinition{OptionsAnswer: answer("WXC", "200")}, false, []string{"options_answer_participant"}},
		{"uncontrolled participant", types.TestDefinition{OptionsAnswer: answer("DUT", "200")}, false, []string{"options_answer_participant"}},
		{"on a step", types.TestDefinition{Steps: []types.Step{{OptionsAnswer: answer("UAS", "none")}}}, false, nil},
		{"on a benchmark step", types.TestDefinition{Steps: []types.Step{{OptionsAnswer: answer("UAS", "none")}}}, true, []string{"options_answer_benchmark"}},
		{"in a benchmark", types.TestDefinition{OptionsAnswer: answer("", "200")}, true, nil},
		{"counted", types.TestDefinition{OptionsAnswer: answer("", "200"), Options: count("UAS", "range", ">=3")}, false, nil},
		{"counted by a step's", types.TestDefinition{Steps: []types.Step{{OptionsAnswer: answer("", "200")}}, Options: count("", "count", "2")}, false, nil},
		{"counted without answering", types.TestDefinition{Options: count("", "count", "2")}, false, []string{"assert_options"}},
		{"counted for a passthrough", types.TestDefinition{OptionsAnswer: answer("", "200"), Options: count("DUT", "count", "2")}, false, []string{"assert_options"}},
		{"a bad count", types.TestDefinition{OptionsAnswer: answer("", "200"), Options: count("", "equals", "2")}, false, []string{"assert_options"}},
		{"counted in a benchmark", types.TestDefinition{OptionsAnswer: answer("", "200"), Options: count("", "count", "2")}, true, []string{"assert_options"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			td := tc.td
			td.Participants = []types.Participant{{Name: "UAC"}, {Name: "UAS"}, {Name: "DUT", Type: types.ParticipantTypeDUT}}
			if tc.bench {
				td.Benchmark = &types.BenchmarkConfig{}
			}
			if got := ruleNames(checkOptions(&td, participantsOf(&td))); len(tc.want) == 0 {
				assert.Empty(t, got)
			} else {
				assert.Equal(t, tc.want, got)
			}
		})
	}
}
