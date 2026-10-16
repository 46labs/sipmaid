// Package validate performs pre-run validation of a TestDefinition.
// It catches structural errors before any SIP traffic is sent.
package validate

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/generate"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
)

// Error describes a single validation failure.
type Error struct {
	Line    int
	Rule    string
	Message string
}

func (e Error) String() string {
	if e.Line > 0 {
		return fmt.Sprintf("line %d [%s]: %s", e.Line, e.Rule, e.Message)
	}
	return fmt.Sprintf("[%s]: %s", e.Rule, e.Message)
}

var dialogNameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// variableRef matches a {name} the run substitutes, which validate cannot
// see through; a regex quantifier such as {10} starts with a digit.
var variableRef = regexp.MustCompile(`\{[A-Za-z_][^{}]*\}`)

// dialogRefRE matches template variables like {dialog.NAME.field}.
var dialogRefRE = regexp.MustCompile(`\{dialog\.([^.}]+)\.[^}]+\}`)

// validMediaProperties is the set of known property keys for @assert.media.
var validMediaProperties = map[string]bool{
	"srtp": true, "crypto": true, "rtp": true, "codec": true, "ice": true, "dtmf": true, "rtp_codec": true, "onset": true,
	"rtp_continuous": true,
}

// validMediaChecks is the set of known check names for @assert.media.
var validMediaChecks = map[string]bool{
	"ssrc_stable": true, "ssrc_nonzero": true, "bidirectional": true,
	"no_clipping": true, "cn_present": true, "rtcp_present": true,
	"rtp_continuous": true, "ssrc_constant": true,
	"rtcp_generated": true, "rtcp_passthrough": true, "rtcp_terminated": true,
	"rtcp_absent":     true,
	"rtcp_sr_present": true, "rtcp_rr_present": true,
	"rtcp_pli_present": true, "rtcp_fir_present": true, "rtcp_nack_present": true,
	"dtmf_telephone_event": true,
	"cn_generated":         true,
	"rtcp_mux_negotiated":  true,
	"rtcp_mux":             true,
	"srtp_secure":          true,
	"srtcp_present":        true,
}

// Validate checks a TestDefinition for correctness before execution.
// It returns all validation errors found; an empty slice means the definition is valid.
func Validate(td *types.TestDefinition) []Error {
	var errs []Error

	participantSet := buildParticipantSet(td)
	transportByName := buildTransportMap(td)

	for _, u := range td.Unplaced {
		errs = append(errs, Error{Rule: "assert_unplaced", Message: u})
	}

	errs = append(errs, checkPassthrough(td)...)
	errs = append(errs, checkMediaNeeds(td)...)
	errs = append(errs, checkSRTPRekey(td)...)
	errs = append(errs, checkEvery(td)...)
	errs = append(errs, checkTransports(td)...)
	errs = append(errs, checkMediaDTMF(td, participantSet)...)
	errs = append(errs, checkBindConflicts(td)...)
	errs = append(errs, checkAdvertiseAddrs(td)...)
	errs = append(errs, checkPatterns(td)...)
	errs = append(errs, checkBenchmark(td)...)
	errs = append(errs, checkSetupParams(td)...)
	switch {
	case td.SessionRefresh != "" && td.SessionRefresh != "answer":
		errs = append(errs, Error{Rule: "session_refresh", Message: fmt.Sprintf("@session.refresh %q: the only mode is answer", td.SessionRefresh)})
	case td.SessionRefresh != "" && td.Benchmark != nil:
		errs = append(errs, Error{Rule: "session_refresh", Message: "@session.refresh is not supported in a benchmark"})
	}
	errs = append(errs, checkSteps(td, participantSet, transportByName)...)

	return errs
}

// buildParticipantSet returns a set of declared participant names.
func buildParticipantSet(td *types.TestDefinition) map[string]bool {
	m := make(map[string]bool, len(td.Participants))
	for _, p := range td.Participants {
		m[p.Name] = true
	}
	return m
}

// isTLSTransport reports whether a transport name carries TLS state the
// @assert.tls rules can read: tls, or wss (SIP over secure WebSocket).
func isTLSTransport(transport string) bool {
	return transport == types.TransportTLS || transport == types.TransportWSS
}

// Participants re-runs the participant attribute checks after setup
// variables resolved. Validate skips placeholders; one still present here
// has no setup variable.
func Participants(td *types.TestDefinition) []Error {
	errs := append(checkTransports(td), checkMediaNeeds(td)...)
	errs = append(errs, checkSRTPRekey(td)...)
	errs = append(errs, checkTrackedWebRTC(td)...)
	for i := range td.Participants {
		p := &td.Participants[i]
		for _, s := range p.Settings() {
			if types.WellFormedPlaceholder(*s.Value) {
				errs = append(errs, Error{
					Rule:    "unresolved_placeholder",
					Message: fmt.Sprintf("participant %q: %s=%s has no setup variable", p.Name, s.Name, *s.Value),
				})
			}
		}
	}
	return errs
}

// checkTransports rejects an unknown transport, and `origin=` on anything
// but wss: sipgo's plain ws dial drops the header once the client binds a
// local address, which it always does, so the attribute would be silent.
// A placeholder transport is skipped: validation runs before setup resolves
// it, as for the advertise checks.
func checkTransports(td *types.TestDefinition) []Error {
	var errs []Error
	for _, p := range td.Participants {
		if types.WellFormedPlaceholder(p.Transport) {
			continue
		}
		transport := strings.ToLower(p.Transport)
		switch transport {
		case "", types.TransportUDP, types.TransportTCP, types.TransportTLS, types.TransportWS, types.TransportWSS:
		default:
			errs = append(errs, Error{
				Rule:    "transport_unknown",
				Message: fmt.Sprintf("participant %q: unknown transport %q (udp, tcp, tls, ws, wss)", p.Name, p.Transport),
			})
		}
		if p.Origin != "" && transport != types.TransportWSS {
			errs = append(errs, Error{
				Rule:    "origin_requires_wss",
				Message: fmt.Sprintf("participant %q: origin= needs transport=wss, got %q", p.Name, p.Transport),
			})
		}
		// Placeholders resolve after validation; Participants rechecks them.
		switch strings.ToLower(p.Codec) {
		case "", "pcmu", "pcma", "opus":
		default:
			if types.WellFormedPlaceholder(p.Codec) {
				break
			}
			errs = append(errs, Error{
				Rule:    "codec_unknown",
				Message: fmt.Sprintf("participant %q: unknown codec %q (pcmu, pcma, opus)", p.Name, p.Codec),
			})
		}
		switch media := strings.ToLower(p.Media); media {
		case "":
		case "webrtc":
			if p.SRTP != "" {
				errs = append(errs, Error{
					Rule:    "media_webrtc_srtp",
					Message: fmt.Sprintf("participant %q: media=webrtc keys SRTP through DTLS; drop srtp=%s", p.Name, p.SRTP),
				})
			}
			if td.Benchmark != nil {
				errs = append(errs, Error{
					Rule:    "media_webrtc_benchmark",
					Message: fmt.Sprintf("participant %q: media=webrtc is not supported in benchmark runs", p.Name),
				})
			}
		default:
			if types.WellFormedPlaceholder(media) {
				break
			}
			errs = append(errs, Error{
				Rule:    "media_unknown",
				Message: fmt.Sprintf("participant %q: unknown media %q (webrtc)", p.Name, p.Media),
			})
		}
		switch {
		case types.WellFormedPlaceholder(p.RTCP), p.RTCP == "":
		case !strings.EqualFold(p.RTCP, "off"):
			errs = append(errs, Error{Rule: "participant_rtcp", Message: fmt.Sprintf("participant %q: unknown rtcp %q (off)", p.Name, p.RTCP)})
		case p.RTCPMux || strings.EqualFold(p.Media, "webrtc"):
			errs = append(errs, Error{Rule: "participant_rtcp", Message: fmt.Sprintf("participant %q: rtcp=off sends no RTCP; it cannot be multiplexed (rtcp_mux, media=webrtc)", p.Name)})
		}
		if sendCN := p.SendCN || td.MediaDefaults != nil && td.MediaDefaults.SendCN; sendCN && p.IsControlled() && !p.CN {
			errs = append(errs, Error{
				Rule:    "send_cn_requires_cn",
				Message: fmt.Sprintf("participant %q: @media.send_cn sends CN only when negotiated; add cn=true", p.Name),
			})
		}
		if p.RTCPMux && strings.EqualFold(p.Media, "webrtc") {
			errs = append(errs, Error{
				Rule:    "rtcp_mux_webrtc",
				Message: fmt.Sprintf("participant %q: media=webrtc multiplexes RTCP already; drop rtcp_mux", p.Name),
			})
		}
		switch video := strings.ToLower(p.Video); video {
		case "":
		case "recvonly":
			if !strings.EqualFold(p.Media, "webrtc") && !types.WellFormedPlaceholder(p.Media) {
				errs = append(errs, Error{
					Rule:    "video_requires_webrtc",
					Message: fmt.Sprintf("participant %q: video=recvonly needs media=webrtc", p.Name),
				})
			}
			// The repeated ICE candidates can pass sipgo's UDP size limit.
			if t := strings.ToLower(p.Transport); (t == "" || t == types.TransportUDP) && !types.WellFormedPlaceholder(p.Transport) {
				errs = append(errs, Error{
					Rule:    "video_requires_stream_transport",
					Message: fmt.Sprintf("participant %q: video=recvonly needs transport=tls, ws or wss, not udp", p.Name),
				})
			}
		default:
			if types.WellFormedPlaceholder(video) {
				break
			}
			errs = append(errs, Error{
				Rule:    "video_unknown",
				Message: fmt.Sprintf("participant %q: unknown video %q (recvonly)", p.Name, p.Video),
			})
		}
	}
	return errs
}

// checkMediaDTMF validates `@media.dtmf <participant>=<digits>`: a declared,
// controlled participant (a DUT sends nothing) and RFC 4733 digits only.
func checkMediaDTMF(td *types.TestDefinition, participants map[string]bool) []Error {
	var errs []Error
	controlled := make(map[string]bool, len(td.Participants))
	for _, p := range td.Participants {
		controlled[p.Name] = p.Type != types.ParticipantTypeDUT
	}
	for i, step := range td.Steps {
		if step.Media == nil {
			continue
		}
		for name, digits := range step.Media.DTMF {
			switch {
			case !participants[name]:
				errs = append(errs, Error{
					Rule:    "media_dtmf_participant",
					Message: fmt.Sprintf("step %d: @media.dtmf names unknown participant %q", i, name),
				})
			case !controlled[name]:
				errs = append(errs, Error{
					Rule:    "media_dtmf_participant",
					Message: fmt.Sprintf("step %d: @media.dtmf names %q, which is a DUT and sends nothing", i, name),
				})
			}
			if digits == "" || strings.Trim(digits, mediapkg.DTMFDigits) != "" {
				errs = append(errs, Error{
					Rule:    "media_dtmf_digits",
					Message: fmt.Sprintf("step %d: @media.dtmf %s=%q: digits are 0-9, *, # and A-D", i, name, digits),
				})
			}
		}
	}
	return errs
}

// buildTransportMap returns a map from participant name to transport string.
func buildTransportMap(td *types.TestDefinition) map[string]string {
	m := make(map[string]string, len(td.Participants))
	for _, p := range td.Participants {
		m[p.Name] = strings.ToLower(p.Transport)
	}
	return m
}

// checkPassthrough enforces that if no steps are defined, at least one participant
// must be a DUT. A test with only controlled SIP endpoints and no defined flow has
// nothing to exercise.
func checkPassthrough(td *types.TestDefinition) []Error {
	if len(td.Steps) > 0 {
		return nil
	}
	for _, p := range td.Participants {
		if p.Type == types.ParticipantTypeDUT {
			return nil
		}
	}
	return []Error{{
		Rule:    "passthrough_required",
		Message: "no steps defined and no DUT participant — nothing to test",
	}}
}

// checkBindConflicts rejects two controlled participants sharing the same bind address.
func checkBindConflicts(td *types.TestDefinition) []Error {
	seen := make(map[string]string) // bind -> first participant name
	var errs []Error
	for _, p := range td.Participants {
		if p.Bind == "" {
			continue
		}
		if first, ok := seen[p.Bind]; ok {
			errs = append(errs, Error{
				Rule:    "bind_conflict",
				Message: fmt.Sprintf("participants %q and %q share bind address %s", first, p.Name, p.Bind),
			})
		} else {
			seen[p.Bind] = p.Name
		}
	}
	return errs
}

// checkAdvertiseAddrs validates the advertised-address attributes against the
// same parsers the endpoint uses at start, so a scenario fails validation
// rather than at bind time. Values still carrying a {var} placeholder are
// skipped: validation runs before setup resolves them.
func checkAdvertiseAddrs(td *types.TestDefinition) []Error {
	var errs []Error
	for _, p := range td.Participants {
		if p.AdvertiseSIP != "" && !types.WellFormedPlaceholder(p.AdvertiseSIP) {
			if _, _, err := types.SplitAdvertiseSIP(p.AdvertiseSIP, 5060); err != nil {
				errs = append(errs, Error{
					Rule:    "advertise_sip",
					Message: fmt.Sprintf("participant %q: invalid advertise_sip %q: %v", p.Name, p.AdvertiseSIP, err),
				})
			}
		}
		// A wildcard bind names no address, so it cannot be advertised: the
		// endpoint would put 0.0.0.0 in Via, Contact and the SDP c= line.
		// Mirrors the refusal Diago.Start makes, so a scenario fails before
		// any traffic rather than at bind time.
		if p.Type != types.ParticipantTypeDUT && p.AdvertiseSIP == "" &&
			!types.WellFormedPlaceholder(p.Bind) && isWildcardBind(p.Bind) {
			errs = append(errs, Error{
				Rule:    "advertise_required",
				Message: fmt.Sprintf("participant %q binds wildcard %s, which cannot be advertised — set advertise_sip (and advertise_media)", p.Name, p.Bind),
			})
		}
		// Media follows the advertised SIP host, which only works when that
		// host is an address: a hostname cannot go in an SDP connection line,
		// and falling back to the bind address would advertise signaling and
		// media at different places. Independent of the bind, so it is NOT
		// gated on the bind being resolved.
		if p.Type != types.ParticipantTypeDUT && p.AdvertiseSIP != "" &&
			p.AdvertiseMedia == "" && !types.WellFormedPlaceholder(p.AdvertiseSIP) {
			if host, _, err := types.SplitAdvertiseSIP(p.AdvertiseSIP, 5060); err == nil && net.ParseIP(host) == nil {
				errs = append(errs, Error{
					Rule:    "advertise_required",
					Message: fmt.Sprintf("participant %q advertises the hostname %q, leaving no address for the SDP connection line — set advertise_media", p.Name, host),
				})
			}
		}
		if p.AdvertiseMedia != "" && !types.WellFormedPlaceholder(p.AdvertiseMedia) {
			if _, err := types.ParseAdvertiseMedia(p.AdvertiseMedia); err != nil {
				errs = append(errs, Error{
					Rule:    "advertise_media",
					Message: fmt.Sprintf("participant %q: invalid advertise_media %q: %v", p.Name, p.AdvertiseMedia, err),
				})
			}
		}
	}
	return errs
}

// isWildcardBind reports whether a bind address names every interface rather
// than one address: "0.0.0.0:5060", "[::]:5060", or ":5060".
func isWildcardBind(bind string) bool {
	if bind == "" {
		// Not a wildcard: an absent bind is not this rule's business. It
		// reaches Start, which refuses it — the benchmark path substitutes
		// run.go's 0.0.0.0:0 default and the functional path cannot split an
		// empty address. Requiring a bind here would reject scenarios the
		// rest of the suite treats as structurally valid.
		return false
	}
	host, _, err := net.SplitHostPort(bind)
	if err != nil {
		return false // malformed; bind parsing reports it
	}
	if strings.TrimSpace(host) == "" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsUnspecified()
}

// checkPatterns validates from/to random number patterns.
func checkPatterns(td *types.TestDefinition) []Error {
	var errs []Error
	if td.From != nil && td.From.Type == types.GenerateRandom {
		if err := generate.ValidatePattern(td.From.Pattern); err != nil {
			errs = append(errs, Error{
				Rule:    "from_pattern",
				Message: fmt.Sprintf("invalid from pattern %q: %v", td.From.Pattern, err),
			})
		}
	}
	if td.To != nil && td.To.Type == types.GenerateRandom {
		if err := generate.ValidatePattern(td.To.Pattern); err != nil {
			errs = append(errs, Error{
				Rule:    "to_pattern",
				Message: fmt.Sprintf("invalid to pattern %q: %v", td.To.Pattern, err),
			})
		}
	}
	return errs
}

// checkBenchmark validates benchmark configuration when present.
func checkBenchmark(td *types.TestDefinition) []Error {
	if td.Benchmark == nil {
		return nil
	}
	b := td.Benchmark
	var errs []Error

	// Required numeric fields. Ramp mode takes CPS/concurrency from each tier,
	// so the base fields are not required then — but every tier must be valid.
	if len(b.Tiers) == 0 {
		if b.CPS <= 0 || b.Concurrency <= 0 {
			errs = append(errs, Error{
				Rule:    "benchmark_required",
				Message: "benchmark requires cps and concurrency to be positive",
			})
		}
	} else {
		for _, tier := range b.Tiers {
			// Concurrency 0 means "unset → default to cps"; negative is invalid
			// (BenchmarkRunner would silently treat it as unset, a different load).
			if tier.CPS <= 0 || tier.Duration <= 0 || tier.Concurrency < 0 {
				errs = append(errs, Error{
					Rule:    "benchmark_tier",
					Message: "each benchmark tier requires positive cps and duration, and non-negative concurrency",
				})
				break
			}
		}
	}

	// A stop condition is required: a positive duration or a positive call
	// count. Either bounds the run; a count-only run has no wall-clock deadline.
	// In ramp mode each tier carries its own duration, so tiers satisfy this.
	if b.Duration <= 0 && b.Calls <= 0 && len(b.Tiers) == 0 {
		errs = append(errs, Error{
			Rule:    "benchmark_stop_condition",
			Message: "benchmark requires a stop condition: positive duration, calls, or tiers",
		})
	}

	// Reject negative stop values explicitly. 0 is the documented not-set
	// value; a negative on one field must not be masked by a positive other.
	if b.Duration < 0 || b.Calls < 0 {
		errs = append(errs, Error{
			Rule:    "benchmark_negative",
			Message: "benchmark duration and calls must not be negative",
		})
	}

	// From/To required for benchmark load generation.
	if td.From == nil || td.To == nil {
		errs = append(errs, Error{
			Rule:    "benchmark_from_to",
			Message: "benchmark requires both from and to number generation configs",
		})
	}

	// Call duration range sanity.
	if b.CallDuration != nil {
		if b.CallDuration.Min <= 0 {
			errs = append(errs, Error{
				Rule:    "benchmark_call_duration",
				Message: "benchmark call_duration.min must be greater than zero",
			})
		}
		if b.CallDuration.Max < b.CallDuration.Min {
			errs = append(errs, Error{
				Rule:    "benchmark_call_duration",
				Message: "benchmark call_duration.max must be >= min",
			})
		}
	}

	// PassThreshold 0-100.
	if b.PassThreshold < 0 || b.PassThreshold > 100 {
		errs = append(errs, Error{
			Rule:    "benchmark_pass_threshold",
			Message: fmt.Sprintf("benchmark pass_threshold %v is out of range [0,100]", b.PassThreshold),
		})
	}

	// MediaSamplePct 0-100.
	if b.MediaSamplePct < 0 || b.MediaSamplePct > 100 {
		errs = append(errs, Error{
			Rule:    "benchmark_media_sample",
			Message: fmt.Sprintf("benchmark media_sample_pct %v is out of range [0,100]", b.MediaSamplePct),
		})
	}

	return errs
}

// checkSetupParams validates that setup/teardown params contain valid JSON.
func checkSetupParams(td *types.TestDefinition) []Error {
	var errs []Error
	if td.Setup != nil && td.Setup.Params != nil {
		if raw, ok := td.Setup.Params["_raw"]; ok && raw != "" {
			if !json.Valid([]byte(raw)) {
				errs = append(errs, Error{Rule: "setup_params_json", Message: "malformed @setup.params JSON"})
			}
		}
	}
	if td.Teardown != nil && td.Teardown.Params != nil {
		if raw, ok := td.Teardown.Params["_raw"]; ok && raw != "" {
			if !json.Valid([]byte(raw)) {
				errs = append(errs, Error{Rule: "teardown_params_json", Message: "malformed @teardown.params JSON"})
			}
		}
	}
	return errs
}

// checkSteps validates all step-level rules.
func checkSteps(td *types.TestDefinition, participants map[string]bool, transport map[string]string) []Error {
	var errs []Error

	// dialogHasInvite tracks which dialog names have seen an INVITE step.
	dialogHasInvite := make(map[string]bool)

	participantType := make(map[string]types.ParticipantType, len(td.Participants))
	byName := make(map[string]types.Participant, len(td.Participants))
	for _, p := range td.Participants {
		participantType[p.Name] = p.Type
		byName[p.Name] = p
	}

	for i, step := range td.Steps {
		lineHint := step.Index // 0 if not set; callers may populate this

		// 1. Dialog name format.
		if step.Dialog != "" && !dialogNameRE.MatchString(step.Dialog) {
			errs = append(errs, Error{
				Line:    lineHint,
				Rule:    "dialog_name",
				Message: fmt.Sprintf("step %d: dialog name %q must match [a-z][a-z0-9_-]*", i, step.Dialog),
			})
		}

		// 2. Participant references (From / To).
		if step.From != "" && !participants[step.From] {
			errs = append(errs, Error{
				Line:    lineHint,
				Rule:    "participant_undeclared",
				Message: fmt.Sprintf("step %d: from participant %q is not declared", i, step.From),
			})
		}
		if step.To != "" && !participants[step.To] {
			errs = append(errs, Error{
				Line:    lineHint,
				Rule:    "participant_undeclared",
				Message: fmt.Sprintf("step %d: to participant %q is not declared", i, step.To),
			})
		}

		// A verify recorder would race the echo readers for packets.
		if step.Media != nil && step.Media.EchoMode && step.Media.Verify != "" && step.Media.Verify != types.MediaVerifyNone {
			errs = append(errs, Error{Line: lineHint, Rule: "media_verify_echo",
				Message: fmt.Sprintf("step %d: @media.verify cannot record while @media.echoMode reads the RTP", i)})
		}

		// 3. Media assertion participant references, properties, and checks.
		if step.Media != nil {
			for _, mar := range step.Media.Assertions {
				if mar.Participant != "" && mar.Participant != "both" && !participants[mar.Participant] {
					errs = append(errs, Error{
						Line:    lineHint,
						Rule:    "media_assert_participant",
						Message: fmt.Sprintf("step %d: media assertion references undeclared participant %q", i, mar.Participant),
					})
				}
				if mar.Participant == "both" {
					// "both" is only ambiguous when the media step has no explicit
					// participant scope (no Note over A,B). When From/To are set
					// (from a Note), "both" unambiguously means those two.
					if step.From == "" && step.To == "" {
						controlledCount := 0
						for _, p := range td.Participants {
							if p.Type != types.ParticipantTypeDUT {
								controlledCount++
							}
						}
						if controlledCount > 2 {
							errs = append(errs, Error{
								Line:    lineHint,
								Rule:    "media_assert_both_ambiguous",
								Message: fmt.Sprintf("step %d: @assert.media both is ambiguous with %d controlled participants and no scoping Note \u2014 use explicit participant names", i, controlledCount),
							})
						}
					}
				}
				for propKey := range mar.Properties {
					if !validMediaProperties[propKey] {
						errs = append(errs, Error{
							Line:    lineHint,
							Rule:    "media_assert_property",
							Message: fmt.Sprintf("step %d: unknown media property %q in @assert.media %s", i, propKey, mar.Participant),
						})
					}
				}
				if bound, ok := mar.Properties["onset"]; ok {
					if d, err := time.ParseDuration(bound); err != nil || d <= 0 {
						errs = append(errs, Error{Line: lineHint, Rule: "media_onset",
							Message: fmt.Sprintf("step %d: onset needs a positive duration, got %q", i, bound)})
					}
					for _, leg := range []string{step.From, step.To} {
						if pt, ok := participantType[leg]; !ok || pt == types.ParticipantTypeDUT {
							errs = append(errs, Error{Line: lineHint, Rule: "media_onset",
								Message: fmt.Sprintf("step %d: onset compares both legs' collectors; %q is not a controlled participant", i, leg)})
						}
					}
				}
				for _, tracked := range []string{"rtp_continuous", "ssrc_constant"} {
					bound, ok := mar.Properties[tracked]
					if !ok && !slices.Contains(mar.Checks, tracked) {
						continue
					}
					add := func(format string, a ...any) {
						errs = append(errs, Error{Line: lineHint, Rule: "media_" + tracked, Message: fmt.Sprintf("step %d: %s: ", i, tracked) + fmt.Sprintf(format, a...)})
					}
					if d, err := time.ParseDuration(bound); ok && (err != nil || d <= 0) {
						add("needs a positive duration, got %q", bound)
					}
					for _, leg := range trackedLegs(td, i, mar, ok) {
						p, known := byName[leg]
						switch {
						case !known:
						case p.Type == types.ParticipantTypeDUT:
							if mar.Participant != "both" {
								add("%q is not a controlled participant", leg)
							}
						case strings.EqualFold(p.Media, "webrtc"):
							add("%q has media=webrtc, whose RTP sipmaid's transport does not carry", leg)
						case tracked == "ssrc_constant" && len(inviteDialogs(td, leg)) > 1:
							add("%q has INVITEs on dialogs %v; it keeps one media stream for all of them", leg, inviteDialogs(td, leg))
						}
					}
					if td.Benchmark != nil {
						add("not in a benchmark")
					}
				}
				if c, ok := mar.Properties["rtp_codec"]; ok && (c == "" || strings.EqualFold(c, "telephone-event") || strings.EqualFold(c, "CN")) {
					errs = append(errs, Error{
						Line:    lineHint,
						Rule:    "media_rtp_codec",
						Message: fmt.Sprintf("step %d: rtp_codec needs an audio codec name, got %q", i, c),
					})
				}
				for _, check := range mar.Checks {
					if !validMediaChecks[check] {
						errs = append(errs, Error{
							Line:    lineHint,
							Rule:    "media_assert_check",
							Message: fmt.Sprintf("step %d: unknown media check %q in @assert.media %s", i, check, mar.Participant),
						})
						continue
					}
					// Cross-leg checks (rtcp_passthrough, rtcp_terminated)
					// compare TWO participants' collectors. A scenario that
					// targets a single named participant for a cross-leg
					// check is malformed — reject at validate time rather
					// than emit a runner-time arity error.
					if mediapkg.IsCrossLegCheck(check) && mar.Participant != "both" {
						errs = append(errs, Error{
							Line: lineHint,
							Rule: "media_assert_crossleg_arity",
							Message: fmt.Sprintf(
								"step %d: cross-leg check %q requires '@assert.media both %s', not a single participant (%s)",
								i, check, check, mar.Participant,
							),
						})
					}
				}
			}
		}

		// 4. Assertion subjects; operators are checked by checkAssertOperators.
		for _, a := range step.Assertions {
			if _, known := assertpkg.SupportedOps(a); a.Domain == types.AssertSDP && !known {
				errs = append(errs, Error{
					Line:    lineHint,
					Rule:    "assert_sdp_subject",
					Message: fmt.Sprintf("step %d: unknown SDP assertion subject %q", i, a.Subject),
				})
			}
			for _, p := range ruleProblems(a) {
				errs = append(errs, Error{Line: lineHint, Rule: p.rule,
					Message: fmt.Sprintf("step %d: @assert.%s: %v", i, a.Domain, p.err)})
			}
			if a.Domain == types.AssertRURI && step.Type != types.StepTypeSend {
				errs = append(errs, Error{Line: lineHint, Rule: "assert_ruri_step",
					Message: fmt.Sprintf("step %d: @assert.ruri applies to a request; a response has no Request-URI", i)})
			}
		}

		// 5. Dialog ref ordering — collect {dialog.NAME.*} refs in headers and body.
		errs = append(errs, checkDialogRefs(step, i, lineHint, dialogHasInvite)...)
		errs = append(errs, checkMultipart(step, i, lineHint)...)
		errs = append(errs, checkAssertOperators(step, i, lineHint)...)
		// `none` leaves a 2xx's offer unanswered; only an ACK owes that
		// answer. An INVITE that withholds its offer is `delayed`.
		if step.SDP != nil && step.SDP.Mode == types.SDPModeNone && !strings.EqualFold(step.Method, "ACK") {
			errs = append(errs, Error{
				Line:    lineHint,
				Rule:    "sdp_mode_none_ack",
				Message: fmt.Sprintf("step %d: @sdp.mode none applies to an ACK only; use delayed to withhold an offer", i),
			})
		}
		// A WebRTC leg arms RTP from its own handshake once the 2xx's offer
		// arrives, so withholding the answer would not keep media down.
		if step.SDP != nil && step.SDP.Mode == types.SDPModeNone && strings.EqualFold(byName[step.From].Media, "webrtc") {
			errs = append(errs, Error{
				Line:    lineHint,
				Rule:    "sdp_mode_none_webrtc",
				Message: fmt.Sprintf("step %d: @sdp.mode none is not supported from a media=webrtc participant", i),
			})
		}
		if step.SDP != nil && step.SDP.RTCPMux != nil && !*step.SDP.RTCPMux && byName[step.From].RTCPMux {
			errs = append(errs, Error{
				Line:    lineHint,
				Rule:    "rtcp_mux_sdp_false",
				Message: fmt.Sprintf("step %d: @sdp.rtcp-mux false contradicts rtcp_mux=true on %q", i, step.From),
			})
		}
		if step.SDP != nil && step.SDP.Preview && (step.Type != types.StepTypeResponse || step.StatusCode <= 100 || step.StatusCode >= 200 || step.Reliable) {
			errs = append(errs, Error{Line: lineHint, Rule: "sdp_preview_step",
				Message: fmt.Sprintf("step %d: @sdp.preview belongs on an unreliable 18x; a 2xx or reliable 18x answers", i)})
		}
		errs = append(errs, checkFromOverrides(step, i, lineHint)...)

		// Mark this dialog as having seen an INVITE after ref checks.
		if step.Dialog != "" && step.Method == "INVITE" {
			dialogHasInvite[step.Dialog] = true
		}

		// 6. TLS assertions on non-TLS participants, and subject/operator validation.
		for _, a := range step.Assertions {
			if a.Domain == types.AssertTLS {
				if !isTLSTransport(transport[step.From]) && !isTLSTransport(transport[step.To]) {
					errs = append(errs, Error{
						Line:    lineHint,
						Rule:    "tls_on_non_tls",
						Message: fmt.Sprintf("step %d: tls assertion used but neither participant is using TLS transport", i),
					})
					break
				}
				if _, known := assertpkg.SupportedOps(a); !known {
					errs = append(errs, Error{Line: lineHint, Rule: "tls_unknown_subject",
						Message: fmt.Sprintf("step %d: unknown TLS assertion subject %q (valid: version, cipher, sni)", i, a.Subject)})
				}
			}
		}

		// 7. DUT outbound annotation checks.
		if step.From != "" && participantType[step.From] == types.ParticipantTypeDUT && step.Type == types.StepTypeSend {
			if step.SDP != nil {
				errs = append(errs, Error{
					Line:    lineHint,
					Rule:    "dut_outbound_sdp",
					Message: fmt.Sprintf("step %d: cannot annotate SDP on DUT-originated step (DUT controls its own SDP)", i),
				})
			}
			if step.StructuredBody != nil {
				errs = append(errs, Error{
					Line:    lineHint,
					Rule:    "dut_outbound_body",
					Message: fmt.Sprintf("step %d: cannot annotate body on DUT-originated step", i),
				})
			}
			if len(step.Headers) > 0 {
				errs = append(errs, Error{
					Line:    lineHint,
					Rule:    "dut_outbound_header",
					Message: fmt.Sprintf("step %d: cannot annotate headers on DUT-originated step", i),
				})
			}
		}

		// 8. Retransmission: an outbound request from a controlled
		// participant. ACK and CANCEL have no transaction to repeat into.
		if step.Retransmit > 0 {
			// Requests are retransmitted on unreliable transports only
			// (RFC 3261 §17.1.1.2); sipgo's WebSocket writes are also
			// unlocked, so a background copy could interleave frames.
			if t := strings.ToLower(byName[step.From].Transport); t != "" && t != types.TransportUDP && !types.WellFormedPlaceholder(t) {
				errs = append(errs, Error{
					Line:    lineHint,
					Rule:    "retransmit_transport",
					Message: fmt.Sprintf("step %d: @retransmit needs transport=udp, %s has %s", i, step.From, t),
				})
			}
			method := strings.ToUpper(step.Method)
			if step.Type != types.StepTypeSend || method == "ACK" || method == "CANCEL" ||
				participantType[step.From] == types.ParticipantTypeDUT {
				errs = append(errs, Error{
					Line:    lineHint,
					Rule:    "retransmit_step",
					Message: fmt.Sprintf("step %d: @retransmit applies to a request a controlled participant sends, not ACK or CANCEL", i),
				})
			}
		}
		for _, a := range step.Assertions {
			if a.Domain != types.AssertCopies {
				continue
			}
			// A {var} count resolves after setup; Runner checks it then.
			if n, err := strconv.Atoi(a.Value); !types.WellFormedPlaceholder(a.Value) && (err != nil || n < 0) {
				errs = append(errs, Error{Line: lineHint, Rule: "assert_copies_value",
					Message: fmt.Sprintf("step %d: @assert.copies needs a count, got %q", i, a.Value)})
			}
			// A non-2xx ACK is sent by sipgo on the INVITE's branch, not
			// the step's, so its copies cannot be keyed from the step.
			if step.Type != types.StepTypeSend || strings.EqualFold(step.Method, "ACK") ||
				participantType[step.To] == types.ParticipantTypeDUT {
				errs = append(errs, Error{Line: lineHint, Rule: "assert_copies_step",
					Message: fmt.Sprintf("step %d: @assert.copies applies to a request other than ACK that a controlled participant receives", i)})
			}
			if td.Benchmark != nil {
				errs = append(errs, Error{Line: lineHint, Rule: "assert_copies_benchmark",
					Message: fmt.Sprintf("step %d: @assert.copies is not supported in benchmark runs", i)})
			}
		}
	}

	return errs
}

// inviteDialogs is each dialog an INVITE to or from participant names;
// steps before any @dialog run in the implicit "default".
func inviteDialogs(td *types.TestDefinition, participant string) []string {
	var out []string
	for _, s := range td.Steps {
		name := cmp.Or(s.Dialog, "default")
		if s.Type == types.StepTypeSend && s.Method == "INVITE" && (s.From == participant || s.To == participant) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// trackedLegs is the legs a media step's rtp_continuous or ssrc_constant
// reads, as the runner resolves them: a property (prop) with no scope falls
// back to every controlled participant.
func trackedLegs(td *types.TestDefinition, i int, mar types.MediaAssertRule, prop bool) []string {
	step := td.Steps[i]
	legs := checkTargets(td, i, mar.Participant)
	if len(legs) == 0 && prop && step.From == "" && step.To == "" {
		for _, p := range td.Participants {
			if p.IsControlled() {
				legs = append(legs, p.Name)
			}
		}
	}
	return legs
}

// checkTrackedWebRTC rejects rtp_continuous and ssrc_constant on a leg
// whose media setup resolved to webrtc; checkSteps covers a literal one.
func checkTrackedWebRTC(td *types.TestDefinition) []Error {
	var errs []Error
	for i, step := range td.Steps {
		if step.Media == nil {
			continue
		}
		for _, mar := range step.Media.Assertions {
			for _, tracked := range []string{"rtp_continuous", "ssrc_constant"} {
				_, prop := mar.Properties[tracked]
				if !prop && !slices.Contains(mar.Checks, tracked) {
					continue
				}
				for _, leg := range trackedLegs(td, i, mar, prop) {
					for _, p := range td.Participants {
						if p.Name == leg && strings.EqualFold(p.Media, "webrtc") {
							errs = append(errs, Error{Rule: "media_" + tracked, Message: fmt.Sprintf("step %d: %s: %q has media=webrtc, whose RTP sipmaid's transport does not carry", i, tracked, leg)})
						}
					}
				}
			}
		}
	}
	return errs
}

// checkDialogRefs scans a step's headers and body for {dialog.NAME.*} template
// references and rejects any that refer to a dialog whose INVITE has not yet been seen.
func checkDialogRefs(step types.Step, stepIdx, lineHint int, dialogHasInvite map[string]bool) []Error {
	var errs []Error

	check := func(s string) {
		for _, m := range dialogRefRE.FindAllStringSubmatch(s, -1) {
			refDialog := m[1]
			if !dialogHasInvite[refDialog] {
				errs = append(errs, Error{
					Line:    lineHint,
					Rule:    "dialog_ref",
					Message: fmt.Sprintf("step %d: references dialog %q before its INVITE has been sent", stepIdx, refDialog),
				})
			}
		}
	}

	for _, v := range step.Headers {
		check(v)
	}
	check(step.Body)
	if step.StructuredBody != nil {
		check(step.StructuredBody.Content)
		for _, p := range step.StructuredBody.Parts {
			check(p.Content)
			check(p.CID)
		}
	}

	return errs
}

// checkFromOverrides rejects a From-Display that cannot be quoted and a
// From-Host that is not a host or host:port. Placeholders resolve later.
func checkFromOverrides(step types.Step, stepIdx, lineHint int) []Error {
	if v, ok := step.Headers["From-Display"]; ok {
		if _, err := types.QuoteDisplayName(v); err != nil {
			return []Error{{
				Line:    lineHint,
				Rule:    "from_display",
				Message: fmt.Sprintf("step %d: invalid From-Display %q: %v", stepIdx, v, err),
			}}
		}
	}
	v, ok := step.Headers["From-Host"]
	if !ok || types.WellFormedPlaceholder(v) {
		return nil
	}
	if _, _, err := types.SplitAdvertiseSIP(v, 0); err != nil {
		return []Error{{
			Line:    lineHint,
			Rule:    "from_host",
			Message: fmt.Sprintf("step %d: invalid From-Host %q: %v", stepIdx, v, err),
		}}
	}
	return nil
}

// checkMultipart validates @body.part construction on a step.
func checkMultipart(step types.Step, stepIdx, lineHint int) []Error {
	if step.StructuredBody == nil || len(step.StructuredBody.Parts) == 0 {
		return nil
	}
	sb := step.StructuredBody
	var errs []Error

	if sb.ContentType != "" || sb.Content != "" || sb.File != "" {
		errs = append(errs, Error{
			Line:    lineHint,
			Rule:    "body_part_exclusive",
			Message: fmt.Sprintf("step %d: @body.part cannot be combined with @body.type/@body.content/@body.file", stepIdx),
		})
	}

	generated := 0
	for _, p := range sb.Parts {
		if p.Generated {
			generated++
		}
		if p.ContentType == "" {
			errs = append(errs, Error{
				Line:    lineHint,
				Rule:    "body_part_type",
				Message: fmt.Sprintf("step %d: @body.part requires a content type", stepIdx),
			})
		}
		if p.Generated && p.File != "" {
			errs = append(errs, Error{
				Line:    lineHint,
				Rule:    "body_part_source",
				Message: fmt.Sprintf("step %d: @body.part %q is both generated and file-backed", stepIdx, p.ContentType),
			})
		}
		if !p.Generated && p.File == "" && p.Content == "" {
			errs = append(errs, Error{
				Line:    lineHint,
				Rule:    "body_part_source",
				Message: fmt.Sprintf("step %d: @body.part %q has no content: set generated or file=", stepIdx, p.ContentType),
			})
		}
		// A templated path is only knowable after setup variables
		// resolve, which happens well after validation.
		if p.File != "" && !strings.Contains(p.File, "{") {
			if _, err := os.Stat(p.File); err != nil {
				errs = append(errs, Error{
					Line:    lineHint,
					Rule:    "body_part_file",
					Message: fmt.Sprintf("step %d: @body.part file %q: %v", stepIdx, p.File, err),
				})
			}
		}
	}

	if generated > 1 {
		errs = append(errs, Error{
			Line:    lineHint,
			Rule:    "body_part_generated",
			Message: fmt.Sprintf("step %d: %d parts marked generated, at most one allowed", stepIdx, generated),
		})
	}

	// A generated part IS the session description, so it contradicts the
	// suppression @sdp.mode delayed asks for. Other part types coexist
	// with delayed mode: a bodyless-offer INVITE carrying only PIDF-LO is
	// a real shape.
	if generated > 0 && step.SDP.SuppressSDP() {
		errs = append(errs, Error{
			Line:    lineHint,
			Rule:    "sdp_mode_generated_part",
			Message: fmt.Sprintf("step %d: @sdp.mode %s cannot be combined with a generated SDP part", stepIdx, step.SDP.Mode),
		})
	}

	return errs
}

// checkAssertOperators rejects an operator its subject does not evaluate,
// including a misspelled one (parsed as an equals value).
func checkAssertOperators(step types.Step, stepIdx, lineHint int) []Error {
	var errs []Error
	for _, rule := range step.Assertions {
		if assertpkg.Supported(rule) {
			continue
		}
		ops, _ := assertpkg.SupportedOps(rule)
		names := make([]string, len(ops))
		for i, op := range ops {
			names[i] = string(op)
		}
		errs = append(errs, Error{
			Line: lineHint,
			Rule: "assert_operator",
			Message: fmt.Sprintf("step %d: @assert.%s.%s does not take %s %q; it takes %s",
				stepIdx, rule.Domain, rule.Subject, rule.Operator, rule.Value, strings.Join(names, ", ")),
		})
	}
	return errs
}

type ruleProblem struct {
	rule string
	err  error
}

// ruleProblems are an assertion's subject, pattern, message reference and
// count errors, each under its validate rule.
func ruleProblems(a types.AssertRule) []ruleProblem {
	var out []ruleProblem
	if a.Domain == types.AssertHeader || a.Domain == types.AssertRURI {
		if err := assertpkg.CheckHeaderSubject(a.Domain, a.Subject); err != nil {
			out = append(out, ruleProblem{"assert_header_subject", err})
		}
	}
	if err := assertpkg.CheckPattern(a); err != nil && !variableRef.MatchString(a.Value) {
		out = append(out, ruleProblem{"assert_pattern", err})
	}
	if err := assertpkg.CheckMessageRefs(a.Value); err != nil {
		out = append(out, ruleProblem{"assert_msg_ref", err})
	}
	if n, err := strconv.Atoi(a.Value); a.Operator == types.AssertCount && (err != nil || n < 0) {
		out = append(out, ruleProblem{"assert_count_value", fmt.Errorf("count needs a non-negative integer, got %q", a.Value)})
	}
	return out
}

// checkNeeds are media checks that read a transport only some participants
// have. A placeholder is decided after setup resolves it (Participants).
var checkNeeds = map[string]struct {
	attr, rule string
	has        func(types.Participant) bool
}{
	"rtcp_mux":      {"rtcp_mux=true", "rtcp_mux_check_participant", func(p types.Participant) bool { return p.RTCPMux }},
	"srtp_secure":   {"srtp=sdes", "srtp_check_participant", sdes},
	"srtcp_present": {"srtp=sdes", "srtp_check_participant", sdes},
}

// checkSRTPRekey rejects `@srtp.rekey true` on a test with no SDES call to
// re-key.
func checkSRTPRekey(td *types.TestDefinition) []Error {
	if td.MediaDefaults == nil || !td.MediaDefaults.SRTPRekey {
		return nil
	}
	for _, p := range td.Participants {
		if p.IsControlled() && sdes(p) {
			return nil
		}
	}
	return []Error{{Rule: "srtp_rekey", Message: "@srtp.rekey needs a controlled participant with srtp=sdes"}}
}

func sdes(p types.Participant) bool {
	return strings.EqualFold(p.SRTP, "sdes") || types.WellFormedPlaceholder(p.SRTP)
}

var (
	everyMethod = regexp.MustCompile(`^[A-Za-z]+$`)
	everyStatus = regexp.MustCompile(`^[1-6]([0-9][0-9]|xx)$`)
)

// checkEvery validates @assert.every rules: a controlled at=, filter terms
// that can match, and the rule as a step assertion would be checked.
func checkEvery(td *types.TestDefinition) []Error {
	var errs []Error
	add := func(format string, a ...any) {
		errs = append(errs, Error{Rule: "assert_every", Message: "@assert.every: " + fmt.Sprintf(format, a...)})
	}
	for _, e := range td.Every {
		if e.At != "" {
			p, ok := findParticipant(td, e.At)
			if !ok || !p.IsControlled() {
				add("at=%s is not a controlled participant", e.At)
			}
		}
		matchesResponses := false
		for _, term := range e.Filter {
			t := strings.ToLower(term)
			switch {
			case t == "requests":
			case t == "responses", everyStatus.MatchString(t):
				matchesResponses = true
			case everyMethod.MatchString(term):
			default:
				add("filter term %q is not a method, a status, a class (2xx), requests or responses", term)
			}
		}
		a := e.Rule
		if a.Domain == types.AssertRURI && matchesResponses {
			add("a Request-URI rule cannot match responses")
		}
		if !assertpkg.Supported(a) {
			add("@assert.%s.%s does not take %s", a.Domain, a.Subject, a.Operator)
		}
		for _, p := range ruleProblems(a) {
			add("%v", p.err)
		}
	}
	if len(td.Every) > 0 && td.Benchmark != nil {
		add("not in a benchmark: each role runs in its own runner, so no runner sees every message")
	}
	return errs
}

func findParticipant(td *types.TestDefinition, name string) (types.Participant, bool) {
	for _, p := range td.Participants {
		if p.Name == name {
			return p, true
		}
	}
	return types.Participant{}, false
}

// checkMediaNeeds rejects a check on a participant without the transport it
// reads.
func checkMediaNeeds(td *types.TestDefinition) []Error {
	byName := make(map[string]types.Participant, len(td.Participants))
	for _, p := range td.Participants {
		byName[p.Name] = p
	}
	var errs []Error
	for i, step := range td.Steps {
		if step.Media == nil {
			continue
		}
		for _, mar := range step.Media.Assertions {
			for _, check := range mar.Checks {
				need, ok := checkNeeds[check]
				if !ok {
					continue
				}
				for _, name := range checkTargets(td, i, mar.Participant) {
					if p, ok := byName[name]; ok && !need.has(p) {
						errs = append(errs, Error{Line: step.Index, Rule: need.rule,
							Message: fmt.Sprintf("step %d: %s checks a participant with %s; %q has none", i, check, need.attr, name)})
					}
				}
			}
		}
	}
	return errs
}

// checkTargets mirrors Runner.bothTargets for a check on step i: the named
// participant, else the step's scope, else the active dialog's controlled
// participants so far.
func checkTargets(td *types.TestDefinition, i int, who string) []string {
	if who != "both" {
		return []string{who}
	}
	controlled := map[string]bool{}
	for _, p := range td.Participants {
		controlled[p.Name] = p.Type != types.ParticipantTypeDUT
	}
	step := td.Steps[i]
	if step.From != "" && step.To != "" {
		var out []string
		for _, name := range []string{step.From, step.To} {
			if controlled[name] {
				out = append(out, name)
			}
		}
		return out
	}
	active := ""
	inDialog := map[string]map[string]bool{}
	for j, s := range td.Steps[:i+1] {
		if s.Dialog != "" {
			active = s.Dialog
		}
		if j == i || s.Type == types.StepTypeMedia || active == "" {
			continue
		}
		if inDialog[active] == nil {
			inDialog[active] = map[string]bool{}
		}
		for _, name := range []string{s.From, s.To} {
			if controlled[name] {
				inDialog[active][name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(inDialog[active]))
}
