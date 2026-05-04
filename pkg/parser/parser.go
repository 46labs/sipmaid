// Package parser reads Mermaid sequenceDiagram blocks (optionally wrapped
// in Markdown fenced code blocks) and produces a types.TestDefinition AST.
package parser

import (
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
		return "", fmt.Errorf("no mermaid block found")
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
	stepIdx := 0

	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])

		// Skip empty lines, sequenceDiagram header, rect/end.
		if line == "" || line == "sequenceDiagram" || line == "rect" || line == "end" ||
			strings.HasPrefix(line, "rect ") {
			continue
		}

		// Check for %% @keyword attribute.
		if attr, ok := parseAttribute(line); ok {
			pending = append(pending, attr)
			continue
		}

		// Check for Note lines.
		if isNote(line) {
			if attr, ok := parseNoteAttribute(line); ok {
				pending = append(pending, attr)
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
				applyStepAttrs(&step, pending)
				td.Steps = append(td.Steps, step)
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

		// Check for message arrow.
		if step, ok := parseMessage(line); ok {
			step.Index = stepIdx
			applyStepAttrs(&step, pending)
			td.Steps = append(td.Steps, step)
			stepIdx++
			pending = nil
			continue
		}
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
		case "srtp":
			p.SRTP = v
		case "srtp_crypto":
			p.SRTPCrypto = v
		}
	}
}

// ---------- applyStepAttrs ----------

// applyStepAttrs applies per-step attributes to a step.
func applyStepAttrs(step *types.Step, attrs []attribute) {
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
		case "media":
			ensureMedia(step)
			parseMediaShorthand(step.Media, a.value)
		case "media.play":
			ensureMedia(step)
			step.Media.PlayFile = a.value
		case "media.verify":
			ensureMedia(step)
			step.Media.Verify = types.MediaVerify(a.value)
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

func ensureMedia(step *types.Step) {
	if step.Media == nil {
		step.Media = &types.MediaConfig{}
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
