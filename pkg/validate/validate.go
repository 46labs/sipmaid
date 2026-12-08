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
	"rtp_continuous": true, "rtp_max_gap": true, "level_steady": true,
}

// Validate checks a TestDefinition for correctness before execution.
// It returns all validation errors found; an empty slice means the definition is valid.
func Validate(td *types.TestDefinition) []Error {
	var errs []Error

	ps := participantsOf(td)

	for _, u := range td.Unplaced {
		errs = append(errs, Error{Rule: "assert_unplaced", Message: u})
	}

	errs = append(errs, checkPassthrough(td)...)
	errs = append(errs, checkLocal(td, ps)...)
	errs = append(errs, checkMediaNeeds(td)...)
	errs = append(errs, checkSRTPRekey(td)...)
	errs = append(errs, checkEvery(td)...)
	errs = append(errs, checkTransports(td)...)
	errs = append(errs, checkMediaDTMF(td, ps)...)
	errs = append(errs, checkMediaHold(td, ps)...)
	errs = append(errs, checkMediaVerifySides(td, ps)...)
	errs = append(errs, checkMediaVerifyOpus(td)...)
	errs = append(errs, checkMediaPlayGap(td)...)
	errs = append(errs, checkMediaPlayBurst(td)...)
	errs = append(errs, checkMediaPlayLate(td)...)
	errs = append(errs, checkMediaVerify(td)...)
	errs = append(errs, checkMediaVerifyMin(td)...)
	errs = append(errs, checkBindConflicts(td)...)
	errs = append(errs, checkAdvertiseAddrs(td)...)
	errs = append(errs, checkPatterns(td)...)
	errs = append(errs, checkBenchmark(td)...)
	errs = append(errs, checkSetupParams(td)...)
	errs = append(errs, checkActions(td)...)
	errs = append(errs, checkWaits(td)...)
	errs = append(errs, checkOptions(td, ps)...)
	switch {
	case td.SessionRefresh != "" && td.SessionRefresh != "answer":
		errs = append(errs, Error{Rule: "session_refresh", Message: fmt.Sprintf("@session.refresh %q: the only mode is answer", td.SessionRefresh)})
	case td.SessionRefresh != "" && td.Benchmark != nil:
		errs = append(errs, Error{Rule: "session_refresh", Message: "@session.refresh is not supported in a benchmark"})
	}
	for _, rule := range td.Refreshes {
		if td.SessionRefresh == "" {
			errs = append(errs, Error{Rule: "assert_refreshes", Message: "@assert.refreshes needs @session.refresh answer"})
		}
		if err := assertpkg.CheckAnswered(rule); err != nil {
			errs = append(errs, Error{Rule: "assert_refreshes", Message: "@assert.refreshes: " + err.Error()})
		}
	}
	errs = append(errs, checkSteps(td, ps)...)

	return errs
}

// checkActions checks each @action's form: a name, JSON params when given,
// and no benchmark, whose runners run per call and per side. Whether the name
// is registered is the run's preflight: validate has no registry.
func checkActions(td *types.TestDefinition) []Error {
	var errs []Error
	for i, step := range td.Steps {
		for _, a := range step.Actions {
			switch {
			case a.Name == "":
				errs = append(errs, stepErr(i, step.Index, "action_name", "@action needs a name"))
			case a.Params != "" && !json.Valid([]byte(a.Params)):
				errs = append(errs, stepErr(i, step.Index, "action_params", "@action %s: params are not JSON: %s", a.Name, a.Params))
			}
			if td.Benchmark != nil {
				errs = append(errs, stepErr(i, step.Index, "action_benchmark", "@action %s: not in a benchmark", a.Name))
			}
		}
	}
	return errs
}

// checkWaits checks each @wait: a duration above 0, not in a benchmark, and
// all of them inside the scenario's @timeout, which runs on through them.
func checkWaits(td *types.TestDefinition) []Error {
	var (
		errs  []Error
		total time.Duration
	)
	for i, step := range td.Steps {
		if step.Wait == "" {
			continue
		}
		d, ok := step.WaitDuration()
		if !ok {
			errs = append(errs, stepErr(i, step.Index, "wait_duration", "@wait %q: a duration above 0, such as 500ms or 10m", step.Wait))
		}
		if td.Benchmark != nil {
			errs = append(errs, stepErr(i, step.Index, "wait_benchmark", "@wait: not in a benchmark"))
		}
		total += d
	}
	if timeout := cmp.Or(td.Timeout, types.DefaultTimeout); total >= timeout {
		errs = append(errs, Error{Rule: "wait_timeout", Message: fmt.Sprintf("@wait totals %s, not inside the scenario's @timeout %s", total, timeout)})
	}
	return errs
}

// checkOptions checks @options.answer, test and step, and @assert.options.
func checkOptions(td *types.TestDefinition, ps participants) []Error {
	var errs []Error
	answers := func(where string, as []types.OptionsAnswer) {
		for _, a := range as {
			if _, ok := a.Status(); !ok {
				errs = append(errs, Error{Rule: "options_answer_value", Message: fmt.Sprintf("@options.answer %q%s: a final status code (200-699) or none", a.Value, where)})
			}
			if a.Participant != "" && !ps.controlled(a.Participant) {
				errs = append(errs, Error{Rule: "options_answer_participant", Message: fmt.Sprintf("@options.answer %s%s: not a controlled participant", a.Participant, where)})
			}
		}
	}
	answers("", td.OptionsAnswer)
	answered := len(td.OptionsAnswer) > 0
	for i, step := range td.Steps {
		if len(step.OptionsAnswer) == 0 {
			continue
		}
		answered = true
		answers(fmt.Sprintf(" on step %d", step.Index), step.OptionsAnswer)
		if td.Benchmark != nil {
			errs = append(errs, stepErr(i, step.Index, "options_answer_benchmark", "@options.answer on a step: not in a benchmark, whose calls share the endpoint; set it before the participants"))
		}
	}
	for _, rule := range td.Options {
		switch {
		case td.Benchmark != nil:
			errs = append(errs, Error{Rule: "assert_options", Message: "@assert.options: not in a benchmark"})
		case !answered:
			errs = append(errs, Error{Rule: "assert_options", Message: "@assert.options needs @options.answer"})
		case rule.Subject != "" && !ps.controlled(rule.Subject):
			errs = append(errs, Error{Rule: "assert_options", Message: fmt.Sprintf("@assert.options %s: not a controlled participant", rule.Subject)})
		}
		if err := assertpkg.CheckAnswered(rule); err != nil {
			errs = append(errs, Error{Rule: "assert_options", Message: "@assert.options: " + err.Error()})
		}
	}
	return errs
}

// checkICE checks ice=true: one component (rtcp_mux=true), plain RTP, and
// none of media=webrtc (which runs ICE itself), a benchmark or an ACK that
// withholds its answer.
func checkICE(td *types.TestDefinition, p types.Participant) []Error {
	if !p.ICE {
		return nil
	}
	var errs []Error
	add := func(rule, format string, a ...any) {
		errs = append(errs, Error{Rule: rule, Message: fmt.Sprintf("participant %q: ", p.Name) + fmt.Sprintf(format, a...)})
	}
	if !p.RTCPMux {
		add("ice_rtcp_mux", "ice=true runs one ICE component; add rtcp_mux=true")
	}
	if strings.EqualFold(p.Media, "webrtc") {
		add("ice_webrtc", "media=webrtc runs ICE already; drop ice=true")
	}
	if p.SRTP != "" && !types.WellFormedPlaceholder(p.SRTP) {
		add("ice_srtp", "ice=true carries plain RTP; drop srtp=%s", p.SRTP)
	}
	if td.Benchmark != nil {
		add("ice_benchmark", "ice=true is not supported in benchmark runs")
	}
	// An ACK without its answer (`none`, or `delayed` on the ACK) leaves a
	// 2xx's offer unanswered: the peer gets no credentials.
	for _, s := range td.Steps {
		withheld := s.SDP != nil && (s.SDP.Mode == types.SDPModeNone || s.SDP.Mode == types.SDPModeDelayed && strings.EqualFold(s.Method, "ACK"))
		if s.From == p.Name && withheld {
			add("ice_sdp_mode", "an ACK that withholds its answer is not supported from an ice=true participant")
			break
		}
	}
	return errs
}

// stepErr is rule failing on step i, "step i: message", with the step's
// line as its hint.
func stepErr(i, line int, rule, format string, args ...any) Error {
	return Error{Line: line, Rule: rule, Message: fmt.Sprintf("step %d: ", i) + fmt.Sprintf(format, args...)}
}

// participants indexes a test's participants by name.
type participants map[string]types.Participant

func participantsOf(td *types.TestDefinition) participants {
	ps := make(participants, len(td.Participants))
	for _, p := range td.Participants {
		ps[p.Name] = p
	}
	return ps
}

// known reports a declared participant.
func (ps participants) known(name string) bool {
	_, ok := ps[name]
	return ok
}

// controlled reports a declared participant sipmaid drives (not a DUT).
func (ps participants) controlled(name string) bool {
	p, ok := ps[name]
	return ok && p.IsControlled()
}

// transport is a participant's transport in lower case, "" for one not
// declared.
func (ps participants) transport(name string) string {
	return strings.ToLower(ps[name].Transport)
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
	errs = append(errs, checkMediaVerifyOpus(td)...)
	errs = append(errs, checkTrackedResolved(td)...)
	errs = append(errs, checkRemoteAddress(td)...)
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
		case "", "pcmu", "pcma", "opus", "g722":
		default:
			if types.WellFormedPlaceholder(p.Codec) {
				break
			}
			errs = append(errs, Error{
				Rule:    "codec_unknown",
				Message: fmt.Sprintf("participant %q: unknown codec %q (pcmu, pcma, opus, g722)", p.Name, p.Codec),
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
		// The CN generator runs on the endpoint's current call, not per call.
		if p.SendCN && td.Benchmark != nil {
			errs = append(errs, Error{Rule: "send_cn_benchmark", Message: fmt.Sprintf("participant %q: send_cn=true is not supported in benchmark runs", p.Name)})
		}
		if sendCN := p.SendCN || td.MediaDefaults != nil && td.MediaDefaults.SendCN; sendCN && p.IsControlled() && !p.CN {
			errs = append(errs, Error{
				Rule:    "send_cn_requires_cn",
				Message: fmt.Sprintf("participant %q: @media.send_cn sends CN only when negotiated; add cn=true", p.Name),
			})
		}
		errs = append(errs, checkICE(td, p)...)
		if p.ClockSkew != "" && !types.WellFormedPlaceholder(p.ClockSkew) {
			if _, ok := p.ClockSkewPPM(); !ok {
				errs = append(errs, Error{Rule: "participant_clock_skew", Message: fmt.Sprintf("participant %q: clock_skew %q: an integer ppm within ±%d, as -1000ppm", p.Name, p.ClockSkew, types.MaxClockSkewPPM)})
			} else if !p.IsControlled() {
				errs = append(errs, Error{Rule: "participant_clock_skew", Message: fmt.Sprintf("participant %q: clock_skew paces what sipmaid sends; a passthrough participant sends nothing", p.Name)})
			}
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
func checkMediaDTMF(td *types.TestDefinition, ps participants) []Error {
	var errs []Error
	for i, step := range td.Steps {
		if step.Media == nil {
			continue
		}
		for name, digits := range step.Media.DTMF {
			switch {
			case !ps.known(name):
				errs = append(errs, stepErr(i, step.Index, "media_dtmf_participant", "@media.dtmf names unknown participant %q", name))
			case !ps.controlled(name):
				errs = append(errs, stepErr(i, step.Index, "media_dtmf_participant", "@media.dtmf names %q, which is a DUT and sends nothing", name))
			}
			if digits == "" || strings.Trim(digits, mediapkg.DTMFDigits) != "" {
				errs = append(errs, stepErr(i, step.Index, "media_dtmf_digits", "@media.dtmf %s=%q: digits are 0-9, *, # and A-D", name, digits))
			}
		}
	}
	return errs
}

// checkMediaHold rejects a @media.hold that names no controlled participant.
func checkMediaHold(td *types.TestDefinition, ps participants) []Error {
	var errs []Error
	for i, step := range td.Steps {
		if step.Media == nil {
			continue
		}
		for _, name := range step.Media.Hold {
			if !ps.controlled(name) {
				errs = append(errs, stepErr(i, step.Index, "media_hold", "@media.hold names %q, which is unknown or a DUT", name))
				continue
			}
			var files []string
			if f := step.Media.PlayFiles[name]; f != "" {
				files = append(files, f)
			}
			if f := step.Media.PlayFile; f != "" && step.From == name {
				files = append(files, f)
			}
			if len(files) == 0 {
				errs = append(errs, stepErr(i, step.Index, "media_hold", "@media.hold names %q, which plays nothing on the step: nothing to hold", name))
			}
			for _, f := range files {
				if strings.HasSuffix(strings.ToLower(f), ".opus") || strings.EqualFold(ps[name].Codec, "opus") {
					errs = append(errs, stepErr(i, step.Index, "media_hold", "@media.hold holds G.711 and G.722 WAV plays only: %q plays %s", name, f))
				}
			}
		}
	}
	return errs
}

// checkMediaPlayGap rejects a @media.playGap that is not a Go duration of 0 or more.
func checkMediaPlayGap(td *types.TestDefinition) []Error {
	var errs []Error
	for i, step := range td.Steps {
		if step.Media == nil || step.Media.PlayGap == "" {
			continue
		}
		if _, ok := step.Media.PlayGapDuration(); !ok {
			errs = append(errs, stepErr(i, step.Index, "media_play_gap", "@media.playGap %q: a duration of 0 or more, such as 0s or 250ms", step.Media.PlayGap))
		}
	}
	return errs
}

// checkMediaPlayBurst rejects a @media.playBurst that is not a count of 0 or
// more, and one on a step with no talkspurt to burst: nothing played, fewer
// than two plays, or plays back to back. Only G.711 frames are held, so an
// Opus file would play unburst.
func checkMediaPlayBurst(td *types.TestDefinition) []Error {
	var errs []Error
	for i, step := range td.Steps {
		mc := step.Media
		if mc == nil || mc.PlayBurst == "" {
			continue
		}
		n, ok := mc.PlayBurstFrames()
		if !ok {
			errs = append(errs, stepErr(i, step.Index, "media_play_burst", "@media.playBurst %q: a frame count of 0 or more", mc.PlayBurst))
			continue
		}
		if n == 0 {
			continue
		}
		files := slices.Collect(maps.Values(mc.PlayFiles))
		if mc.PlayFile != "" {
			files = append(files, mc.PlayFile)
		}
		if len(files) == 0 {
			errs = append(errs, stepErr(i, step.Index, "media_play_burst", "@media.playBurst needs @media.play on the step: nothing is played to burst"))
		}
		for _, f := range files {
			if strings.HasSuffix(strings.ToLower(f), ".opus") {
				errs = append(errs, stepErr(i, step.Index, "media_play_burst", "@media.playBurst holds G.711 frames only: %s is Opus", f))
			}
		}
		if mc.PlayCount < 2 {
			errs = append(errs, stepErr(i, step.Index, "media_play_burst", "@media.playBurst needs @media.playCount 2 or more: only a play after a pause starts a talkspurt"))
		}
		if gap, ok := mc.PlayGapDuration(); ok && gap == 0 {
			errs = append(errs, stepErr(i, step.Index, "media_play_burst", "@media.playBurst needs a @media.playGap above 0s: back-to-back plays have no talkspurt"))
		}
	}
	return errs
}

// checkMediaPlayLate rejects a @media.playLate that is not 0 or a count of 2
// or more (1 would delay every frame, which is a later start, not a late
// frame), and one on a step that plays nothing or plays Opus, whose frames
// are not held.
func checkMediaPlayLate(td *types.TestDefinition) []Error {
	var errs []Error
	for i, step := range td.Steps {
		mc := step.Media
		if mc == nil || mc.PlayLate == "" {
			continue
		}
		n, ok := mc.PlayLateEvery()
		if !ok {
			errs = append(errs, stepErr(i, step.Index, "media_play_late", "@media.playLate %q: 0, or a frame count of 2 or more", mc.PlayLate))
			continue
		}
		if n == 0 {
			continue
		}
		files := slices.Collect(maps.Values(mc.PlayFiles))
		if mc.PlayFile != "" {
			files = append(files, mc.PlayFile)
		}
		if len(files) == 0 {
			errs = append(errs, stepErr(i, step.Index, "media_play_late", "@media.playLate needs @media.play on the step: nothing is played to delay"))
		}
		for _, f := range files {
			if strings.HasSuffix(strings.ToLower(f), ".opus") {
				errs = append(errs, stepErr(i, step.Index, "media_play_late", "@media.playLate holds G.711 frames only: %s is Opus", f))
			}
		}
	}
	return errs
}

// checkMediaVerifySides rejects a @media.verify that would compare nothing:
// one that records no controlled side, or a side with no reference
// (media.Reference). And a @media.expect that names no recorded side.
func checkMediaVerifySides(td *types.TestDefinition, ps participants) []Error {
	var errs []Error
	for i, step := range td.Steps {
		mc := step.Media
		if mc == nil {
			continue
		}
		all := mediapkg.VerifySides(step)
		sides := slices.DeleteFunc(slices.Clone(all), func(s mediapkg.VerifySide) bool { return !ps.controlled(s.Name) })
		if len(all) > 0 && len(sides) == 0 {
			errs = append(errs, stepErr(i, step.Index, "media_verify_side", "@media.verify %s records nothing: %q is not a controlled participant of the step", mc.Verify, all[0].Name))
		}
		for _, s := range sides {
			if mediapkg.Reference(mc, s) == "" {
				errs = append(errs, stepErr(i, step.Index, "media_verify_reference", "@media.verify has nothing to compare %s's audio with: no participant plays it a file; name what it hears with @media.expect %s=<file>", s.Name, s.Name))
			}
		}
		for name, file := range mc.ExpectFiles {
			switch {
			case name == "" || file == "":
				errs = append(errs, stepErr(i, step.Index, "media_expect", "@media.expect %q: <participant>=<file>", name+"="+file))
			case !slices.ContainsFunc(sides, func(s mediapkg.VerifySide) bool { return s.Name == name }):
				errs = append(errs, stepErr(i, step.Index, "media_expect", "@media.expect names %q, which @media.verify does not record", name))
			}
		}
	}
	return errs
}

// checkMediaVerifyOpus rejects a @media.verify side on a codec=opus
// participant, as the recorder decodes G.711 only. Participants reruns it
// once setup resolves a {var} codec.
func checkMediaVerifyOpus(td *types.TestDefinition) []Error {
	ps := participantsOf(td)
	var errs []Error
	for i, step := range td.Steps {
		for _, s := range mediapkg.VerifySides(step) {
			if ps.controlled(s.Name) && strings.EqualFold(ps[s.Name].Codec, "opus") {
				errs = append(errs, stepErr(i, step.Index, "media_verify_opus", "@media.verify cannot compare %s's audio: it is an Opus leg, and the recorder decodes G.711 only", s.Name))
			}
		}
	}
	return errs
}

// checkMediaVerify rejects a @media.verify other than none, uac, uas or both,
// which would verify nothing.
func checkMediaVerify(td *types.TestDefinition) []Error {
	var errs []Error
	for i, step := range td.Steps {
		mc := step.Media
		if mc == nil {
			continue
		}
		switch mc.Verify {
		case "", types.MediaVerifyNone, types.MediaVerifyUAC, types.MediaVerifyUAS, types.MediaVerifyBoth:
		default:
			errs = append(errs, stepErr(i, step.Index, "media_verify", "@media.verify %q: none, uac, uas or both", mc.Verify))
		}
	}
	return errs
}

// checkMediaVerifyMin rejects a @media.verifyMin outside (0, 1], and one on a
// step that does not verify audio.
func checkMediaVerifyMin(td *types.TestDefinition) []Error {
	var errs []Error
	for i, step := range td.Steps {
		mc := step.Media
		if mc == nil || mc.VerifyMin == "" {
			continue
		}
		if _, ok := mc.VerifyMinScore(); !ok {
			errs = append(errs, stepErr(i, step.Index, "media_verify_min", "@media.verifyMin %q: a score above 0 and at most 1, such as 0.95", mc.VerifyMin))
		}
		if mc.Verify == "" || mc.Verify == types.MediaVerifyNone {
			errs = append(errs, stepErr(i, step.Index, "media_verify_min", "@media.verifyMin needs @media.verify on the step"))
		}
	}
	return errs
}

// checkLocal rejects an `--as` name that is not a controlled participant, a
// participant running elsewhere with no address to reach it at, and, in a
// split, where each side sees only its own messages, an @assert.every with
// no at=, @assert.refreshes and @assert.options with no participant.
func checkLocal(td *types.TestDefinition, ps participants) []Error {
	var errs []Error
	for _, name := range td.Local {
		if !ps.controlled(name) {
			errs = append(errs, Error{Rule: "as_participant", Message: fmt.Sprintf("--as %s: not a controlled participant", name)})
		}
	}
	errs = append(errs, checkRemoteAddress(td)...)
	if td.Split() {
		for _, e := range td.Every {
			if e.At == "" {
				errs = append(errs, Error{Rule: "as_every_at", Message: "@assert.every needs at= when --as splits the scenario: each side judges only its own participants' messages"})
			}
		}
		if len(td.Refreshes) > 0 {
			errs = append(errs, Error{Rule: "as_refreshes", Message: "@assert.refreshes counts every participant's refreshes; --as splits the scenario"})
		}
		for _, rule := range td.Options {
			if rule.Subject == "" {
				errs = append(errs, Error{Rule: "as_options", Message: "@assert.options needs at= when --as splits the scenario: each side counts only its own"})
			}
		}
	}
	return errs
}

// checkRemoteAddress rejects a participant running elsewhere (`--as`) with no
// target or bind to reach it at. Participants reruns it once variables
// resolve, as one can resolve to "".
func checkRemoteAddress(td *types.TestDefinition) []Error {
	var errs []Error
	for _, p := range td.Participants {
		if p.IsControlled() && !td.Runs(p.Name) && p.Target == "" && p.Bind == "" {
			errs = append(errs, Error{Rule: "as_remote_address", Message: fmt.Sprintf("participant %q runs elsewhere and has no target or bind to reach it at", p.Name)})
		}
	}
	return errs
}

// roleScoped reports whether each participant runs in its own role, with no
// other's collectors at hand: a benchmark, or a run split by `--as`.
func roleScoped(td *types.TestDefinition) bool {
	return td.Benchmark != nil || td.Split()
}

// roleScopedWhy says why td is role-scoped, for a rule's message.
func roleScopedWhy(td *types.TestDefinition) string {
	if td.Benchmark != nil {
		return "a benchmark runs each participant in its own role"
	}
	return "--as runs " + strings.Join(td.Local, ",") + " only"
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

// checkBindConflicts rejects two participants sharing a bind address. A
// participant that runs elsewhere (`--as`) binds on its own host.
func checkBindConflicts(td *types.TestDefinition) []Error {
	seen := make(map[string]string) // bind -> first participant name
	var errs []Error
	for _, p := range td.Participants {
		if p.Bind == "" || p.IsControlled() && !td.Runs(p.Name) {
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

	// A server call has media only when its INVITE offers it, and an
	// unsampled call's INVITE carries no SDP: a delayed offer would make every
	// sampled call look unsampled.
	if i := slices.IndexFunc(td.Steps, func(s types.Step) bool { return s.Type == types.StepTypeSend && strings.EqualFold(s.Method, "INVITE") }); i >= 0 && td.Steps[i].SDP.DelayedSDP() {
		errs = append(errs, stepErr(i, td.Steps[i].Index, "sdp_delayed_benchmark", "@sdp.mode delayed on the initial INVITE: a benchmark tells a sampled call by its offer"))
	}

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

	// PassThreshold 0-100.
	if b.PassThreshold < 0 || b.PassThreshold > 100 {
		errs = append(errs, Error{
			Rule:    "benchmark_pass_threshold",
			Message: fmt.Sprintf("benchmark pass_threshold %v is out of range [0,100]", b.PassThreshold),
		})
	}

	// MediaSamplePct 0-100.
	if p := b.MediaSamplePct; p != nil && !(*p >= 0 && *p <= 100) {
		errs = append(errs, Error{
			Rule:    "benchmark_media_sample",
			Message: fmt.Sprintf("benchmark media_sample_pct %v is not a percentage in [0,100]", *p),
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
func checkSteps(td *types.TestDefinition, ps participants) []Error {
	var errs []Error

	// dialogHasInvite tracks which dialog names have seen an INVITE step.
	dialogHasInvite := make(map[string]bool)

	for i, step := range td.Steps {
		lineHint := step.Index // 0 if not set; callers may populate this

		// 1. Dialog name format.
		if step.Dialog != "" && !dialogNameRE.MatchString(step.Dialog) {
			errs = append(errs, stepErr(i, lineHint, "dialog_name", "dialog name %q must match [a-z][a-z0-9_-]*", step.Dialog))
		}

		// 2. Participant references (From / To).
		if step.From != "" && !ps.known(step.From) {
			errs = append(errs, stepErr(i, lineHint, "participant_undeclared", "from participant %q is not declared", step.From))
		}
		if step.To != "" && !ps.known(step.To) {
			errs = append(errs, stepErr(i, lineHint, "participant_undeclared", "to participant %q is not declared", step.To))
		}

		errs = append(errs, checkMediaAssertions(td, ps, i)...)
		errs = append(errs, checkStepAssertions(td, ps, i)...)
		// Dialog ref ordering — collect {dialog.NAME.*} refs in headers and body.
		errs = append(errs, checkDialogRefs(step, i, lineHint, dialogHasInvite)...)
		errs = append(errs, checkMultipart(step, i, lineHint)...)
		errs = append(errs, checkAssertOperators(step, i, lineHint)...)
		errs = append(errs, checkSDPModes(ps, i, step)...)
		errs = append(errs, checkFromOverrides(step, i, lineHint)...)

		// Mark this dialog as having seen an INVITE after ref checks.
		if step.Dialog != "" && step.Method == "INVITE" {
			dialogHasInvite[step.Dialog] = true
		}

		errs = append(errs, checkDUTOutbound(ps, i, step)...)
		errs = append(errs, checkRetransmit(td, ps, i)...)
	}

	return errs
}

// checkMediaAssertions checks a media step's verify and echo modes and its
// @assert.media rules: the participant, `both` with a scope, the property
// and check names, onset, the tracked properties (checkTracked), rtp_codec
// and a cross-leg check's arity.
func checkMediaAssertions(td *types.TestDefinition, ps participants, i int) []Error {
	step := td.Steps[i]
	if step.Media == nil {
		return nil
	}
	lineHint := step.Index
	var errs []Error
	// A verify recorder would race the echo readers for packets.
	if step.Media.EchoMode && step.Media.Verify != "" && step.Media.Verify != types.MediaVerifyNone {
		errs = append(errs, stepErr(i, lineHint, "media_verify_echo", "@media.verify cannot record while @media.echoMode reads the RTP"))
	}
	for _, mar := range step.Media.Assertions {
		if mar.Participant != "" && mar.Participant != "both" && !ps.known(mar.Participant) {
			errs = append(errs, stepErr(i, lineHint, "media_assert_participant", "media assertion references undeclared participant %q", mar.Participant))
		}
		// "both" is only ambiguous when the media step has no explicit
		// participant scope (no Note over A,B). When From/To are set (from
		// a Note), "both" unambiguously means those two.
		if mar.Participant == "both" && step.From == "" && step.To == "" {
			controlledCount := 0
			for _, p := range td.Participants {
				if p.Type != types.ParticipantTypeDUT {
					controlledCount++
				}
			}
			if controlledCount > 2 {
				errs = append(errs, stepErr(i, lineHint, "media_assert_both_ambiguous", "@assert.media both is ambiguous with %d controlled participants and no scoping Note — use explicit participant names", controlledCount))
			}
		}
		for propKey := range mar.Properties {
			if !validMediaProperties[propKey] {
				errs = append(errs, stepErr(i, lineHint, "media_assert_property", "unknown media property %q in @assert.media %s", propKey, mar.Participant))
			}
		}
		if bound, ok := mar.Properties["level_steady"]; ok {
			if _, err := mediapkg.ParseLevelBound(bound); err != nil {
				errs = append(errs, stepErr(i, lineHint, "media_level_steady", "%s", err.Error()))
			}
			errs = append(errs, checkDecodedLegs(td, ps, i, mar, "level_steady")...)
		}
		if slices.Contains(mar.Checks, "frames_in_order") {
			errs = append(errs, checkDecodedLegs(td, ps, i, mar, "frames_in_order")...)
			if td.Benchmark != nil {
				errs = append(errs, stepErr(i, lineHint, "media_frames_in_order", "frames_in_order: not in a benchmark"))
			}
		}
		if bound, ok := mar.Properties["onset"]; ok {
			if d, err := time.ParseDuration(bound); err != nil || d <= 0 {
				errs = append(errs, stepErr(i, lineHint, "media_onset", "onset needs a positive duration, got %q", bound))
			}
			for _, leg := range []string{step.From, step.To} {
				if !ps.controlled(leg) {
					errs = append(errs, stepErr(i, lineHint, "media_onset", "onset compares both legs' collectors; %q is not a controlled participant", leg))
				}
			}
			if roleScoped(td) {
				errs = append(errs, stepErr(i, lineHint, "media_onset", "onset compares both legs' collectors, and %s", roleScopedWhy(td)))
			}
		}
		errs = append(errs, checkTracked(td, ps, i, mar)...)
		if c, ok := mar.Properties["rtp_codec"]; ok && (c == "" || strings.EqualFold(c, "telephone-event") || strings.EqualFold(c, "CN")) {
			errs = append(errs, stepErr(i, lineHint, "media_rtp_codec", "rtp_codec needs an audio codec name, got %q", c))
		}
		for _, check := range mar.Checks {
			if !mediapkg.KnownCheck(check) {
				errs = append(errs, stepErr(i, lineHint, "media_assert_check", "unknown media check %q in @assert.media %s", check, mar.Participant))
				continue
			}
			// A cross-leg check (rtcp_passthrough, rtcp_terminated) compares
			// two participants' collectors; one named participant is
			// malformed and rejected here rather than as a runner-time
			// arity error.
			if mediapkg.IsCrossLegCheck(check) && mar.Participant != "both" {
				errs = append(errs, stepErr(i, lineHint, "media_assert_crossleg_arity",
					"cross-leg check %q requires '@assert.media both %s', not a single participant (%s)", check, check, mar.Participant))
			}
			if mediapkg.IsCrossLegCheck(check) && roleScoped(td) {
				errs = append(errs, stepErr(i, lineHint, "media_assert_crossleg_benchmark",
					"cross-leg check %q compares two participants' collectors, and %s", check, roleScopedWhy(td)))
			}
		}
	}
	return errs
}

// checkTracked checks the transport-tracked assertions (rtp_continuous,
// ssrc_constant, rtp_max_gap, rtp_absent) on a media assertion:
// a positive duration, legs that are controlled, not media=webrtc and, for
// ssrc_constant, on one dialog, and no benchmark. Participants runs it again
// once setup resolved the participants, as a leg's media can resolve to webrtc.
func checkTracked(td *types.TestDefinition, ps participants, i int, mar types.MediaAssertRule) []Error {
	step := td.Steps[i]
	var errs []Error
	for _, tracked := range []string{"rtp_continuous", "ssrc_constant", "rtp_max_gap", "rtp_absent"} {
		bound, ok := mar.Properties[tracked]
		if !ok && !slices.Contains(mar.Checks, tracked) {
			continue
		}
		add := func(format string, a ...any) {
			errs = append(errs, stepErr(i, step.Index, "media_"+tracked, tracked+": "+format, a...))
		}
		if d, err := time.ParseDuration(bound); ok && (err != nil || d <= 0) {
			add("needs a positive duration, got %q", bound)
		}
		for _, leg := range trackedLegs(td, i, mar, ok) {
			p, known := ps[leg]
			switch {
			case !known:
			case p.Type == types.ParticipantTypeDUT:
				if mar.Participant != "both" {
					add("%q is not a controlled participant", leg)
				}
			case strings.EqualFold(p.Media, "webrtc"):
				add("%q has media=webrtc, whose RTP sipmaid's transport does not carry", leg)
			case p.ICE:
				add("%q has ice=true, whose RTP sipmaid's transport does not carry", leg)
			case tracked == "ssrc_constant" && len(inviteDialogs(td, leg)) > 1:
				add("%q has INVITEs on dialogs %v; it keeps one media stream for all of them", leg, inviteDialogs(td, leg))
			}
		}
		if td.Benchmark != nil {
			add("not in a benchmark")
		}
	}
	return errs
}

// checkStepAssertions checks a step's @assert rules: an SDP subject the
// evaluator knows, the rule's own problems, @assert.ruri on a request, a TLS
// rule on a TLS leg with a known subject, and @assert.copies with a count on
// a request other than ACK, or a response, that a controlled participant
// receives, outside a benchmark.
func checkStepAssertions(td *types.TestDefinition, ps participants, i int) []Error {
	step := td.Steps[i]
	lineHint := step.Index
	var errs []Error
	tlsReported := false
	for _, a := range step.Assertions {
		if _, known := assertpkg.SupportedOps(a); a.Domain == types.AssertSDP && !known {
			errs = append(errs, stepErr(i, lineHint, "assert_sdp_subject", "unknown SDP assertion subject %q", a.Subject))
		}
		for _, p := range ruleProblems(a) {
			errs = append(errs, stepErr(i, lineHint, p.rule, "@assert.%s: %v", a.Domain, p.err))
		}
		switch a.Domain {
		case types.AssertRURI:
			if step.Type != types.StepTypeSend {
				errs = append(errs, stepErr(i, lineHint, "assert_ruri_step", "@assert.ruri applies to a request; a response has no Request-URI"))
			}
		case types.AssertReason:
			if step.Type != types.StepTypeResponse {
				errs = append(errs, stepErr(i, lineHint, "assert_reason_step", "@assert.reason applies to a response; a request has no reason phrase"))
			}
		case types.AssertTLS:
			switch _, known := assertpkg.SupportedOps(a); {
			case !isTLSTransport(ps.transport(step.From)) && !isTLSTransport(ps.transport(step.To)):
				if !tlsReported {
					errs = append(errs, stepErr(i, lineHint, "tls_on_non_tls", "tls assertion used but neither participant is using TLS transport"))
					tlsReported = true
				}
			case !known:
				errs = append(errs, stepErr(i, lineHint, "tls_unknown_subject", "unknown TLS assertion subject %q (valid: version, cipher, sni, cert_valid_for, cert_names)", a.Subject))
			}
		case types.AssertCopies:
			// A {var} count has its operator checked here; its value
			// resolves after setup and Runner checks it then.
			if err := assertpkg.CheckCopies(a); err != nil {
				errs = append(errs, stepErr(i, lineHint, "assert_copies_value", "@assert.copies: %v", err))
			}
			// A non-2xx ACK is sent by sipgo on the INVITE's branch, not
			// the step's, so its copies cannot be keyed from the step.
			request := step.Type == types.StepTypeSend && !strings.EqualFold(step.Method, "ACK")
			if !request && step.Type != types.StepTypeResponse || ps[step.To].Type == types.ParticipantTypeDUT {
				errs = append(errs, stepErr(i, lineHint, "assert_copies_step", "@assert.copies applies to a request other than ACK, or a response, that a controlled participant receives"))
			}
			if td.Benchmark != nil {
				errs = append(errs, stepErr(i, lineHint, "assert_copies_benchmark", "@assert.copies is not supported in benchmark runs"))
			}
		}
	}
	return errs
}

// checkSDPModes checks a step's @sdp annotations.
func checkSDPModes(ps participants, i int, step types.Step) []Error {
	if step.SDP == nil {
		return nil
	}
	lineHint := step.Index
	var errs []Error
	// `none` leaves a 2xx's offer unanswered; only an ACK owes that
	// answer. An INVITE that withholds its offer is `delayed`.
	if step.SDP.Mode == types.SDPModeNone && !strings.EqualFold(step.Method, "ACK") {
		errs = append(errs, stepErr(i, lineHint, "sdp_mode_none_ack", "@sdp.mode none applies to an ACK only; use delayed to withhold an offer"))
	}
	// A WebRTC leg arms RTP from its own handshake once the 2xx's offer
	// arrives, so withholding the answer would not keep media down.
	if step.SDP.Mode == types.SDPModeNone && strings.EqualFold(ps[step.From].Media, "webrtc") {
		errs = append(errs, stepErr(i, lineHint, "sdp_mode_none_webrtc", "@sdp.mode none is not supported from a media=webrtc participant"))
	}
	if step.SDP.RTCPMux != nil && !*step.SDP.RTCPMux && ps[step.From].RTCPMux {
		errs = append(errs, stepErr(i, lineHint, "rtcp_mux_sdp_false", "@sdp.rtcp-mux false contradicts rtcp_mux=true on %q", step.From))
	}
	if step.SDP.Preview && (step.Type != types.StepTypeResponse || step.StatusCode <= 100 || step.StatusCode >= 200 || step.Reliable) {
		errs = append(errs, stepErr(i, lineHint, "sdp_preview_step", "@sdp.preview belongs on an unreliable 18x; a 2xx or reliable 18x answers"))
	}
	return errs
}

// checkDUTOutbound rejects SDP, body and header annotations on a request the
// DUT sends: the DUT controls its own messages.
func checkDUTOutbound(ps participants, i int, step types.Step) []Error {
	if step.From == "" || ps[step.From].Type != types.ParticipantTypeDUT || step.Type != types.StepTypeSend {
		return nil
	}
	lineHint := step.Index
	var errs []Error
	if step.SDP != nil {
		errs = append(errs, stepErr(i, lineHint, "dut_outbound_sdp", "cannot annotate SDP on DUT-originated step (DUT controls its own SDP)"))
	}
	if step.StructuredBody != nil {
		errs = append(errs, stepErr(i, lineHint, "dut_outbound_body", "cannot annotate body on DUT-originated step"))
	}
	if len(step.Headers) > 0 {
		errs = append(errs, stepErr(i, lineHint, "dut_outbound_header", "cannot annotate headers on DUT-originated step"))
	}
	return errs
}

// checkRetransmit checks a @retransmit copy: its arguments, an original
// above it, a controlled end over UDP, and nothing that would change its
// bytes.
func checkRetransmit(td *types.TestDefinition, ps participants, i int) []Error {
	step := td.Steps[i]
	if !step.Retransmit {
		return nil
	}
	lineHint := step.Index
	var errs []Error
	if _, err := step.RetransmitDelay(); err != nil {
		errs = append(errs, stepErr(i, lineHint, "retransmit_args", "%v", err))
	}
	if o := types.OriginalOf(td.Steps, i); o < 0 {
		errs = append(errs, stepErr(i, lineHint, "retransmit_original",
			"@retransmit copies the message of a step above with the same sender, receiver, dialog, @branch and method or status; there is none"))
	} else if ps.controlled(step.From) && step.StatusCode == 200 && answers(td.Steps, o) == "CANCEL" {
		errs = append(errs, stepErr(i, lineHint, "retransmit_original",
			"a controlled UAS's 200 to a CANCEL is its transaction layer's, which repeats it for each CANCEL copy: no copy line"))
	}
	// The controlled end writes or reads the copy: the sender, else the
	// receiver of a step a DUT sends.
	end := step.From
	if !ps.controlled(end) {
		end = step.To
	}
	if step.Type != types.StepTypeSend && step.Type != types.StepTypeResponse {
		errs = append(errs, stepErr(i, lineHint, "retransmit_step", "@retransmit copies a SIP request or response"))
	} else if !ps.controlled(end) {
		errs = append(errs, stepErr(i, lineHint, "retransmit_step", "@retransmit needs a controlled sender or receiver"))
	} else if t := ps.transport(end); t != "" && t != types.TransportUDP && !types.WellFormedPlaceholder(t) {
		// Messages are retransmitted on unreliable transports only (RFC
		// 3261 §17.1.1.2, §17.2.1).
		errs = append(errs, stepErr(i, lineHint, "retransmit_transport", "@retransmit needs transport=udp, %s has %s", end, t))
	}
	// A responder's call starts after its first INVITE arrived, so it could
	// not tell a copy of one from the original; as @assert.copies.
	if td.Benchmark != nil {
		errs = append(errs, stepErr(i, lineHint, "retransmit_benchmark", "@retransmit: not in a benchmark"))
	}
	if len(step.Headers) > 0 || step.SDP != nil || step.StructuredBody != nil || step.Reliable {
		errs = append(errs, stepErr(i, lineHint, "retransmit_shaped", "a @retransmit copy repeats its original byte for byte: no @header, @body, @sdp or @reliable"))
	}
	return errs
}

// answers is the method of the request the response at steps[i] answers:
// the nearest request above from its receiver to its sender on its dialog
// that no final response between them answered.
func answers(steps []types.Step, i int) string {
	res := steps[i]
	finals := 0
	for _, s := range slices.Backward(steps[:i]) {
		if s.Dialog != res.Dialog {
			continue
		}
		switch {
		case s.Type == types.StepTypeResponse && s.From == res.From && s.To == res.To && s.StatusCode >= 200:
			finals++
		case s.Type == types.StepTypeSend && s.From == res.To && s.To == res.From && !strings.EqualFold(s.Method, "ACK"):
			if finals == 0 {
				return strings.ToUpper(s.Method)
			}
			finals--
		}
	}
	return ""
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

// checkDecodedLegs rejects key (level_steady, frames_in_order) on a leg it
// cannot judge: a DUT named directly (both covers the controlled legs only),
// or a participant on Opus, whose audio sipmaid does not decode. Run again
// once setup resolved a placeholder codec (checkTrackedResolved).
func checkDecodedLegs(td *types.TestDefinition, ps participants, i int, mar types.MediaAssertRule, key string) []Error {
	var errs []Error
	for _, leg := range trackedLegs(td, i, mar, true) {
		p, known := ps[leg]
		switch {
		case !known:
		case p.Type == types.ParticipantTypeDUT:
			if mar.Participant != "both" {
				errs = append(errs, stepErr(i, td.Steps[i].Index, "media_"+key, "%s on %q: it reads the audio a controlled participant receives, and %q is a DUT", key, leg, leg))
			}
		case strings.EqualFold(p.Codec, "opus"):
			errs = append(errs, stepErr(i, td.Steps[i].Index, "media_"+key, "%s on %q: it reads G.711 or G.722 audio, and %q receives Opus", key, leg, leg))
		}
	}
	return errs
}

// checkTrackedResolved runs checkTracked once setup resolved the
// participants: a leg's media can resolve to webrtc, which Validate could
// not see (checkSteps covers a literal one).
func checkTrackedResolved(td *types.TestDefinition) []Error {
	ps := participantsOf(td)
	var errs []Error
	for i, step := range td.Steps {
		if step.Media == nil {
			continue
		}
		for _, mar := range step.Media.Assertions {
			errs = append(errs, checkTracked(td, ps, i, mar)...)
			if _, ok := mar.Properties["level_steady"]; ok {
				errs = append(errs, checkDecodedLegs(td, ps, i, mar, "level_steady")...)
			}
			if slices.Contains(mar.Checks, "frames_in_order") {
				errs = append(errs, checkDecodedLegs(td, ps, i, mar, "frames_in_order")...)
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
				errs = append(errs, stepErr(stepIdx, lineHint, "dialog_ref", "references dialog %q before its INVITE has been sent", refDialog))
			}
		}
	}

	for _, v := range step.Headers {
		check(v)
	}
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
			return []Error{stepErr(stepIdx, lineHint, "from_display", "invalid From-Display %q: %v", v, err)}
		}
	}
	v, ok := step.Headers["From-Host"]
	if !ok || types.WellFormedPlaceholder(v) {
		return nil
	}
	if _, _, err := types.SplitAdvertiseSIP(v, 0); err != nil {
		return []Error{stepErr(stepIdx, lineHint, "from_host", "invalid From-Host %q: %v", v, err)}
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
		errs = append(errs, stepErr(stepIdx, lineHint, "body_part_exclusive", "@body.part cannot be combined with @body.type/@body.content/@body.file"))
	}

	generated := 0
	for _, p := range sb.Parts {
		if p.Generated {
			generated++
		}
		if p.ContentType == "" {
			errs = append(errs, stepErr(stepIdx, lineHint, "body_part_type", "@body.part requires a content type"))
		}
		if p.Generated && p.File != "" {
			errs = append(errs, stepErr(stepIdx, lineHint, "body_part_source", "@body.part %q is both generated and file-backed", p.ContentType))
		}
		if !p.Generated && p.File == "" && p.Content == "" {
			errs = append(errs, stepErr(stepIdx, lineHint, "body_part_source", "@body.part %q has no content: set generated or file=", p.ContentType))
		}
		// A templated path is only knowable after setup variables
		// resolve, which happens well after validation.
		if p.File != "" && !strings.Contains(p.File, "{") {
			if _, err := os.Stat(p.File); err != nil {
				errs = append(errs, stepErr(stepIdx, lineHint, "body_part_file", "@body.part file %q: %v", p.File, err))
			}
		}
	}

	if generated > 1 {
		errs = append(errs, stepErr(stepIdx, lineHint, "body_part_generated", "%d parts marked generated, at most one allowed", generated))
	}

	// A generated part IS the session description, so it contradicts the
	// suppression @sdp.mode delayed asks for. Other part types coexist
	// with delayed mode: a bodyless-offer INVITE carrying only PIDF-LO is
	// a real shape.
	if generated > 0 && step.SDP.SuppressSDP() {
		errs = append(errs, stepErr(stepIdx, lineHint, "sdp_mode_generated_part", "@sdp.mode %s cannot be combined with a generated SDP part", step.SDP.Mode))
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
		errs = append(errs, stepErr(stepIdx, lineHint, "assert_operator", "@assert.%s.%s does not take %s %q; it takes %s", rule.Domain, rule.Subject, rule.Operator, rule.Value, strings.Join(names, ", ")))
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
	// A header's excludes names one option tag; a certificate name may hold spaces.
	if a.Domain == types.AssertHeader && a.Operator == types.AssertExcludes && !assertpkg.IsToken(a.Value) && !variableRef.MatchString(a.Value) {
		out = append(out, ruleProblem{"assert_excludes_token", fmt.Errorf("excludes takes one token, got %q", a.Value)})
	}
	if err := assertpkg.CheckPattern(a); err != nil && !variableRef.MatchString(a.Value) {
		out = append(out, ruleProblem{"assert_pattern", err})
	}
	if err := assertpkg.CheckMessageRefs(a.Value); err != nil {
		out = append(out, ruleProblem{"assert_msg_ref", err})
	}
	if a.Domain == types.AssertSDP && a.Subject == "origin" && a.Value != "" {
		out = append(out, ruleProblem{"assert_origin_value", fmt.Errorf("%s takes no value, got %q", a.Operator, a.Value)})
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
	ps := participantsOf(td)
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
					if p, ok := ps[name]; ok && !need.has(p) {
						errs = append(errs, stepErr(i, step.Index, need.rule, "%s checks a participant with %s; %q has none", check, need.attr, name))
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
	ps := participantsOf(td)
	step := td.Steps[i]
	if step.From != "" && step.To != "" {
		var out []string
		for _, name := range []string{step.From, step.To} {
			if ps.controlled(name) {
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
			if ps.controlled(name) {
				inDialog[active][name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(inDialog[active]))
}
