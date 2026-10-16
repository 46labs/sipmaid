// Package parser reads Mermaid sequenceDiagram blocks (optionally wrapped
// in Markdown fenced code blocks) and produces a types.TestDefinition AST.
package parser

import (
	"errors"
	"fmt"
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
		return "", fmt.Errorf("no content after mermaid fence")
	}
	contentStart += nlIdx + 1

	// Find the closing ```.
	endIdx := strings.Index(input[contentStart:], fenceEnd)
	if endIdx == -1 {
		return "", fmt.Errorf("no closing ``` found")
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

	for i := 0; i < len(lines); i++ {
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
			// CSeq override (post-message): attach to the most
			// recent step. @cseq is a receive-side validation
			// override only — it does not alter what the test
			// sends, it only changes what the validator accepts.
			if attr.key == "cseq" {
				if lastStepIndex < 0 {
					td.Warnings = append(td.Warnings, fmt.Sprintf("@cseq %q before any step; ignored", attr.value))
					continue
				}
				applyCSeqOverride(&td.Steps[lastStepIndex], attr.value, &td.Warnings)
				continue
			}
			// Branch label (post-message): scopes the step to one early
			// dialog in an INVITE fork group. Post-step, not carry-forward.
			if attr.key == "branch" {
				if lastStepIndex < 0 {
					td.Warnings = append(td.Warnings, fmt.Sprintf("@branch %q before any step; ignored", attr.value))
					continue
				}
				td.Steps[lastStepIndex].Branch = strings.TrimSpace(attr.value)
				continue
			}
			// Reliable provisional (cluster 2 M4 — post-step). Marks
			// a 1xx response step as reliable per RFC 3262: the
			// sender adds RSeq + Require:100rel; the receiver
			// queues a PRACK confirmation (scripted explicitly).
			if attr.key == "reliable" {
				if lastStepIndex < 0 {
					td.Warnings = append(td.Warnings, "@reliable before any step; ignored")
					continue
				}
				step := &td.Steps[lastStepIndex]
				if !step.IsProvisional() {
					td.Warnings = append(td.Warnings, fmt.Sprintf("@reliable on step %d (status %d) is only meaningful on 1xx responses; ignored", step.Index, step.StatusCode))
					continue
				}
				step.Reliable = flagOn(attr.value)
				continue
			}
			// @retransmit [count=N] [delay=D] (post-step): exact copies of
			// the request above, defaults one copy after 1ms.
			if attr.key == "retransmit" {
				if lastStepIndex < 0 {
					td.Warnings = append(td.Warnings, "@retransmit before any step; ignored")
					continue
				}
				count, delay, err := parseRetransmit(attr.value)
				if err != nil {
					td.Warnings = append(td.Warnings, fmt.Sprintf("@retransmit on step %d: %v; ignored", td.Steps[lastStepIndex].Index, err))
					continue
				}
				td.Steps[lastStepIndex].Retransmit = count
				td.Steps[lastStepIndex].RetransmitDelay = delay
				continue
			}
			// Codex v2 MEDIUM 6: @allow_illegal opts a step out of the
			// runtime's RFC-legality gates so negative scenarios can
			// put an illegal message on the wire and assert the peer
			// reject path. Affects outbound UPDATE pre-1xx (RFC 3311
			// §5.1) and @reliable 1xx without peer 100rel (RFC 3262 §3).
			if attr.key == "allow_illegal" {
				if lastStepIndex < 0 {
					td.Warnings = append(td.Warnings, "@allow_illegal before any step; ignored")
					continue
				}
				td.Steps[lastStepIndex].AllowIllegal = flagOn(attr.value)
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
		if hasMediaAttrs(pending) {
			applyStepAttrs(&step, pending, &td.Warnings)
			// Remove consumed media attrs from pending.
			var remaining []attribute
			for _, a := range pending {
				if a.key != "media" && !strings.HasPrefix(a.key, "media.") {
					remaining = append(remaining, a)
				}
			}
			pending = remaining
		}
		if step.Media == nil {
			step.Media = &types.MediaConfig{}
		}
		if len(pendingMediaAssertions) > 0 {
			step.Media.Assertions = append(step.Media.Assertions, pendingMediaAssertions...)
		}
		// Leave From/To empty. The runner infers participants at execution time.
		td.Steps = append(td.Steps, step)
	}

	// If there are still pending attributes and no steps/participants consumed
	// them, apply as config.
	if len(pending) > 0 {
		applyConfigAttrs(td, pending)
	}

	return td, nil
}

// ---------- parseAttribute ----------

// parseAttribute extracts a "%% @key value" annotation.
func parseAttribute(line string) (attribute, bool) {
	if !strings.HasPrefix(line, "%%") {
		return attribute{}, false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(line, "%%"))
	if !strings.HasPrefix(rest, "@") {
		return attribute{}, false
	}
	rest = rest[1:] // strip @
	parts := strings.SplitN(rest, " ", 2)
	key := parts[0]
	value := ""
	if len(parts) > 1 {
		value = strings.TrimSpace(parts[1])
	}
	return attribute{key: key, value: value}, true
}

// ---------- parseNoteAttribute ----------

// parseNoteAttribute extracts "@key value" from a Note line's text content.
func parseNoteAttribute(line string) (attribute, bool) {
	if !isNote(line) {
		return attribute{}, false
	}
	// Extract text after the colon.
	colonIdx := strings.Index(line, ":")
	if colonIdx == -1 {
		return attribute{}, false
	}
	text := strings.TrimSpace(line[colonIdx+1:])
	if !strings.HasPrefix(text, "@") {
		return attribute{}, false
	}
	text = text[1:] // strip @
	parts := strings.SplitN(text, " ", 2)
	key := parts[0]
	value := ""
	if len(parts) > 1 {
		value = strings.TrimSpace(parts[1])
	}
	return attribute{key: key, value: value}, true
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
	if idx := strings.Index(rest, " as "); idx != -1 {
		p.Name = strings.TrimSpace(rest[:idx])
		p.Alias = strings.TrimSpace(rest[idx+4:])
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
		colonIdx := strings.Index(rest, ":")
		if colonIdx == -1 {
			// No label — just from->to.
			to := strings.TrimSpace(rest)
			return types.Step{
				From:   from,
				To:     to,
				Dashed: a.dashed,
				Type:   types.StepTypeSend,
			}, true
		}

		to := strings.TrimSpace(rest[:colonIdx])
		label := strings.TrimSpace(rest[colonIdx+1:])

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

// applyConfigAttrs applies test-level attributes to the TestDefinition.
func applyConfigAttrs(td *types.TestDefinition, attrs []attribute) {
	for _, a := range attrs {
		switch a.key {
		case "name":
			td.Name = a.value
		case "description":
			td.Description = a.value
		case "tags":
			parts := strings.Split(a.value, ",")
			for _, p := range parts {
				tag := strings.TrimSpace(p)
				if tag != "" {
					td.Tags = append(td.Tags, tag)
				}
			}
		case "timeout":
			if d, err := time.ParseDuration(a.value); err == nil {
				td.Timeout = d
			}
		case "media.codec":
			ensureMediaDefaults(td)
			td.MediaDefaults.Codec = a.value
		case "media.sample_rate":
			ensureMediaDefaults(td)
			td.MediaDefaults.SampleRate = atoi(a.value)
		case "media.send_cn":
			ensureMediaDefaults(td)
			v := strings.ToLower(strings.TrimSpace(a.value))
			switch v {
			case "true", "1", "on", "yes":
				td.MediaDefaults.SendCN = true
			case "false", "0", "off", "no", "":
				td.MediaDefaults.SendCN = false
			default:
				td.Warnings = append(td.Warnings, fmt.Sprintf("unrecognized @media.send_cn value %q; expected true|false|on|off|yes|no|1|0", a.value))
			}
		case "srtp.rekey":
			ensureMediaDefaults(td)
			switch strings.ToLower(strings.TrimSpace(a.value)) {
			case "true", "1", "on", "yes":
				td.MediaDefaults.SRTPRekey = true
			case "false", "0", "off", "no", "":
				td.MediaDefaults.SRTPRekey = false
			default:
				td.Warnings = append(td.Warnings, fmt.Sprintf("unrecognized @srtp.rekey value %q; expected true|false|on|off|yes|no|1|0", a.value))
			}
		case "media.sample":
			ensureBenchmark(td)
			td.Benchmark.MediaSamplePct = atof(a.value)
		case "setup.run":
			ensureSetup(td)
			td.Setup.Run = a.value
		case "setup.params":
			ensureSetup(td)
			if td.Setup.Params == nil {
				td.Setup.Params = make(map[string]string)
			}
			// Store the raw JSON string as a single param entry.
			td.Setup.Params["_raw"] = a.value
		case "teardown.run":
			ensureTeardown(td)
			td.Teardown.Run = a.value
		case "teardown.params":
			ensureTeardown(td)
			if td.Teardown.Params == nil {
				td.Teardown.Params = make(map[string]string)
			}
			td.Teardown.Params["_raw"] = a.value
		case "cps":
			ensureBenchmark(td)
			td.Benchmark.CPS = atoi(a.value)
		case "concurrency":
			ensureBenchmark(td)
			td.Benchmark.Concurrency = atoi(a.value)
		case "calls":
			ensureBenchmark(td)
			td.Benchmark.Calls = atoi(a.value)
		case "duration":
			ensureBenchmark(td)
			if d, err := time.ParseDuration(a.value); err == nil {
				td.Benchmark.Duration = d
			}
		case "ramp":
			ensureBenchmark(td)
			td.Benchmark.RampUp = parseRamp(a.value)
		case "call.duration":
			ensureBenchmark(td)
			td.Benchmark.CallDuration = parseDurationRange(a.value)
		case "pass.threshold":
			ensureBenchmark(td)
			td.Benchmark.PassThreshold = atof(a.value)
		case "tier":
			ensureBenchmark(td)
			// Append every @tier, even malformed ones — validation rejects a
			// tier missing cps/duration rather than silently dropping the line
			// (which would run fewer tiers than the author wrote).
			td.Benchmark.Tiers = append(td.Benchmark.Tiers, parseTier(a.value))
		case "from":
			td.From = parseGenerateConfig(a.value)
		case "to":
			td.To = parseGenerateConfig(a.value)
		case "session.refresh":
			td.SessionRefresh = strings.ToLower(strings.TrimSpace(a.value))
		case "capture":
			// `%% @capture none` disables per-test pcap recording.
			// Any other non-empty value is reserved for future
			// granularity (e.g. `@capture sip-only`) and currently
			// warned about so authors don't silently misconfigure.
			v := strings.ToLower(strings.TrimSpace(a.value))
			switch v {
			case "none", "off", "false":
				td.CaptureDisabled = true
			case "", "on", "true", "all":
				td.CaptureDisabled = false
			default:
				td.Warnings = append(td.Warnings, fmt.Sprintf("unrecognized @capture value %q; expected none|off|false|on|true|all", a.value))
			}
		default:
			// Check for participant config: participant.NAME key=value...
			if strings.HasPrefix(a.key, "participant.") {
				name := strings.TrimPrefix(a.key, "participant.")
				applyParticipantAttr(td, name, a.value)
			}
		}
	}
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

	kvs := splitKV(value)
	for _, kv := range kvs {
		k, v := kv[0], kv[1]
		switch k {
		case "bind":
			p.Bind = v
		case "advertise_sip":
			p.AdvertiseSIP = v
		case "advertise_media":
			p.AdvertiseMedia = v
		case "transport":
			p.Transport = v
		case "type":
			switch strings.ToLower(v) {
			case "dut", "passthrough":
				p.Type = types.ParticipantTypeDUT
			default:
				p.Type = types.ParticipantTypeSIP
			}
		case "target":
			p.Target = v
		case "tls_insecure":
			p.TLSInsecure = strings.ToLower(v) == "true"
		case "tls_server_name":
			p.TLSServerName = v
		case "origin":
			p.Origin = v
		case "domain":
			p.Domain = v
		case "auth_user":
			p.AuthUser = v
		case "auth_pass":
			p.AuthPass = v
		case "media":
			p.Media = v
		case "video":
			p.Video = v
		case "codec":
			p.Codec = v
		case "srtp":
			p.SRTP = v
		case "srtp_crypto":
			p.SRTPCrypto = v
		case "stir_cert":
			p.STIRCertFile = v
		case "stir_key":
			p.STIRKeyFile = v
		case "stir_cert_url":
			p.STIRCertURL = v
		case "stir_attest":
			p.STIRAttest = strings.ToUpper(v)
		case "stir_trust_anchors":
			p.STIRTrustAnchorsFile = v
		case "rtcp_mux":
			p.RTCPMux = strings.EqualFold(v, "true") || v == "1"
		case "cn":
			p.CN = strings.EqualFold(v, "true") || v == "1"
		case "rtcp":
			p.RTCP = v // a setup placeholder keeps its case
		case "reliable100rel", "reliable_100rel":
			// Cluster 2 M4: per-participant 100rel opt-in. Renders
			// "100rel" into Supported header on outbound INVITE/200
			// (RFC 3262). Acceptable values: "true"/"false" or "1"/"0".
			// Codex v1 MEDIUM 6: track explicit-set so CarrierProfile
			// teams/zoom force-true does NOT override an explicit
			// false.
			p.Reliable100rel = strings.ToLower(v) == "true" || v == "1"
			p.Reliable100relSet = true
		case "carrier_profile", "profile":
			// Cluster 2 M5: carrier-empirical defaults. Resolved at
			// Diago.Start via Participant.ApplyCarrierProfile.
			p.CarrierProfile = strings.ToLower(v)
		}
	}
}

// applyCSeqOverride handles the `@cseq <method>` / `@cseq skip`
// annotation. Trims whitespace, normalizes "skip" case-insensitively,
// warns on malformed input (bare/whitespace value), warns on a
// duplicate annotation (last-write-wins), and warns when applied to
// a request step (sender-side override is not supported in this
// release).
func applyCSeqOverride(step *types.Step, raw string, warnings *[]string) {
	v := strings.TrimSpace(raw)
	if v == "" {
		*warnings = append(*warnings, "@cseq with no value; ignored")
		return
	}
	if strings.EqualFold(v, "skip") {
		v = "skip"
	}
	if step.CSeqOverride != "" {
		*warnings = append(*warnings, fmt.Sprintf("duplicate @cseq annotation on step %d; using the last value %q", step.Index, v))
	}
	step.CSeqOverride = v
	if step.Type == types.StepTypeSend {
		// CSeq validation only runs on response steps. An @cseq
		// annotation on an outbound request step is recorded for
		// forward compatibility but has no v1 effect — warn so the
		// scenario author knows their intent is not honored.
		*warnings = append(*warnings, fmt.Sprintf("@cseq %q on request step %d: CSeq validation only runs on response steps; this override has no effect in this release", v, step.Index))
	}
}

// ---------- applyStepAttrs ----------

// applyStepAttrs applies per-step attributes to a step. Unrecognized
// values append to warnings rather than failing the parse.
func applyStepAttrs(step *types.Step, attrs []attribute, warnings *[]string) {
	for _, a := range attrs {
		switch a.key {
		case "timeout":
			if d, err := time.ParseDuration(a.value); err == nil {
				step.Timeout = d
			}
		case "header":
			if step.Headers == nil {
				step.Headers = make(map[string]string)
			}
			// Header value format: "Name: value"
			colonIdx := strings.Index(a.value, ":")
			if colonIdx != -1 {
				hName := strings.TrimSpace(a.value[:colonIdx])
				hVal := strings.TrimSpace(a.value[colonIdx+1:])
				step.Headers[hName] = hVal
			}
		case "body":
			step.Body = a.value
		case "body_type":
			step.BodyType = a.value
		case "body.type":
			ensureStructuredBody(step)
			step.StructuredBody.ContentType = a.value
		case "body.content":
			ensureStructuredBody(step)
			step.StructuredBody.Content = a.value
		case "body.file":
			ensureStructuredBody(step)
			step.StructuredBody.File = a.value
		case "body.part":
			part, ok := parseBodyPart(a.value)
			if !ok {
				continue
			}
			ensureStructuredBody(step)
			step.StructuredBody.Parts = append(step.StructuredBody.Parts, part)
		case "body.sipfrag":
			// Cluster 3 M4: NOTIFY message/sipfrag body builder per
			// RFC 3420 §2 + RFC 5589 §7. Annotation value is the
			// SIP status line (e.g. "100 Trying", "200 OK"). Parser
			// validates "\d{3} .+" and emits ContentType
			// message/sipfrag;version=2.0 + body "SIP/2.0 <line>".
			// Invalid lines are silently dropped here (matches
			// neighboring cases); the runner-side will emit no body
			// rather than the wrong one.
			line, valid := parseSipfragStatusLine(a.value)
			if !valid {
				continue
			}
			ensureStructuredBody(step)
			step.StructuredBody.ContentType = "message/sipfrag;version=2.0"
			step.StructuredBody.Content = "SIP/2.0 " + line
		case "sdp.direction":
			ensureSDP(step)
			step.SDP.Direction = a.value
		case "sdp.codec":
			ensureSDP(step)
			parts := strings.Split(a.value, ",")
			for _, p := range parts {
				c := strings.TrimSpace(p)
				if c != "" {
					step.SDP.Codecs = append(step.SDP.Codecs, c)
				}
			}
		case "sdp.mode":
			mode := strings.ToLower(strings.TrimSpace(a.value))
			switch mode {
			case types.SDPModeEarly, types.SDPModeDelayed, types.SDPModeNone:
				ensureSDP(step)
				step.SDP.Mode = mode
			default:
				if warnings != nil {
					*warnings = append(*warnings, fmt.Sprintf("unrecognized @sdp.mode value %q; expected early|delayed|none", a.value))
				}
			}
		case "sdp.preview":
			ensureSDP(step)
			step.SDP.Preview = flagOn(a.value)
		case "sdp.crypto":
			ensureSDP(step)
			step.SDP.Crypto = a.value
		case "sdp.rtcp-mux":
			ensureSDP(step)
			val := strings.ToLower(strings.TrimSpace(a.value))
			b := val != "false"
			step.SDP.RTCPMux = &b
		case "media":
			ensureMedia(step)
			parseMediaShorthand(step.Media, a.value)
		case "media.play":
			ensureMedia(step)
			// Two accepted forms:
			//   @media.play <file>                  — legacy single file, plays from step.From
			//   @media.play <participant>=<file>    — explicit participant
			// The latter enables bidirectional media when used twice (one
			// per side). Both forms can coexist on the same step. The `=`
			// separator avoids ambiguity with filenames containing spaces.
			if i := strings.Index(a.value, "="); i > 0 {
				if step.Media.PlayFiles == nil {
					step.Media.PlayFiles = make(map[string]string)
				}
				step.Media.PlayFiles[strings.TrimSpace(a.value[:i])] = strings.TrimSpace(a.value[i+1:])
			} else {
				step.Media.PlayFile = a.value
			}
		case "media.dtmf":
			// @media.dtmf <participant>=<digits>: sent after that side's playback.
			ensureMedia(step)
			if i := strings.Index(a.value, "="); i > 0 {
				if step.Media.DTMF == nil {
					step.Media.DTMF = make(map[string]string)
				}
				step.Media.DTMF[strings.TrimSpace(a.value[:i])] = strings.TrimSpace(a.value[i+1:])
			}
			// A value without "=" names no participant and is dropped, like
			// any other malformed attribute.
		case "media.verify":
			ensureMedia(step)
			step.Media.Verify = types.MediaVerify(a.value)
		case "media.echoMode":
			ensureMedia(step)
			enabled := false
			if res, err := strconv.ParseBool(a.value); err == nil {
				enabled = res
			}
			step.Media.EchoMode = enabled
		case "media.threshold":
			ensureMedia(step)
			step.Media.Threshold = atof(a.value)
		case "media.direction":
			ensureMedia(step)
			step.Media.Direction = types.MediaDirection(a.value)
		case "media.duration":
			ensureMedia(step)
			if d, err := time.ParseDuration(a.value); err == nil {
				step.Media.Duration = d
			}
		case "media.playCount":
			c, err := strconv.ParseUint(a.value, 10, 64)

			if err == nil {
				step.Media.PlayCount = c
			}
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
	colonIdx := strings.Index(line, ":")
	if colonIdx == -1 {
		return ""
	}
	return strings.TrimSpace(line[colonIdx+1:])
}

// extractNoteParticipants extracts participant names from a Note line.
// e.g. "Note over UAC,UAS: text" -> ("UAC", "UAS")
// "Note right of UAC: text" -> ("UAC", "")
func extractNoteParticipants(line string) (string, string) {
	colonIdx := strings.Index(line, ":")
	if colonIdx == -1 {
		return "", ""
	}
	prefix := strings.TrimSpace(line[:colonIdx])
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

	// assert.sdp.SUBJECT
	if strings.HasPrefix(rest, "sdp.") {
		subject := strings.TrimPrefix(rest, "sdp.")
		op, val := parseAssertOpValue(value)
		return types.AssertRule{
			Domain:   types.AssertSDP,
			Subject:  subject,
			Operator: op,
			Value:    val,
		}, true
	}

	// assert.body OP [VALUE]: the whole body, as the README documents it.
	if rest == "body" {
		op, val := parseAssertOpValue(value)
		return types.AssertRule{
			Domain:   types.AssertBody,
			Subject:  "content",
			Operator: op,
			Value:    val,
		}, true
	}

	// Both must precede the generic "body." prefix below, which would
	// otherwise swallow them as subjects "parts" and "part".
	if rest == "body.parts" {
		op, val := parseAssertOpValue(value)
		return types.AssertRule{
			Domain:   types.AssertBody,
			Subject:  "parts",
			Operator: op,
			Value:    val,
		}, true
	}

	if rest == "body.part" {
		return parseBodyPartAssert(value)
	}

	// assert.body.SUBJECT
	if strings.HasPrefix(rest, "body.") {
		subject := strings.TrimPrefix(rest, "body.")
		op, val := parseAssertOpValue(value)
		return types.AssertRule{
			Domain:   types.AssertBody,
			Subject:  subject,
			Operator: op,
			Value:    val,
		}, true
	}

	// assert.header SUBJECT OP [VALUE]
	if rest == "header" {
		parts := strings.Fields(value)
		if len(parts) < 2 {
			return types.AssertRule{}, false
		}
		subject := parts[0]
		op := types.AssertOp(parts[1])
		val := ""
		if len(parts) > 2 {
			val = strings.Join(parts[2:], " ")
		}
		return types.AssertRule{
			Domain:   types.AssertHeader,
			Subject:  subject,
			Operator: op,
			Value:    val,
		}, true
	}

	// assert.allow OP VALUE
	if rest == "allow" {
		op, val := parseAssertOpValue(value)
		return types.AssertRule{
			Domain:   types.AssertAllow,
			Operator: op,
			Value:    val,
		}, true
	}

	// assert.tls.SUBJECT (recognized but not yet evaluated at runtime)
	if strings.HasPrefix(rest, "tls.") {
		subject := strings.TrimPrefix(rest, "tls.")
		op, val := parseAssertOpValue(value)
		return types.AssertRule{
			Domain:   types.AssertTLS,
			Subject:  subject,
			Operator: op,
			Value:    val,
		}, true
	}

	// assert.ice.SUBJECT (recognized but not yet evaluated at runtime)
	if strings.HasPrefix(rest, "ice.") {
		subject := strings.TrimPrefix(rest, "ice.")
		op, val := parseAssertOpValue(value)
		return types.AssertRule{
			Domain:   types.AssertICE,
			Subject:  subject,
			Operator: op,
			Value:    val,
		}, true
	}

	// assert.ruri[.PART] OP VALUE
	if rest == "ruri" || strings.HasPrefix(rest, "ruri.") {
		op, val := parseAssertOpValue(value)
		subject := "Request-URI" + strings.TrimPrefix(rest, "ruri")
		return types.AssertRule{Domain: types.AssertRURI, Subject: subject, Operator: op, Value: val}, true
	}

	// assert.copies N
	if rest == "copies" {
		return types.AssertRule{
			Domain:   types.AssertCopies,
			Operator: types.AssertEquals,
			Value:    strings.TrimSpace(value),
		}, true
	}

	// assert.identity.SUBJECT — STIR/SHAKEN Identity-header assertions.
	// Subjects: "verified" (true/false), "attestation" (A/B/C),
	// "origid" (UUID string).
	if strings.HasPrefix(rest, "identity.") {
		subject := strings.TrimPrefix(rest, "identity.")
		op, val := parseAssertOpValue(value)
		return types.AssertRule{
			Domain:   types.AssertIdentity,
			Subject:  subject,
			Operator: op,
			Value:    val,
		}, true
	}

	return types.AssertRule{}, false
}

// parseAssertOpValue parses a value string into operator and value.
// If the first word is a known operator, it splits there.
// For SDP fields like "crypto AES_CM_128..." where the value is just a value,
// it defaults to equals.
func parseAssertOpValue(value string) (types.AssertOp, string) {
	parts := strings.SplitN(value, " ", 2)
	if len(parts) == 0 {
		return types.AssertPresent, ""
	}

	first := parts[0]
	rest := ""
	if len(parts) > 1 {
		rest = parts[1]
	}

	switch types.AssertOp(first) {
	case types.AssertPresent:
		return types.AssertPresent, rest
	case types.AssertAbsent:
		return types.AssertAbsent, rest
	case types.AssertMatches:
		return types.AssertMatches, rest
	case types.AssertContains:
		return types.AssertContains, rest
	case types.AssertEquals:
		return types.AssertEquals, rest
	case types.AssertFormat:
		return types.AssertFormat, rest
	case types.AssertStable:
		return types.AssertStable, rest
	case types.AssertRange:
		return types.AssertRange, rest
	case types.AssertCount:
		return types.AssertCount, rest
	}

	// Not a known operator — treat entire value as the assertion value with equals.
	return types.AssertEquals, value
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
		if eqIdx := strings.Index(f, "="); eqIdx != -1 {
			rule.Properties[f[:eqIdx]] = f[eqIdx+1:]
		} else {
			rule.Checks = append(rule.Checks, f)
		}
	}

	return rule, true
}

// ---------- parseRamp ----------

// parseRamp parses "0-500 over 30s" into a RampConfig.
func parseRamp(value string) *types.RampConfig {
	// Split on " over "
	parts := strings.SplitN(value, " over ", 2)
	if len(parts) != 2 {
		return nil
	}
	rangePart := parts[0]
	durPart := strings.TrimSpace(parts[1])

	// Parse range "0-500"
	dashIdx := strings.Index(rangePart, "-")
	if dashIdx == -1 {
		return nil
	}
	from := atoi(rangePart[:dashIdx])
	to := atoi(rangePart[dashIdx+1:])

	d, err := time.ParseDuration(durPart)
	if err != nil {
		return nil
	}

	return &types.RampConfig{
		From:     from,
		To:       to,
		Duration: d,
	}
}

// parseTier parses one `@tier cps=1000 concurrency=10000 duration=60s` line
// into a RampTier. Missing/invalid cps or duration leave the field zero, which
// validation rejects (benchmark_tier) — the tier is never silently dropped.
func parseTier(value string) types.RampTier {
	var t types.RampTier
	for _, field := range strings.Fields(value) {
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

// ---------- parseDurationRange ----------

// parseDurationRange parses "30s-120s" into a DurationRange.
func parseDurationRange(value string) *types.DurationRange {
	dashIdx := strings.Index(value, "-")
	if dashIdx == -1 {
		return nil
	}
	minStr := value[:dashIdx]
	maxStr := value[dashIdx+1:]

	minD, err := time.ParseDuration(minStr)
	if err != nil {
		return nil
	}
	maxD, err := time.ParseDuration(maxStr)
	if err != nil {
		return nil
	}

	return &types.DurationRange{
		Min: minD,
		Max: maxD,
	}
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
	fields := strings.Fields(s)
	for _, f := range fields {
		eqIdx := strings.Index(f, "=")
		if eqIdx == -1 {
			continue
		}
		result = append(result, [2]string{f[:eqIdx], f[eqIdx+1:]})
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
// success, "" and false otherwise. Cluster 3 M4 (RFC 3420 / 5589).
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
	for _, field := range strings.Fields(value) {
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
