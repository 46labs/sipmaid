// Package parser reads Mermaid sequenceDiagram blocks (optionally wrapped
// in Markdown fenced code blocks) and produces a types.TestDefinition AST.
package parser

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/46labs/sipmaid/pkg/types"
)

// attribute is a key-value pair extracted from a %% @key value annotation
// or a Note @key value line.
type attribute struct {
	key   string
	value string
}

// ---------- public API ----------

// Parse is the main entry point. It accepts either raw Mermaid text or
// Markdown containing a ```mermaid fenced block. It returns the fully
// populated TestDefinition.
func Parse(input string) (*types.TestDefinition, error) {
	block, err := extractMermaidBlock(input)
	if err != nil {
		return nil, err
	}
	return parseBlock(block)
}

// ---------- extractMermaidBlock ----------

// ErrNoMermaidBlock reports that a file carries no Mermaid content at all — it
// is prose, not a malformed scenario. Callers that expand a directory use it to
// skip README-style siblings; a file named explicitly still surfaces the error.
var ErrNoMermaidBlock = errors.New("no mermaid block found")

// extractMermaidBlock finds the content inside a ```mermaid ... ``` fence.
// If none is found but the input starts with "sequenceDiagram", it is treated
// as raw Mermaid content. Otherwise an error is returned.
func extractMermaidBlock(input string) (string, error) {
	const fenceStart = "```mermaid"
	const fenceEnd = "```"

	startIdx := strings.Index(input, fenceStart)
	if startIdx == -1 {
		// Check for raw sequenceDiagram input.
		trimmed := strings.TrimSpace(input)
		if strings.HasPrefix(trimmed, "sequenceDiagram") {
			return trimmed, nil
		}
		return "", ErrNoMermaidBlock
	}

	// Move past the fence start line.
	contentStart := startIdx + len(fenceStart)
	// Skip to next line after ```mermaid.
	nlIdx := strings.Index(input[contentStart:], "\n")
	if nlIdx == -1 {
		return "", errors.New("no content after mermaid fence")
	}
	contentStart += nlIdx + 1

	// Find the closing ```.
	endIdx := strings.Index(input[contentStart:], fenceEnd)
	if endIdx == -1 {
		return "", errors.New("no closing ``` found")
	}

	block := input[contentStart : contentStart+endIdx]
	block = strings.TrimRight(block, "\n")
	return block, nil
}

// ---------- parseBlock ----------

func parseBlock(block string) (*types.TestDefinition, error) {
	td := &types.TestDefinition{}

	lines := strings.Split(block, "\n")
	var pending []attribute
	var pendingMediaAssertions []types.MediaAssertRule
	var currentDialog string
	lastStepIndex := -1
	stepIdx := 0

	// placeAssertion attaches a %% or Note @assert.* to the step above (media
	// ones to the next media step), or records it for validate.
	placeAssertion := func(attr attribute) {
		unplaced := func(why string) {
			td.Unplaced = append(td.Unplaced, fmt.Sprintf("@%s %s %s", attr.key, attr.value, why))
		}
		switch {
		case attr.key == "assert.every":
			if every, ok := parseEvery(attr.value); ok {
				td.Every = append(td.Every, every)
			} else {
				unplaced("is not a valid assertion")
			}
		case attr.key == "assert.refreshes":
			op, val := parseAssertOpValue(attr.value)
			td.Refreshes = append(td.Refreshes, types.AssertRule{Domain: types.AssertRefreshes, Subject: "refreshes", Operator: op, Value: val})
		case attr.key == "assert.options":
			// [at=PARTICIPANT] count N or range R.
			rest := strings.TrimSpace(attr.value)
			var name string
			if at, ok := strings.CutPrefix(rest, "at="); ok {
				name, rest, _ = strings.Cut(at, " ")
			}
			op, val := parseAssertOpValue(rest)
			td.Options = append(td.Options, types.AssertRule{Domain: types.AssertOptions, Subject: name, Operator: op, Value: val})
		case attr.key == "assert.media":
			if rule, ok := parseMediaAssertAnnotation(attr.value); ok {
				pendingMediaAssertions = append(pendingMediaAssertions, rule)
			} else {
				unplaced("is not a valid assertion")
			}
		case lastStepIndex < 0:
			unplaced("comes before any step")
		default:
			if rule, ok := parseAssertAnnotation(attr.key, attr.value); ok {
				td.Steps[lastStepIndex].Assertions = append(td.Steps[lastStepIndex].Assertions, rule)
			} else {
				unplaced("is not a valid assertion")
			}
		}
	}

	for i := range lines {
		line := strings.TrimSpace(lines[i])

		// Skip empty lines, sequenceDiagram header, rect/end.
		if line == "" || line == "sequenceDiagram" || line == "rect" || line == "end" ||
			strings.HasPrefix(line, "rect ") {
			continue
		}

		// Check for %% @keyword attribute.
		if attr, ok := parseAttribute(line); ok {
			if strings.HasPrefix(attr.key, "assert.") {
				placeAssertion(attr)
				continue
			}
			// Dialog annotation updates carry-forward state.
			if attr.key == "dialog" {
				currentDialog = attr.value
				continue
			}
			// A post-step annotation applies to the step above.
			if apply, ok := postStepAttrs[attr.key]; ok {
				if lastStepIndex < 0 {
					td.Warnings = append(td.Warnings, beforeAnyStep(attr))
					continue
				}
				apply(&td.Steps[lastStepIndex], attr.value, &td.Warnings)
				continue
			}
			pending = append(pending, attr)
			continue
		}

		// Check for Note lines.
		if isNote(line) {
			if attr, ok := parseNoteAttribute(line); ok {
				if strings.HasPrefix(attr.key, "assert.") {
					placeAssertion(attr)
				} else {
					pending = append(pending, attr)
				}
				continue
			}
			// Note without @attribute — check if pending has media attrs.
			if hasMediaAttrs(pending) {
				step := types.Step{
					Index: stepIdx,
					Type:  types.StepTypeMedia,
					Label: extractNoteText(line),
				}
				from, to := extractNoteParticipants(line)
				step.From = from
				step.To = to
				applyStepAttrs(&step, pending, &td.Warnings)
				if currentDialog != "" {
					step.Dialog = currentDialog
				}
				// Drain pending media assertions into this step.
				if len(pendingMediaAssertions) > 0 {
					ensureMedia(&step)
					step.Media.Assertions = append(step.Media.Assertions, pendingMediaAssertions...)
					pendingMediaAssertions = nil
				}
				td.Steps = append(td.Steps, step)
				lastStepIndex = len(td.Steps) - 1
				stepIdx++
				pending = nil
				continue
			}
			// Plain note without media — skip it.
			continue
		}

		// Check for participant line.
		if p, ok := parseParticipant(line); ok {
			// Apply any pending config-level attributes before the first participant.
			if len(pending) > 0 {
				applyConfigAttrs(td, pending)
				pending = nil
			}
			// Check if we already have a participant with this name from config attrs.
			found := false
			for idx := range td.Participants {
				if td.Participants[idx].Name == p.Name {
					// Merge: keep config-set fields, fill in alias if present.
					if p.Alias != "" {
						td.Participants[idx].Alias = p.Alias
					}
					found = true
					break
				}
			}
			if !found {
				td.Participants = append(td.Participants, p)
			}
			continue
		}

		// Any other %% line is a Mermaid comment, arrows in it included.
		if strings.HasPrefix(line, "%%") {
			continue
		}

		// Check for message arrow.
		if step, ok := parseMessage(line); ok {
			step.Index = stepIdx
			applyStepAttrs(&step, pending, &td.Warnings)
			if currentDialog != "" {
				step.Dialog = currentDialog
			}
			td.Steps = append(td.Steps, step)
			lastStepIndex = len(td.Steps) - 1
			stepIdx++
			pending = nil
			continue
		}
	}

	// If there are pending media assertions or media attributes without a
	// closing Note, create a media step so they are not silently dropped.
	if len(pendingMediaAssertions) > 0 || hasMediaAttrs(pending) {
		step := types.Step{
			Index: stepIdx,
			Type:  types.StepTypeMedia,
		}
		if currentDialog != "" {
			step.Dialog = currentDialog
		}
		// The media attrs, actions and wait are this step's; the rest stay pending.
		var own, remaining []attribute
		for _, a := range pending {
			if a.key == "media" || strings.HasPrefix(a.key, "media.") || a.key == "action" || a.key == "wait" || a.key == "options.answer" {
				own = append(own, a)
			} else {
				remaining = append(remaining, a)
			}
		}
		applyStepAttrs(&step, own, &td.Warnings)
		pending = remaining
		if step.Media == nil {
			step.Media = &types.MediaConfig{}
		}
		if len(pendingMediaAssertions) > 0 {
			step.Media.Assertions = append(step.Media.Assertions, pendingMediaAssertions...)
		}
		// Leave From/To empty. The runner infers participants at execution time.
		td.Steps = append(td.Steps, step)
	}

	// Pending attributes no step consumed apply as config, except a step
	// annotation after the steps, which has no step below it.
	if len(td.Steps) > 0 {
		pending = slices.DeleteFunc(pending, func(a attribute) bool {
			_, step := stepAttrs[a.key]
			if step {
				td.Warnings = append(td.Warnings, fmt.Sprintf("@%s is a step annotation with no step below it; ignored", a.key))
			}
			return step
		})
	}
	if len(pending) > 0 {
		applyConfigAttrs(td, pending)
	}

	return td, nil
}

// ---------- parseAttribute ----------

// parseAttribute extracts a "%% @key value" annotation.
func parseAttribute(line string) (attribute, bool) {
	rest, ok := strings.CutPrefix(line, "%%")
	if !ok {
		return attribute{}, false
	}
	return splitAttr(rest)
}

// ---------- parseNoteAttribute ----------

// parseNoteAttribute extracts "@key value" from a Note line's text content.
func parseNoteAttribute(line string) (attribute, bool) {
	if !isNote(line) {
		return attribute{}, false
	}
	_, after, ok := strings.Cut(line, ":")
	if !ok {
		return attribute{}, false
	}
	return splitAttr(after)
}

// splitAttr reads "@key value" from text, the key running to the first
// space; false without the @.
func splitAttr(text string) (attribute, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(text), "@")
	if !ok {
		return attribute{}, false
	}
	key, value, _ := strings.Cut(rest, " ")
	return attribute{key: key, value: strings.TrimSpace(value)}, true
}

// ---------- isNote ----------

func isNote(line string) bool {
	lower := strings.ToLower(line)
	return strings.HasPrefix(lower, "note ")
}

// ---------- parseParticipant ----------

// parseParticipant parses "participant UAC" or "participant UAC as Alice".
func parseParticipant(line string) (types.Participant, bool) {
	lower := strings.ToLower(line)
	if !strings.HasPrefix(lower, "participant ") {
		return types.Participant{}, false
	}
	rest := strings.TrimSpace(line[len("participant "):])

	var p types.Participant
	if before, after, ok := strings.Cut(rest, " as "); ok {
		p.Name = strings.TrimSpace(before)
		p.Alias = strings.TrimSpace(after)
	} else {
		p.Name = rest
	}
	return p, true
}

// ---------- parseMessage ----------

// Arrow operators in order of matching priority (longest first).
var arrowOps = []struct {
	op     string
	dashed bool
}{
	{"-->>", true},
	{"->>", false},
	{"-->", true},
	{"->", false},
}

// parseMessage parses arrow lines like "UAC->>UAS: INVITE" or "UAS-->>UAC: 200 OK".
func parseMessage(line string) (types.Step, bool) {
	for _, a := range arrowOps {
		idx := strings.Index(line, a.op)
		if idx == -1 {
			continue
		}
		from := strings.TrimSpace(line[:idx])
		rest := line[idx+len(a.op):]

		// Split on colon for "To: Label".
		before, after, ok := strings.Cut(rest, ":")
		if !ok {
			// No label — just from->to.
			to := strings.TrimSpace(rest)
			return types.Step{
				From:   from,
				To:     to,
				Dashed: a.dashed,
				Type:   types.StepTypeSend,
			}, true
		}

		to := strings.TrimSpace(before)
		label := strings.TrimSpace(after)

		step := types.Step{
			From:   from,
			To:     to,
			Label:  label,
			Dashed: a.dashed,
		}

		// Determine if response or request.
		statusCode := types.ParseStatusCode(label)
		if statusCode > 0 {
			step.StatusCode = statusCode
			step.Type = types.StepTypeResponse
		} else {
			step.Method = label
			step.Type = types.StepTypeSend
		}

		return step, true
	}
	return types.Step{}, false
}

// ---------- applyConfigAttrs ----------

// configAttrs sets a test-level %% annotation on the definition.
var configAttrs = map[string]func(td *types.TestDefinition, value string){
	"name":        func(td *types.TestDefinition, v string) { td.Name = v },
	"description": func(td *types.TestDefinition, v string) { td.Description = v },
	"tags":        func(td *types.TestDefinition, v string) { td.Tags = append(td.Tags, ParseTags(v)...) },
	"timeout": func(td *types.TestDefinition, v string) {
		if d, err := time.ParseDuration(v); err == nil {
			td.Timeout = d
		}
	},
	"media.codec": func(td *types.TestDefinition, v string) {
		ensureMediaDefaults(td)
		td.MediaDefaults.Codec = v
	},
	"media.send_cn": func(td *types.TestDefinition, v string) {
		ensureMediaDefaults(td)
		if on, ok := lenientBool(v); ok {
			td.MediaDefaults.SendCN = on
		} else {
			td.Warnings = append(td.Warnings, fmt.Sprintf("unrecognized @media.send_cn value %q; expected true|false|on|off|yes|no|1|0", v))
		}
	},
	"srtp.rekey": func(td *types.TestDefinition, v string) {
		ensureMediaDefaults(td)
		if on, ok := lenientBool(v); ok {
			td.MediaDefaults.SRTPRekey = on
		} else {
			td.Warnings = append(td.Warnings, fmt.Sprintf("unrecognized @srtp.rekey value %q; expected true|false|on|off|yes|no|1|0", v))
		}
	},
	"media.sample": func(td *types.TestDefinition, v string) {
		ensureBenchmark(td)
		// NaN for a non-number, so validation rejects it rather than run at 0.
		pct, err := strconv.ParseFloat(v, 64)
		if err != nil {
			pct = math.NaN()
		}
		td.Benchmark.MediaSamplePct = &pct
	},
	"setup.run": func(td *types.TestDefinition, v string) {
		ensureSetup(td)
		td.Setup.Run = v
	},
	// The raw JSON string is kept as a single param entry.
	"setup.params": func(td *types.TestDefinition, v string) {
		ensureSetup(td)
		if td.Setup.Params == nil {
			td.Setup.Params = make(map[string]string)
		}
		td.Setup.Params["_raw"] = v
	},
	"teardown.run": func(td *types.TestDefinition, v string) {
		ensureTeardown(td)
		td.Teardown.Run = v
	},
	"teardown.params": func(td *types.TestDefinition, v string) {
		ensureTeardown(td)
		if td.Teardown.Params == nil {
			td.Teardown.Params = make(map[string]string)
		}
		td.Teardown.Params["_raw"] = v
	},
	"cps": func(td *types.TestDefinition, v string) {
		ensureBenchmark(td)
		td.Benchmark.CPS = atoi(v)
	},
	"concurrency": func(td *types.TestDefinition, v string) {
		ensureBenchmark(td)
		td.Benchmark.Concurrency = atoi(v)
	},
	"calls": func(td *types.TestDefinition, v string) {
		ensureBenchmark(td)
		td.Benchmark.Calls = atoi(v)
	},
	"duration": func(td *types.TestDefinition, v string) {
		ensureBenchmark(td)
		if d, err := time.ParseDuration(v); err == nil {
			td.Benchmark.Duration = d
		}
	},
	"pass.threshold": func(td *types.TestDefinition, v string) {
		ensureBenchmark(td)
		td.Benchmark.PassThreshold = atof(v)
	},
	// Every @tier is kept, malformed ones too: validation rejects a tier
	// missing cps/duration rather than running fewer tiers than written.
	"tier": func(td *types.TestDefinition, v string) {
		ensureBenchmark(td)
		td.Benchmark.Tiers = append(td.Benchmark.Tiers, parseTier(v))
	},
	"from": func(td *types.TestDefinition, v string) { td.From = parseGenerateConfig(v) },
	"to":   func(td *types.TestDefinition, v string) { td.To = parseGenerateConfig(v) },
	"session.refresh": func(td *types.TestDefinition, v string) {
		td.SessionRefresh = strings.ToLower(strings.TrimSpace(v))
	},
	"options.answer": func(td *types.TestDefinition, v string) {
		td.OptionsAnswer = append(td.OptionsAnswer, parseOptionsAnswer(v)...)
	},
	// `%% @capture none` disables per-test pcap recording. Any other value
	// is reserved (e.g. `@capture sip-only`) and warned about.
	"capture": func(td *types.TestDefinition, v string) {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "none", "off", "false":
			td.CaptureDisabled = true
		case "", "on", "true", "all":
			td.CaptureDisabled = false
		default:
			td.Warnings = append(td.Warnings, fmt.Sprintf("unrecognized @capture value %q; expected none|off|false|on|true|all", v))
		}
	},
}

// parseOptionsAnswer reads `[NAME=]VALUE ...`.
func parseOptionsAnswer(v string) []types.OptionsAnswer {
	var out []types.OptionsAnswer
	if strings.TrimSpace(v) == "" {
		return []types.OptionsAnswer{{}} // validate names the missing value
	}
	for f := range strings.FieldsSeq(v) {
		name, value, named := strings.Cut(f, "=")
		if !named {
			name, value = "", f
		}
		out = append(out, types.OptionsAnswer{Participant: name, Value: strings.ToLower(value)})
	}
	return out
}

// applyConfigAttrs applies test-level annotations; `participant.NAME` ones
// go to applyParticipantAttr. An unknown key, or a step annotation with no
// step below it, is warned about and ignored.
func applyConfigAttrs(td *types.TestDefinition, attrs []attribute) {
	for _, a := range attrs {
		if set, ok := configAttrs[a.key]; ok {
			set(td, a.value)
		} else if name, ok := strings.CutPrefix(a.key, "participant."); ok {
			applyParticipantAttr(td, name, a.value)
		} else if _, step := stepAttrs[a.key]; step {
			td.Warnings = append(td.Warnings, fmt.Sprintf("@%s is a step annotation with no step below it; ignored", a.key))
		} else if _, post := postStepAttrs[a.key]; post || a.key == "dialog" {
			td.Warnings = append(td.Warnings, fmt.Sprintf("@%s works as a %%%% line, not in a Note; ignored", a.key))
		} else {
			td.Warnings = append(td.Warnings, fmt.Sprintf("unknown annotation @%s; ignored", a.key))
		}
	}
}

// participantAttrs sets one key of a `participant.NAME key=value` annotation.
var participantAttrs = map[string]func(p *types.Participant, v string){
	"bind":            func(p *types.Participant, v string) { p.Bind = v },
	"advertise_sip":   func(p *types.Participant, v string) { p.AdvertiseSIP = v },
	"advertise_media": func(p *types.Participant, v string) { p.AdvertiseMedia = v },
	"transport":       func(p *types.Participant, v string) { p.Transport = v },
	"type": func(p *types.Participant, v string) {
		switch strings.ToLower(v) {
		case "dut", "passthrough":
			p.Type = types.ParticipantTypeDUT
		default:
			p.Type = types.ParticipantTypeSIP
		}
	},
	"target":             func(p *types.Participant, v string) { p.Target = v },
	"tls_insecure":       func(p *types.Participant, v string) { p.TLSInsecure = strings.ToLower(v) == "true" },
	"tls_server_name":    func(p *types.Participant, v string) { p.TLSServerName = v },
	"origin":             func(p *types.Participant, v string) { p.Origin = v },
	"domain":             func(p *types.Participant, v string) { p.Domain = v },
	"auth_user":          func(p *types.Participant, v string) { p.AuthUser = v },
	"auth_pass":          func(p *types.Participant, v string) { p.AuthPass = v },
	"media":              func(p *types.Participant, v string) { p.Media = v },
	"video":              func(p *types.Participant, v string) { p.Video = v },
	"codec":              func(p *types.Participant, v string) { p.Codec = v },
	"srtp":               func(p *types.Participant, v string) { p.SRTP = v },
	"srtp_crypto":        func(p *types.Participant, v string) { p.SRTPCrypto = v },
	"stir_cert":          func(p *types.Participant, v string) { p.STIRCertFile = v },
	"stir_key":           func(p *types.Participant, v string) { p.STIRKeyFile = v },
	"stir_cert_url":      func(p *types.Participant, v string) { p.STIRCertURL = v },
	"stir_attest":        func(p *types.Participant, v string) { p.STIRAttest = v },
	"stir_trust_anchors": func(p *types.Participant, v string) { p.STIRTrustAnchorsFile = v },
	"rtcp_mux":           func(p *types.Participant, v string) { p.RTCPMux = strictBool(v) },
	"ice":                func(p *types.Participant, v string) { p.ICE = strictBool(v) },
	"cn":                 func(p *types.Participant, v string) { p.CN = strictBool(v) },
	"send_cn":            func(p *types.Participant, v string) { p.SendCN = strictBool(v) },
	"clock_skew":         func(p *types.Participant, v string) { p.ClockSkew = strings.TrimSpace(v) },
	"rtcp":               func(p *types.Participant, v string) { p.RTCP = v }, // a setup placeholder keeps its case
	// The per-participant 100rel opt-in (RFC 3262): "100rel" goes into
	// Supported on the outbound INVITE and 200.
	"reliable100rel":  func(p *types.Participant, v string) { p.Reliable100rel = strictBool(v) },
	"reliable_100rel": func(p *types.Participant, v string) { p.Reliable100rel = strictBool(v) },
}

// applyParticipantAttr applies "bind=0.0.0.0:5060 transport=udp" key=value
// pairs to a participant, creating one if it doesn't exist.
func applyParticipantAttr(td *types.TestDefinition, name, value string) {
	// Find or create the participant.
	var p *types.Participant
	for i := range td.Participants {
		if td.Participants[i].Name == name {
			p = &td.Participants[i]
			break
		}
	}
	if p == nil {
		td.Participants = append(td.Participants, types.Participant{Name: name})
		p = &td.Participants[len(td.Participants)-1]
	}

	for _, kv := range splitKV(value) {
		if set, ok := participantAttrs[kv[0]]; ok {
			set(p, kv[1])
		} else {
			td.Warnings = append(td.Warnings, fmt.Sprintf("unknown attribute %s= on participant %s; ignored", kv[0], name))
		}
	}
}

// postStepAttrs are the %% annotations that apply to the step above them:
// each needs a step above (warned and ignored otherwise) and sets a field.
// @branch scopes the step to one early dialog of an INVITE fork group;
// @reliable marks a 1xx reliable
// (RFC 3262: RSeq and Require:100rel out, a scripted PRACK in); @retransmit
// repeats the request above, one copy after 1ms by default; @allow_illegal
// opts the step out of the RFC-legality gates for negative tests (an UPDATE
// before the first 1xx, RFC 3311 §5.1; a reliable 1xx without peer 100rel,
// RFC 3262 §3).
var postStepAttrs = map[string]func(step *types.Step, value string, warnings *[]string){
	"branch": func(step *types.Step, value string, _ *[]string) {
		step.Branch = strings.TrimSpace(value)
	},
	"reliable": func(step *types.Step, value string, warnings *[]string) {
		if !step.IsProvisional() {
			*warnings = append(*warnings, fmt.Sprintf("@reliable on step %d (status %d) is only meaningful on 1xx responses; ignored", step.Index, step.StatusCode))
			return
		}
		step.Reliable = flagOn(value)
	},
	"retransmit": func(step *types.Step, value string, warnings *[]string) {
		count, delay, err := parseRetransmit(value)
		if err != nil {
			*warnings = append(*warnings, fmt.Sprintf("@retransmit on step %d: %v; ignored", step.Index, err))
			return
		}
		step.Retransmit, step.RetransmitDelay = count, delay
	},
	"allow_illegal": func(step *types.Step, value string, _ *[]string) {
		step.AllowIllegal = flagOn(value)
	},
}

// beforeAnyStep is the warning for a post-step annotation with no step above.
func beforeAnyStep(attr attribute) string {
	if attr.value == "" {
		return fmt.Sprintf("@%s before any step; ignored", attr.key)
	}
	return fmt.Sprintf("@%s %q before any step; ignored", attr.key, attr.value)
}

// ---------- applyStepAttrs ----------

// stepAttrs sets a per-step annotation. An unrecognized value appends to
// warnings rather than failing the parse; a malformed one is dropped.
var stepAttrs = map[string]func(step *types.Step, value string, warnings *[]string){
	"timeout": func(step *types.Step, v string, _ *[]string) {
		if d, err := time.ParseDuration(v); err == nil {
			step.Timeout = d
		}
	},
	// "Name: value". A repeated name adds a row after the earlier ones.
	"header": func(step *types.Step, v string, _ *[]string) {
		if step.Headers == nil {
			step.Headers = make(map[string]string)
		}
		name, val, ok := strings.Cut(v, ":")
		if !ok {
			return
		}
		name, val = strings.TrimSpace(name), strings.TrimSpace(val)
		if prev, seen := step.Headers[name]; seen && !types.IsPseudoHeader(name) {
			val = prev + types.HeaderRowSep + val
		}
		step.Headers[name] = val
	},
	// A duration waited before the step, after its actions.
	"wait": func(step *types.Step, v string, _ *[]string) {
		step.Wait = strings.TrimSpace(v)
	},
	// How participants treat unclaimed OPTIONS from this step on.
	"options.answer": func(step *types.Step, v string, _ *[]string) {
		step.OptionsAnswer = append(step.OptionsAnswer, parseOptionsAnswer(v)...)
	},
	// "NAME [JSON]": a registered action run before the step.
	"action": func(step *types.Step, v string, _ *[]string) {
		name, params, _ := strings.Cut(strings.TrimSpace(v), " ")
		step.Actions = append(step.Actions, types.ActionCall{Name: name, Params: strings.TrimSpace(params)})
	},
	// `@body VALUE` is the structured body's content.
	"body": func(step *types.Step, v string, _ *[]string) {
		ensureStructuredBody(step)
		step.StructuredBody.Content = v
	},
	"body.type": func(step *types.Step, v string, _ *[]string) {
		ensureStructuredBody(step)
		step.StructuredBody.ContentType = v
	},
	"body.content": func(step *types.Step, v string, _ *[]string) {
		ensureStructuredBody(step)
		step.StructuredBody.Content = v
	},
	"body.file": func(step *types.Step, v string, _ *[]string) {
		ensureStructuredBody(step)
		step.StructuredBody.File = v
	},
	"body.part": func(step *types.Step, v string, _ *[]string) {
		part, ok := parseBodyPart(v)
		if !ok {
			return
		}
		ensureStructuredBody(step)
		step.StructuredBody.Parts = append(step.StructuredBody.Parts, part)
	},
	// A NOTIFY message/sipfrag body (RFC 3420 §2, RFC 5589 §7) from a SIP
	// status line such as "200 OK"; an invalid line is dropped.
	"body.sipfrag": func(step *types.Step, v string, _ *[]string) {
		line, valid := parseSipfragStatusLine(v)
		if !valid {
			return
		}
		ensureStructuredBody(step)
		step.StructuredBody.ContentType = "message/sipfrag;version=2.0"
		step.StructuredBody.Content = "SIP/2.0 " + line
	},
	"sdp.direction": func(step *types.Step, v string, _ *[]string) {
		ensureSDP(step)
		step.SDP.Direction = v
	},
	"sdp.codec": func(step *types.Step, v string, _ *[]string) {
		ensureSDP(step)
		for p := range strings.SplitSeq(v, ",") {
			if c := strings.TrimSpace(p); c != "" {
				step.SDP.Codecs = append(step.SDP.Codecs, c)
			}
		}
	},
	"sdp.mode": func(step *types.Step, v string, warnings *[]string) {
		mode := strings.ToLower(strings.TrimSpace(v))
		switch mode {
		case types.SDPModeEarly, types.SDPModeDelayed, types.SDPModeNone:
			ensureSDP(step)
			step.SDP.Mode = mode
		default:
			if warnings != nil {
				*warnings = append(*warnings, fmt.Sprintf("unrecognized @sdp.mode value %q; expected early|delayed|none", v))
			}
		}
	},
	"sdp.preview": func(step *types.Step, v string, _ *[]string) {
		ensureSDP(step)
		step.SDP.Preview = flagOn(v)
	},
	"sdp.ptime": func(step *types.Step, v string, warnings *[]string) {
		ms, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || ms <= 0 {
			if warnings != nil {
				*warnings = append(*warnings, fmt.Sprintf("invalid @sdp.ptime value %q; expected milliseconds", v))
			}
			return
		}
		ensureSDP(step)
		step.SDP.Ptime = ms
	},
	"sdp.crypto": func(step *types.Step, v string, _ *[]string) {
		ensureSDP(step)
		step.SDP.Crypto = v
	},
	"sdp.rtcp-mux": func(step *types.Step, v string, _ *[]string) {
		ensureSDP(step)
		b := strings.ToLower(strings.TrimSpace(v)) != "false"
		step.SDP.RTCPMux = &b
	},
	"media": func(step *types.Step, v string, _ *[]string) {
		ensureMedia(step)
		parseMediaShorthand(step.Media, v)
	},
	// Two forms: `@media.play <file>` plays from step.From; `@media.play
	// <participant>=<file>` names the side, and twice gives bidirectional
	// media. Both can coexist on one step. The `=` separator avoids
	// ambiguity with filenames containing spaces.
	"media.play": func(step *types.Step, v string, _ *[]string) {
		ensureMedia(step)
		if who, file, ok := strings.Cut(v, "="); ok && who != "" {
			if step.Media.PlayFiles == nil {
				step.Media.PlayFiles = make(map[string]string)
			}
			step.Media.PlayFiles[strings.TrimSpace(who)] = strings.TrimSpace(file)
		} else {
			step.Media.PlayFile = v
		}
	},
	// `@media.expect <participant>=<file>`; a value without "=" keeps no
	// file, which the validator reports.
	"media.expect": func(step *types.Step, v string, _ *[]string) {
		ensureMedia(step)
		who, file, _ := strings.Cut(v, "=")
		if step.Media.ExpectFiles == nil {
			step.Media.ExpectFiles = make(map[string]string)
		}
		step.Media.ExpectFiles[strings.TrimSpace(who)] = strings.TrimSpace(file)
	},
	// `@media.dtmf <participant>=<digits>`, sent after that side's playback;
	// a value without "=" names no participant and is dropped.
	"media.dtmf": func(step *types.Step, v string, _ *[]string) {
		ensureMedia(step)
		if who, digits, ok := strings.Cut(v, "="); ok && who != "" {
			if step.Media.DTMF == nil {
				step.Media.DTMF = make(map[string]string)
			}
			step.Media.DTMF[strings.TrimSpace(who)] = strings.TrimSpace(digits)
		}
	},
	"media.verify": func(step *types.Step, v string, _ *[]string) {
		ensureMedia(step)
		step.Media.Verify = types.MediaVerify(v)
	},
	"media.echoMode": func(step *types.Step, v string, _ *[]string) {
		ensureMedia(step)
		enabled := false
		if res, err := strconv.ParseBool(v); err == nil {
			enabled = res
		}
		step.Media.EchoMode = enabled
	},
	"media.playCount": func(step *types.Step, v string, _ *[]string) {
		ensureMedia(step)
		if c, err := strconv.ParseUint(v, 10, 64); err == nil {
			step.Media.PlayCount = c
		}
	},
	"media.playGap": func(step *types.Step, v string, _ *[]string) {
		ensureMedia(step)
		step.Media.PlayGap = strings.TrimSpace(v)
	},
	"media.playBurst": func(step *types.Step, v string, _ *[]string) {
		ensureMedia(step)
		step.Media.PlayBurst = strings.TrimSpace(v)
	},
	"media.playLate": func(step *types.Step, v string, _ *[]string) {
		ensureMedia(step)
		step.Media.PlayLate = strings.TrimSpace(v)
	},
	"media.verifyMin": func(step *types.Step, v string, _ *[]string) {
		ensureMedia(step)
		step.Media.VerifyMin = strings.TrimSpace(v)
	},
}

// applyStepAttrs applies per-step attributes to a step. An unknown key, or
// a test-level annotation placed after the participants, is warned about
// and ignored.
func applyStepAttrs(step *types.Step, attrs []attribute, warnings *[]string) {
	for _, a := range attrs {
		if set, ok := stepAttrs[a.key]; ok {
			set(step, a.value, warnings)
		} else if warnings == nil {
			continue
		} else if _, cfg := configAttrs[a.key]; cfg || strings.HasPrefix(a.key, "participant.") {
			*warnings = append(*warnings, fmt.Sprintf("@%s is a test-level annotation and belongs before the participants; ignored on step %d", a.key, step.Index))
		} else if _, post := postStepAttrs[a.key]; post || a.key == "dialog" {
			*warnings = append(*warnings, fmt.Sprintf("@%s works as a %%%% line, not in a Note; ignored on step %d", a.key, step.Index))
		} else {
			*warnings = append(*warnings, fmt.Sprintf("unknown annotation @%s; ignored", a.key))
		}
	}
}

// ---------- parseMediaShorthand ----------

// parseMediaShorthand parses "sendrecv 5s" into direction and duration.
func parseMediaShorthand(mc *types.MediaConfig, value string) {
	parts := strings.Fields(value)
	if len(parts) >= 1 {
		mc.Direction = types.MediaDirection(parts[0])
	}
	if len(parts) >= 2 {
		if d, err := time.ParseDuration(parts[1]); err == nil {
			mc.Duration = d
		}
	}
}

// ---------- Note helpers ----------

// hasMediaAttrs returns true if any pending attribute is media-related.
func hasMediaAttrs(attrs []attribute) bool {
	for _, a := range attrs {
		if a.key == "media" || strings.HasPrefix(a.key, "media.") {
			return true
		}
	}
	return false
}

// extractNoteText extracts the display text from a Note line.
// e.g. "Note over UAC,UAS: RTP Media" -> "RTP Media"
func extractNoteText(line string) string {
	_, after, ok := strings.Cut(line, ":")
	if !ok {
		return ""
	}
	return strings.TrimSpace(after)
}

// extractNoteParticipants extracts participant names from a Note line.
// e.g. "Note over UAC,UAS: text" -> ("UAC", "UAS")
// "Note right of UAC: text" -> ("UAC", "")
func extractNoteParticipants(line string) (string, string) {
	before, _, ok := strings.Cut(line, ":")
	if !ok {
		return "", ""
	}
	prefix := strings.TrimSpace(before)
	// Remove "Note" prefix.
	prefix = strings.TrimSpace(prefix[4:])

	lower := strings.ToLower(prefix)
	if strings.HasPrefix(lower, "over ") {
		rest := strings.TrimSpace(prefix[5:])
		parts := strings.SplitN(rest, ",", 2)
		if len(parts) == 2 {
			return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		}
		return strings.TrimSpace(parts[0]), ""
	}
	// "right of X" or "left of X"
	if strings.HasPrefix(lower, "right of ") {
		return strings.TrimSpace(prefix[9:]), ""
	}
	if strings.HasPrefix(lower, "left of ") {
		return strings.TrimSpace(prefix[8:]), ""
	}
	return "", ""
}

// ---------- helpers ----------

// ---------- parseAssertAnnotation ----------

// parseAssertAnnotation parses an assert.* key and its value into an AssertRule.
// Supported forms:
//
//	assert.header Contact present
//	assert.header Contact matches *.example.com
//	assert.allow contains REFER, NOTIFY
//	assert.sdp.crypto AES_CM_128_HMAC_SHA1_80
//	assert.sdp.rtcp-mux present
//	assert.sdp.codec absent G729
//	assert.sdp.direction sendrecv
//	assert.body.type equals message/sipfrag
//	assert.body.content contains 200 OK
func parseAssertAnnotation(key, value string) (types.AssertRule, bool) {
	rest := strings.TrimPrefix(key, "assert.")
	op, val := parseAssertOpValue(value)
	// excludes is an operator only where a name list takes it.
	if v, ok := strings.CutPrefix(value, "excludes "); ok && rest == "tls.cert_names" {
		op, val = types.AssertExcludes, v
	}
	switch {
	case rest == "body.part":
		return parseBodyPartAssert(value)
	case rest == "body":
		// The whole body, as the README documents it.
		return types.AssertRule{Domain: types.AssertBody, Subject: "content", Operator: op, Value: val}, true
	case rest == "header":
		// SUBJECT OP [VALUE]: the subject is the header name.
		parts := strings.Fields(value)
		if len(parts) < 2 {
			return types.AssertRule{}, false
		}
		return types.AssertRule{Domain: types.AssertHeader, Subject: parts[0], Operator: types.AssertOp(parts[1]), Value: strings.Join(parts[2:], " ")}, true
	case rest == "allow":
		return types.AssertRule{Domain: types.AssertAllow, Operator: op, Value: val}, true
	case rest == "ruri" || strings.HasPrefix(rest, "ruri."):
		return types.AssertRule{Domain: types.AssertRURI, Subject: "Request-URI" + strings.TrimPrefix(rest, "ruri"), Operator: op, Value: val}, true
	case rest == "reason":
		return types.AssertRule{Domain: types.AssertReason, Subject: types.ReasonPhrase, Operator: op, Value: val}, true
	case rest == "copies":
		// N, count N or range >=N / LO-HI.
		op, val := parseAssertOpValue(strings.TrimSpace(value))
		return types.AssertRule{Domain: types.AssertCopies, Operator: op, Value: strings.TrimSpace(val)}, true
	case rest == "sdp.origin":
		// OP: same and next are operators here and nowhere else, so
		// `@assert.body same as before` keeps its equals value.
		first, val, _ := strings.Cut(strings.TrimSpace(value), " ")
		return types.AssertRule{Domain: types.AssertSDP, Subject: "origin", Operator: types.AssertOp(first), Value: strings.TrimSpace(val)}, true
	}
	for _, d := range assertDomains {
		if subject, ok := strings.CutPrefix(rest, d.prefix); ok {
			return types.AssertRule{Domain: d.domain, Subject: subject, Operator: op, Value: val}, true
		}
	}
	return types.AssertRule{}, false
}

// assertDomains are the @assert.PREFIX.SUBJECT keys: the prefix names the
// domain, what follows it the subject.
var assertDomains = []struct {
	prefix string
	domain types.AssertDomain
}{
	{"sdp.", types.AssertSDP}, {"body.", types.AssertBody}, {"tls.", types.AssertTLS},
	{"ice.", types.AssertICE}, {"identity.", types.AssertIdentity},
}

// parseAssertOpValue parses a value string into operator and value.
// If the first word is a known operator, it splits there.
// For SDP fields like "crypto AES_CM_128..." where the value is just a value,
// it defaults to equals.
func parseAssertOpValue(value string) (types.AssertOp, string) {
	first, rest, _ := strings.Cut(value, " ")
	if op := types.AssertOp(first); slices.Contains(knownOps, op) {
		return op, rest
	}
	// Not a known operator — treat entire value as the assertion value with equals.
	return types.AssertEquals, value
}

// knownOps are the operators an assertion value may start with.
var knownOps = []types.AssertOp{
	types.AssertPresent, types.AssertAbsent, types.AssertMatches, types.AssertContains,
	types.AssertEquals, types.AssertFormat, types.AssertStable, types.AssertRange, types.AssertCount,
}

// ---------- parseMediaAssertAnnotation ----------

// parseMediaAssertAnnotation parses an @assert.media value into a MediaAssertRule.
// Forms:
//
//	UAC srtp=sdes crypto=AES_CM_128_HMAC_SHA1_80  -> properties
//	both bidirectional ssrc_stable                  -> checks
func parseMediaAssertAnnotation(value string) (types.MediaAssertRule, bool) {
	fields := strings.Fields(value)
	if len(fields) < 2 {
		return types.MediaAssertRule{}, false
	}

	rule := types.MediaAssertRule{
		Participant: fields[0],
		Properties:  make(map[string]string),
	}

	for _, f := range fields[1:] {
		if before, after, ok := strings.Cut(f, "="); ok {
			rule.Properties[before] = after
		} else {
			rule.Checks = append(rule.Checks, f)
		}
	}

	return rule, true
}

// parseTier parses one `@tier cps=1000 concurrency=10000 duration=60s` line
// into a RampTier. Missing/invalid cps or duration leave the field zero, which
// validation rejects (benchmark_tier) — the tier is never silently dropped.
func parseTier(value string) types.RampTier {
	var t types.RampTier
	for field := range strings.FieldsSeq(value) {
		k, v, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		switch k {
		case "cps":
			// strict parse: a present-but-malformed value stays 0 (not the
			// lenient atoi's 0-coercion) so validation rejects it.
			if n, err := strconv.Atoi(v); err == nil {
				t.CPS = n
			}
		case "concurrency":
			if n, err := strconv.Atoi(v); err == nil {
				t.Concurrency = n
			} else {
				t.Concurrency = -1 // present but malformed → rejected as negative
			}
		case "duration":
			if d, err := time.ParseDuration(v); err == nil {
				t.Duration = d
			}
		}
	}
	return t
}

// ---------- parseGenerateConfig ----------

// parseGenerateConfig parses "random +1NXXNXXXXXX" or "file path.csv" into GenerateConfig.
func parseGenerateConfig(value string) *types.GenerateConfig {
	parts := strings.SplitN(value, " ", 2)
	if len(parts) < 2 {
		return nil
	}
	gc := &types.GenerateConfig{}
	switch parts[0] {
	case "random":
		gc.Type = types.GenerateRandom
		gc.Pattern = parts[1]
	case "file":
		gc.Type = types.GenerateFile
		gc.File = parts[1]
	default:
		return nil
	}
	return gc
}

// ---------- ensure helpers ----------

func ensureMediaDefaults(td *types.TestDefinition) {
	if td.MediaDefaults == nil {
		td.MediaDefaults = &types.MediaDefaults{}
	}
}

func ensureSetup(td *types.TestDefinition) {
	if td.Setup == nil {
		td.Setup = &types.SetupConfig{}
	}
}

func ensureTeardown(td *types.TestDefinition) {
	if td.Teardown == nil {
		td.Teardown = &types.SetupConfig{}
	}
}

func ensureBenchmark(td *types.TestDefinition) {
	if td.Benchmark == nil {
		td.Benchmark = &types.BenchmarkConfig{}
	}
}

func ensureMedia(step *types.Step) {
	if step.Media == nil {
		step.Media = &types.MediaConfig{}
	}
}

func ensureSDP(step *types.Step) {
	if step.SDP == nil {
		step.SDP = &types.SDPConfig{}
	}
}

// flagOn reads a presence flag: no value, true or 1 turns it on.
func flagOn(value string) bool {
	v := strings.ToLower(strings.TrimSpace(value))
	return v == "" || v == "true" || v == "1"
}

// strictBool reads a participant flag: true or 1 turns it on, any other
// value leaves it off.
func strictBool(value string) bool {
	return strings.EqualFold(value, "true") || value == "1"
}

// lenientBool reads a scenario-wide switch: true, 1, on and yes turn it on;
// false, 0, off, no and no value turn it off; ok is false for any other
// spelling.
func lenientBool(value string) (on, ok bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "on", "yes":
		return true, true
	case "false", "0", "off", "no", "":
		return false, true
	}
	return false, false
}

// ParseTags splits a comma-separated tag list, blanks dropped.
func ParseTags(s string) []string {
	var tags []string
	for _, t := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' }) {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, t)
		}
	}
	return tags
}

// parseEvery parses "[at=PARTICIPANT] FILTER header SUBJECT OP VALUE" or
// "[at=PARTICIPANT] FILTER ruri[.PART] OP VALUE".
func parseEvery(value string) (types.EveryAssertion, bool) {
	f := strings.Fields(value)
	var e types.EveryAssertion
	if len(f) > 0 && strings.HasPrefix(f[0], "at=") {
		e.At, f = strings.TrimPrefix(f[0], "at="), f[1:]
	}
	if len(f) < 3 {
		return e, false
	}
	e.Filter = strings.Split(f[0], ",")
	domain := f[1]
	if domain != "header" && domain != "ruri" && !strings.HasPrefix(domain, "ruri.") {
		return e, false
	}
	rule, ok := parseAssertAnnotation("assert."+domain, strings.Join(f[2:], " "))
	e.Rule = rule
	return e, ok
}

// parseBodyPart parses "@body.part CONTENT-TYPE [generated] [file=X]
// [cid=Y] [disposition=Z]" into one multipart part.
func parseBodyPart(value string) (types.BodyPart, bool) {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return types.BodyPart{}, false
	}

	part := types.BodyPart{ContentType: fields[0]}
	for _, f := range fields[1:] {
		k, v, isPair := strings.Cut(f, "=")
		if !isPair {
			if f == "generated" {
				part.Generated = true
			}
			continue
		}
		switch k {
		case "file":
			part.File = v
		case "cid":
			part.CID = v
		case "disposition":
			part.Disposition = v
		}
	}
	return part, true
}

// parseBodyPartAssert parses "@assert.body.part SELECTOR [header NAME]
// OP [VALUE]". Subject is "content", or "header:NAME" for a part header.
func parseBodyPartAssert(value string) (types.AssertRule, bool) {
	fields := strings.Fields(value)
	if len(fields) < 2 {
		return types.AssertRule{}, false
	}

	rule := types.AssertRule{
		Domain:   types.AssertBody,
		Selector: fields[0],
		Subject:  "content",
	}

	opStart := 1
	if fields[1] == "header" {
		if len(fields) < 4 {
			return types.AssertRule{}, false
		}
		rule.Subject = "header:" + fields[2]
		opStart = 3
	}

	rule.Operator, rule.Value = parseAssertOpValue(strings.Join(fields[opStart:], " "))
	return rule, true
}

func ensureStructuredBody(step *types.Step) {
	if step.StructuredBody == nil {
		step.StructuredBody = &types.BodyConfig{}
	}
}

// splitKV splits "key1=val1 key2=val2" into a slice of [key, value] pairs.
func splitKV(s string) [][2]string {
	var result [][2]string
	fields := strings.FieldsSeq(s)
	for f := range fields {
		before, after, ok := strings.Cut(f, "=")
		if !ok {
			continue
		}
		result = append(result, [2]string{before, after})
	}
	return result
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func atof(s string) float64 {
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

// parseSipfragStatusLine validates and trims a @body.sipfrag value.
// Acceptable: "<code> <reason>" where code is a 3-digit SIP status
// and reason is non-empty. Returns the trimmed line and true on
// success, "" and false otherwise (RFC 3420, RFC 5589).
func parseSipfragStatusLine(v string) (string, bool) {
	line := strings.TrimSpace(v)
	sp := strings.IndexByte(line, ' ')
	if sp != 3 {
		return "", false
	}
	codeStr := line[:sp]
	for _, r := range codeStr {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	reason := strings.TrimSpace(line[sp+1:])
	if reason == "" {
		return "", false
	}
	return line, true
}

// parseRetransmit reads `[count=N] [delay=D]`: count defaults to 1, delay to
// 1ms.
func parseRetransmit(value string) (int, time.Duration, error) {
	count, delay := 1, time.Millisecond
	for field := range strings.FieldsSeq(value) {
		k, v, ok := strings.Cut(field, "=")
		if !ok {
			return 0, 0, fmt.Errorf("expected count=N or delay=D, got %q", field)
		}
		switch k {
		case "count":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return 0, 0, fmt.Errorf("count must be a positive integer, got %q", v)
			}
			count = n
		case "delay":
			d, err := time.ParseDuration(v)
			if err != nil || d < 0 {
				return 0, 0, fmt.Errorf("delay must be a duration, got %q", v)
			}
			delay = d
		default:
			return 0, 0, fmt.Errorf("unknown parameter %q", k)
		}
	}
	return count, delay, nil
}
