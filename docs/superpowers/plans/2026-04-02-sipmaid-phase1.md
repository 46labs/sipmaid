# Sipmaid Phase 1 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build the core sipmaid framework — Mermaid parser, diago-based SIP endpoints, sequential test runner, and CLI — capable of executing two-party and DUT-passthrough call flows with pass/fail on signaling.

**Architecture:** Single `.md` files containing Mermaid sequence diagrams define tests. A Go parser extracts the test AST (config, participants, steps with attributes). The runner creates diago endpoints, executes steps sequentially, and reports pass/fail per step. A cobra CLI wraps the library.

**Tech Stack:** Go, emiago/diago, emiago/sipgo, emiago/media, spf13/cobra, go-audio/wav

**Spec:** `docs/superpowers/specs/2026-04-02-sipmaid-design.md`

---

### Task 1: Project Scaffolding

**Files:**
- Create: `go.mod`
- Create: `cmd/sipmaid/main.go`
- Create: `pkg/parser/parser.go` (empty placeholder)
- Create: `pkg/runner/runner.go` (empty placeholder)
- Create: `pkg/endpoint/endpoint.go` (empty placeholder)
- Create: `pkg/types/types.go` (empty placeholder)
- Create: `pkg/report/report.go` (empty placeholder)

- [ ] **Step 1: Initialize Go module**

```bash
cd /home/jarrod/.local/dev/sipmaid
git init
go mod init github.com/sipmaid/sipmaid
```

- [ ] **Step 2: Install core dependencies**

```bash
go get github.com/spf13/cobra@latest
go get github.com/emiago/diago@latest
go get github.com/emiago/sipgo@latest
go get github.com/emiago/media@latest
go get github.com/go-audio/wav@latest
```

- [ ] **Step 3: Create directory structure**

```bash
mkdir -p cmd/sipmaid pkg/parser pkg/runner pkg/endpoint pkg/types pkg/report tests fixtures audio
```

- [ ] **Step 4: Create minimal CLI entry point**

Create `cmd/sipmaid/main.go`:
```go
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:   "sipmaid",
	Short: "SIP/RTP test framework driven by Mermaid sequence diagrams",
}

func main() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
```

- [ ] **Step 5: Verify it builds**

```bash
go build ./cmd/sipmaid
./sipmaid --help
```

Expected: Help output showing "SIP/RTP test framework driven by Mermaid sequence diagrams"

- [ ] **Step 6: Create .gitignore**

Create `.gitignore`:
```
sipmaid
*.wav
.superpowers/
```

- [ ] **Step 7: Commit**

```bash
git add .
git commit -m "feat: project scaffolding with cobra CLI skeleton"
```

---

### Task 2: Test Definition Types

**Files:**
- Create: `pkg/types/types.go`
- Create: `pkg/types/types_test.go`

- [ ] **Step 1: Write test for types construction**

Create `pkg/types/types_test.go`:
```go
package types

import (
	"testing"
	"time"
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
```

- [ ] **Step 2: Run test to verify it fails**

```bash
go test ./pkg/types/ -v
```

Expected: FAIL — types not defined yet.

- [ ] **Step 3: Implement types**

Create `pkg/types/types.go`:
```go
package types

import (
	"strconv"
	"strings"
	"time"
)

// StepType indicates whether a step sends a request or expects a response.
type StepType int

const (
	StepTypeSend     StepType = iota // Actively send a SIP message
	StepTypeResponse                 // Expect a SIP response
	StepTypeMedia                    // Media operation (RTP)
)

// ParticipantType indicates how the runner interacts with a participant.
type ParticipantType int

const (
	ParticipantTypeSIP ParticipantType = iota // Controlled SIP endpoint (UAC/UAS)
	ParticipantTypeDUT                        // Device under test (passthrough, not controlled)
)

// MediaDirection indicates RTP flow direction.
type MediaDirection string

const (
	MediaDirectionSendRecv MediaDirection = "sendrecv"
	MediaDirectionSendOnly MediaDirection = "sendonly"
	MediaDirectionRecvOnly MediaDirection = "recvonly"
)

// MediaVerify indicates which sides to verify audio on.
type MediaVerify string

const (
	MediaVerifyNone MediaVerify = "none"
	MediaVerifyUAC  MediaVerify = "uac"
	MediaVerifyUAS  MediaVerify = "uas"
	MediaVerifyBoth MediaVerify = "both"
)

// TestDefinition is the complete parsed representation of a Mermaid test file.
type TestDefinition struct {
	Name         string
	Description  string
	Tags         []string
	Timeout      time.Duration
	Participants []Participant
	MediaDefaults MediaDefaults
	Setup        SetupConfig
	Teardown     SetupConfig
	Steps        []Step
}

// Participant is a SIP endpoint or DUT in the test.
type Participant struct {
	Name      string
	Bind      string
	Transport string
	Type      ParticipantType
	Target    string // For DUT: the address of the device under test
	Alias     string // Display name in the diagram (e.g., "Alice (UAC)")
}

// IsControlled returns true if this participant is managed by sipmaid (not a DUT).
func (p Participant) IsControlled() bool {
	return p.Type == ParticipantTypeSIP
}

// MediaDefaults holds test-level media configuration.
type MediaDefaults struct {
	Codec      string
	SampleRate int
}

// SetupConfig references a Go setup/teardown function.
type SetupConfig struct {
	Run    string // e.g., "provisioning.CreateTrunk"
	Params string // JSON string
}

// Step is a single action in the test sequence.
type Step struct {
	Index      int
	From       string
	To         string
	Method     string  // SIP method (INVITE, BYE, etc.) or response reason (OK, Trying, etc.)
	StatusCode int     // 0 for requests, 100-699 for responses
	Type       StepType
	Timeout    time.Duration
	Headers    map[string]string
	Body       string
	BodyType   string
	Media      *MediaConfig // Non-nil if this is a media step
	Dashed     bool         // True for -->> (provisional/informational)
	Label      string       // The full message label from the diagram
}

// IsProvisional returns true for 1xx responses.
func (s Step) IsProvisional() bool {
	return s.StatusCode >= 100 && s.StatusCode < 200
}

// IsRequest returns true if this step is a SIP request (not a response).
func (s Step) IsRequest() bool {
	return s.StatusCode == 0
}

// MediaConfig holds per-step media configuration.
type MediaConfig struct {
	Direction MediaDirection
	Duration  time.Duration
	PlayFile  string
	Verify    MediaVerify
	Threshold float64
}

// ParseStatusCode extracts a status code from a message label like "200 OK" or "100 Trying".
// Returns 0 if the label is a request method.
func ParseStatusCode(label string) int {
	parts := strings.SplitN(strings.TrimSpace(label), " ", 2)
	if len(parts) == 0 {
		return 0
	}
	code, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0
	}
	if code >= 100 && code <= 699 {
		return code
	}
	return 0
}
```

- [ ] **Step 4: Run tests to verify they pass**

```bash
go test ./pkg/types/ -v
```

Expected: PASS (all 4 tests)

- [ ] **Step 5: Commit**

```bash
git add pkg/types/
git commit -m "feat: define core test definition types (AST)"
```

---

### Task 3: Mermaid Parser — Test-Level Config

**Files:**
- Create: `pkg/parser/parser.go`
- Create: `pkg/parser/parser_test.go`

The parser reads lines from a Mermaid sequenceDiagram block inside a markdown file. It extracts `%% @keyword value` annotations and maps them to `TestDefinition` fields. This task handles test-level config (name, description, tags, timeout, participants, media defaults, setup/teardown).

- [ ] **Step 1: Write test for extracting Mermaid block from markdown**

Create `pkg/parser/parser_test.go`:
```go
package parser

import (
	"testing"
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
```

- [ ] **Step 2: Run test to verify it fails**

```bash
go test ./pkg/parser/ -v -run TestExtractMermaidBlock
```

Expected: FAIL — function not defined.

- [ ] **Step 3: Implement extractMermaidBlock**

Create `pkg/parser/parser.go`:
```go
package parser

import (
	"fmt"
	"strings"
	"time"

	"github.com/sipmaid/sipmaid/pkg/types"
)

// extractMermaidBlock pulls the content of the first ```mermaid block from
// markdown text. If the input starts with "sequenceDiagram", it's treated
// as a raw Mermaid block (no markdown wrapping).
func extractMermaidBlock(input string) (string, error) {
	trimmed := strings.TrimSpace(input)
	if strings.HasPrefix(trimmed, "sequenceDiagram") {
		return trimmed, nil
	}

	const fence = "```mermaid"
	start := strings.Index(input, fence)
	if start == -1 {
		return "", fmt.Errorf("no ```mermaid block found")
	}
	start += len(fence)
	// Skip to next line
	nl := strings.Index(input[start:], "\n")
	if nl == -1 {
		return "", fmt.Errorf("mermaid block has no content")
	}
	start += nl + 1

	end := strings.Index(input[start:], "```")
	if end == -1 {
		return "", fmt.Errorf("mermaid block not closed")
	}

	return strings.TrimRight(input[start:start+end], "\n"), nil
}

// Parse reads a markdown file containing a Mermaid sequenceDiagram and returns
// a TestDefinition.
func Parse(input string) (*types.TestDefinition, error) {
	block, err := extractMermaidBlock(input)
	if err != nil {
		return nil, err
	}
	return parseBlock(block)
}

// parseBlock parses the raw Mermaid sequenceDiagram content.
func parseBlock(block string) (*types.TestDefinition, error) {
	td := &types.TestDefinition{
		Timeout: 30 * time.Second, // default
	}

	lines := strings.Split(block, "\n")
	var pendingAttrs []attribute

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)

		if line == "" || line == "sequenceDiagram" {
			continue
		}

		// Parse %% @keyword value
		if attr, ok := parseAttribute(line); ok {
			pendingAttrs = append(pendingAttrs, attr)
			continue
		}

		// Parse participant declarations
		if p, ok := parseParticipant(line); ok {
			applyConfigAttrs(td, pendingAttrs)
			pendingAttrs = nil
			td.Participants = append(td.Participants, p)
			continue
		}

		// Parse message arrows
		if step, ok := parseMessage(line); ok {
			applyStepAttrs(&step, pendingAttrs)
			step.Index = len(td.Steps)
			td.Steps = append(td.Steps, step)
			pendingAttrs = nil
			continue
		}

		// Parse Note blocks
		if isNote(line) {
			if attr, ok := parseNoteAttribute(line); ok {
				pendingAttrs = append(pendingAttrs, attr)
			}
			continue
		}

		// Skip rect, end, and other Mermaid directives
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "rect ") || lower == "end" {
			continue
		}
	}

	// Apply any remaining config attrs (attrs before first participant/message)
	applyConfigAttrs(td, pendingAttrs)

	return td, nil
}

// attribute is a parsed %% @keyword value pair.
type attribute struct {
	Key   string // e.g., "name", "participant.UAC", "media.codec"
	Value string
}

// parseAttribute extracts an attribute from a %% @keyword value line.
func parseAttribute(line string) (attribute, bool) {
	if !strings.HasPrefix(line, "%%") {
		return attribute{}, false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(line, "%%"))
	if !strings.HasPrefix(rest, "@") {
		return attribute{}, false
	}
	rest = strings.TrimPrefix(rest, "@")

	parts := strings.SplitN(rest, " ", 2)
	key := parts[0]
	value := ""
	if len(parts) > 1 {
		value = strings.TrimSpace(parts[1])
	}
	return attribute{Key: key, Value: value}, true
}

// parseNoteAttribute extracts an @keyword from a Note block.
// e.g., "Note right of UAC: @timeout 5s"
func parseNoteAttribute(line string) (attribute, bool) {
	idx := strings.Index(line, ":")
	if idx == -1 {
		return attribute{}, false
	}
	content := strings.TrimSpace(line[idx+1:])
	if !strings.HasPrefix(content, "@") {
		return attribute{}, false
	}
	content = strings.TrimPrefix(content, "@")
	parts := strings.SplitN(content, " ", 2)
	key := parts[0]
	value := ""
	if len(parts) > 1 {
		value = strings.TrimSpace(parts[1])
	}
	return attribute{Key: key, Value: value}, true
}

// isNote returns true if the line is a Mermaid Note block.
func isNote(line string) bool {
	lower := strings.ToLower(line)
	return strings.HasPrefix(lower, "note ")
}

// parseParticipant extracts a participant from "participant UAC" or "participant UAC as Alice".
func parseParticipant(line string) (types.Participant, bool) {
	lower := strings.ToLower(line)
	if !strings.HasPrefix(lower, "participant ") {
		return types.Participant{}, false
	}
	rest := strings.TrimSpace(line[len("participant "):])

	p := types.Participant{
		Type:      types.ParticipantTypeSIP,
		Transport: "udp",
	}

	if idx := strings.Index(strings.ToLower(rest), " as "); idx != -1 {
		p.Name = strings.TrimSpace(rest[:idx])
		p.Alias = strings.TrimSpace(rest[idx+4:])
	} else {
		p.Name = rest
	}

	return p, true
}

// parseMessage parses a message arrow like "UAC->>UAS: INVITE" or "UAS-->>UAC: 200 OK".
func parseMessage(line string) (types.Step, bool) {
	// Find arrow operator
	arrowOps := []struct {
		op     string
		dashed bool
	}{
		{"-->>", true},
		{"->>", false},
		{"-->", true},
		{"->", false},
	}

	for _, a := range arrowOps {
		idx := strings.Index(line, a.op)
		if idx == -1 {
			continue
		}

		from := strings.TrimSpace(line[:idx])
		rest := strings.TrimSpace(line[idx+len(a.op):])

		// Split "UAS: INVITE" into to and label
		colonIdx := strings.Index(rest, ":")
		if colonIdx == -1 {
			continue
		}
		to := strings.TrimSpace(rest[:colonIdx])
		label := strings.TrimSpace(rest[colonIdx+1:])

		step := types.Step{
			From:   from,
			To:     to,
			Label:  label,
			Dashed: a.dashed,
		}

		// Determine if this is a request or response
		statusCode := types.ParseStatusCode(label)
		if statusCode > 0 {
			step.StatusCode = statusCode
			step.Type = types.StepTypeResponse
			// Extract method/reason after the code
			parts := strings.SplitN(label, " ", 2)
			if len(parts) > 1 {
				step.Method = parts[1]
			}
		} else {
			step.Type = types.StepTypeSend
			step.Method = label
		}

		return step, true
	}

	return types.Step{}, false
}

// applyConfigAttrs applies test-level attributes to the TestDefinition.
func applyConfigAttrs(td *types.TestDefinition, attrs []attribute) {
	for _, attr := range attrs {
		key := strings.ToLower(attr.Key)
		switch {
		case key == "name":
			td.Name = attr.Value
		case key == "description":
			td.Description = attr.Value
		case key == "tags":
			for _, tag := range strings.Split(attr.Value, ",") {
				tag = strings.TrimSpace(tag)
				if tag != "" {
					td.Tags = append(td.Tags, tag)
				}
			}
		case key == "timeout":
			if d, err := time.ParseDuration(attr.Value); err == nil {
				td.Timeout = d
			}
		case key == "media.codec":
			td.MediaDefaults.Codec = attr.Value
		case key == "media.sample_rate":
			td.MediaDefaults.SampleRate = atoi(attr.Value)
		case key == "setup.run":
			td.Setup.Run = attr.Value
		case key == "setup.params":
			td.Setup.Params = attr.Value
		case key == "teardown.run":
			td.Teardown.Run = attr.Value
		case strings.HasPrefix(key, "participant."):
			name := attr.Key[len("participant."):]
			applyParticipantAttr(td, name, attr.Value)
		}
	}
}

// applyParticipantAttr applies attributes to an existing participant or creates a new one.
func applyParticipantAttr(td *types.TestDefinition, name string, value string) {
	// Find or create participant
	var p *types.Participant
	for i := range td.Participants {
		if td.Participants[i].Name == name {
			p = &td.Participants[i]
			break
		}
	}
	if p == nil {
		td.Participants = append(td.Participants, types.Participant{
			Name:      name,
			Type:      types.ParticipantTypeSIP,
			Transport: "udp",
		})
		p = &td.Participants[len(td.Participants)-1]
	}

	// Parse key=value pairs from the attribute value
	for _, kv := range splitKV(value) {
		switch strings.ToLower(kv[0]) {
		case "bind":
			p.Bind = kv[1]
		case "transport":
			p.Transport = kv[1]
		case "type":
			if kv[1] == "passthrough" || kv[1] == "dut" {
				p.Type = types.ParticipantTypeDUT
			}
		case "target":
			p.Target = kv[1]
			p.Type = types.ParticipantTypeDUT
		}
	}
}

// applyStepAttrs applies per-step attributes to a Step.
func applyStepAttrs(step *types.Step, attrs []attribute) {
	for _, attr := range attrs {
		key := strings.ToLower(attr.Key)
		switch {
		case key == "timeout":
			if d, err := time.ParseDuration(attr.Value); err == nil {
				step.Timeout = d
			}
		case key == "header":
			if step.Headers == nil {
				step.Headers = make(map[string]string)
			}
			parts := strings.SplitN(attr.Value, ":", 2)
			if len(parts) == 2 {
				step.Headers[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
			}
		case key == "body":
			step.BodyType = attr.Value
		case key == "media":
			if step.Media == nil {
				step.Media = &types.MediaConfig{}
			}
			parseMediaShorthand(step.Media, attr.Value)
		case key == "media.play":
			if step.Media == nil {
				step.Media = &types.MediaConfig{}
			}
			step.Media.PlayFile = attr.Value
		case key == "media.verify":
			if step.Media == nil {
				step.Media = &types.MediaConfig{}
			}
			step.Media.Verify = types.MediaVerify(attr.Value)
		case key == "media.threshold":
			if step.Media == nil {
				step.Media = &types.MediaConfig{}
			}
			step.Media.Threshold = atof(attr.Value)
		}
	}
}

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

// splitKV splits "bind=0.0.0.0:5060 transport=udp" into [["bind","0.0.0.0:5060"],["transport","udp"]].
func splitKV(s string) [][2]string {
	var result [][2]string
	for _, part := range strings.Fields(s) {
		if idx := strings.Index(part, "="); idx != -1 {
			result = append(result, [2]string{part[:idx], part[idx+1:]})
		}
	}
	return result
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		if c >= '0' && c <= '9' {
			n = n*10 + int(c-'0')
		}
	}
	return n
}

func atof(s string) float64 {
	// Simple float parsing for thresholds like "0.85"
	var result float64
	var decimal float64
	pastDot := false
	place := 0.1
	for _, c := range s {
		if c == '.' {
			pastDot = true
			continue
		}
		if c >= '0' && c <= '9' {
			if pastDot {
				decimal += float64(c-'0') * place
				place *= 0.1
			} else {
				result = result*10 + float64(c-'0')
			}
		}
	}
	return result + decimal
}
```

- [ ] **Step 4: Run tests to verify they pass**

```bash
go test ./pkg/parser/ -v -run TestExtractMermaidBlock
```

Expected: PASS (all 3 tests)

- [ ] **Step 5: Write test for full config parsing**

Add to `pkg/parser/parser_test.go`:
```go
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
  %% @media.sample_rate 8000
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
	if td.MediaDefaults.SampleRate != 8000 {
		t.Errorf("sample_rate: got %d", td.MediaDefaults.SampleRate)
	}
	if td.Setup.Run != "provisioning.CreateTrunk" {
		t.Errorf("setup.run: got %q", td.Setup.Run)
	}
	if td.Teardown.Run != "provisioning.DeleteTrunk" {
		t.Errorf("teardown.run: got %q", td.Teardown.Run)
	}

	// Check participants (3 from @participant attrs + 3 from participant lines, but merged)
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
```

- [ ] **Step 6: Run test to verify it passes**

```bash
go test ./pkg/parser/ -v -run TestParseTestConfig
```

Expected: PASS

- [ ] **Step 7: Commit**

```bash
git add pkg/parser/
git commit -m "feat: mermaid parser with test-level config extraction"
```

---

### Task 4: Mermaid Parser — Message Flow & Attributes

**Files:**
- Modify: `pkg/parser/parser_test.go`

- [ ] **Step 1: Write test for message parsing with attributes**

Add to `pkg/parser/parser_test.go`:
```go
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

	// Step 0: INVITE with headers and timeout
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

	// Step 1: 100 Trying (dashed, provisional)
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

	// Step 2: 200 OK with timeout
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
  %% @media.threshold 0.85
  Note over UAC,UAS: RTP Media

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`

	td, err := Parse(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// The media attributes should attach to the BYE step (next message after Note)
	// Actually, media Notes are standalone — let's check
	// Since the Note doesn't produce a step, the media attrs should carry forward
	// to the next message. But semantically, media is its own step.
	// Let's find the step with media config.

	var mediaStep *types.Step
	for i := range td.Steps {
		if td.Steps[i].Media != nil {
			mediaStep = &td.Steps[i]
			break
		}
	}

	// With current parser, media attrs before a Note carry to the next message (BYE).
	// We need to handle Note-as-media-step. Let's verify current behavior first
	// and fix in the implementation if needed.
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
	if mediaStep.Media.Threshold != 0.85 {
		t.Errorf("media threshold: got %f", mediaStep.Media.Threshold)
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
```

- [ ] **Step 2: Run tests to verify current state**

```bash
go test ./pkg/parser/ -v
```

Expected: Some tests may pass, some may fail (especially media step handling). Note which fail.

- [ ] **Step 3: Fix media step handling — Notes with @media attributes become standalone steps**

The parser currently carries `@media` attributes to the next message arrow. We need Notes with `@media` to create their own `StepTypeMedia` step. Update the Note handling in `parseBlock` in `pkg/parser/parser.go`:

Replace the Note handling section inside the `for` loop in `parseBlock`:
```go
		// Parse Note blocks
		if isNote(line) {
			if attr, ok := parseNoteAttribute(line); ok {
				pendingAttrs = append(pendingAttrs, attr)
			} else if hasMediaAttrs(pendingAttrs) {
				// A non-@ Note after @media attrs = this is a media step
				step := types.Step{
					Index: len(td.Steps),
					Type:  types.StepTypeMedia,
					Label: extractNoteText(line),
				}
				applyStepAttrs(&step, pendingAttrs)
				// Set From/To from Note participants
				from, to := extractNoteParticipants(line)
				step.From = from
				step.To = to
				td.Steps = append(td.Steps, step)
				pendingAttrs = nil
			}
			continue
		}
```

Add these helpers at the bottom of `parser.go`:
```go
// hasMediaAttrs returns true if any attribute has a media-related key.
func hasMediaAttrs(attrs []attribute) bool {
	for _, a := range attrs {
		key := strings.ToLower(a.Key)
		if key == "media" || strings.HasPrefix(key, "media.") {
			return true
		}
	}
	return false
}

// extractNoteText extracts the text content from a Note line.
// e.g., "Note over UAC,UAS: RTP Media (5s)" -> "RTP Media (5s)"
func extractNoteText(line string) string {
	idx := strings.Index(line, ":")
	if idx == -1 {
		return ""
	}
	return strings.TrimSpace(line[idx+1:])
}

// extractNoteParticipants extracts participant names from a Note line.
// e.g., "Note over UAC,UAS: text" -> "UAC", "UAS"
func extractNoteParticipants(line string) (string, string) {
	lower := strings.ToLower(line)

	// Handle "Note over A,B:"
	if idx := strings.Index(lower, "over "); idx != -1 {
		rest := line[idx+5:]
		colonIdx := strings.Index(rest, ":")
		if colonIdx != -1 {
			rest = rest[:colonIdx]
		}
		parts := strings.SplitN(rest, ",", 2)
		if len(parts) == 2 {
			return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		}
		return strings.TrimSpace(parts[0]), ""
	}

	// Handle "Note right of A:" or "Note left of A:"
	if idx := strings.Index(lower, " of "); idx != -1 {
		rest := line[idx+4:]
		colonIdx := strings.Index(rest, ":")
		if colonIdx != -1 {
			rest = rest[:colonIdx]
		}
		return strings.TrimSpace(rest), ""
	}

	return "", ""
}
```

- [ ] **Step 4: Run all parser tests**

```bash
go test ./pkg/parser/ -v
```

Expected: ALL PASS

- [ ] **Step 5: Commit**

```bash
git add pkg/parser/
git commit -m "feat: parser handles message flow, attributes, media steps, and Note blocks"
```

---

### Task 5: Endpoint Abstraction

**Files:**
- Create: `pkg/endpoint/endpoint.go`
- Create: `pkg/endpoint/endpoint_test.go`
- Create: `pkg/endpoint/diago.go`

This task defines the Endpoint interface and creates a diago-based implementation. The endpoint wraps diago to send/receive SIP messages and manage media.

- [ ] **Step 1: Write test for endpoint interface**

Create `pkg/endpoint/endpoint_test.go`:
```go
package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/sipmaid/sipmaid/pkg/types"
)

func TestMockEndpointSendAndExpect(t *testing.T) {
	ep := NewMock("UAC")

	// Queue an expected response
	ep.QueueResponse(types.Step{
		From:       "UAS",
		To:         "UAC",
		StatusCode: 200,
		Method:     "OK",
		Type:       types.StepTypeResponse,
	})

	// Send a message
	err := ep.Send(context.Background(), types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "INVITE",
		Type:   types.StepTypeSend,
	})
	if err != nil {
		t.Fatalf("send error: %v", err)
	}

	// Expect a response
	actual, err := ep.Expect(context.Background(), types.Step{
		StatusCode: 200,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("expect error: %v", err)
	}
	if actual.StatusCode != 200 {
		t.Errorf("expected 200, got %d", actual.StatusCode)
	}
}

func TestMockEndpointExpectTimeout(t *testing.T) {
	ep := NewMock("UAC")

	_, err := ep.Expect(context.Background(), types.Step{
		StatusCode: 200,
	}, 100*time.Millisecond)

	if err == nil {
		t.Fatal("expected timeout error")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

```bash
go test ./pkg/endpoint/ -v
```

Expected: FAIL — types not defined.

- [ ] **Step 3: Implement endpoint interface and mock**

Create `pkg/endpoint/endpoint.go`:
```go
package endpoint

import (
	"context"
	"time"

	"github.com/sipmaid/sipmaid/pkg/types"
)

// Endpoint is the interface for a SIP endpoint managed by sipmaid.
type Endpoint interface {
	// Name returns the participant name (e.g., "UAC", "UAS").
	Name() string

	// Start initializes the endpoint and begins listening.
	Start(ctx context.Context, cfg types.Participant) error

	// Send transmits a SIP message.
	Send(ctx context.Context, step types.Step) error

	// Expect waits for a SIP message matching the step within the timeout.
	// Returns the actual received message.
	Expect(ctx context.Context, step types.Step, timeout time.Duration) (types.Step, error)

	// PlayAudio plays a WAV file into the active RTP stream.
	PlayAudio(ctx context.Context, file string) error

	// RecordAudio records the RTP stream to a WAV file.
	RecordAudio(ctx context.Context, file string) error

	// StopRecording stops an active recording and returns the file path.
	StopRecording() (string, error)

	// Stop gracefully shuts down the endpoint.
	Stop() error
}

// Mock is a test double for Endpoint. It records sent messages and plays
// back queued responses.
type Mock struct {
	name      string
	sent      []types.Step
	responses chan types.Step
}

// NewMock creates a mock endpoint.
func NewMock(name string) *Mock {
	return &Mock{
		name:      name,
		responses: make(chan types.Step, 100),
	}
}

func (m *Mock) Name() string { return m.name }

func (m *Mock) Start(ctx context.Context, cfg types.Participant) error { return nil }

func (m *Mock) Send(ctx context.Context, step types.Step) error {
	m.sent = append(m.sent, step)
	return nil
}

func (m *Mock) Expect(ctx context.Context, step types.Step, timeout time.Duration) (types.Step, error) {
	select {
	case resp := <-m.responses:
		return resp, nil
	case <-time.After(timeout):
		return types.Step{}, context.DeadlineExceeded
	case <-ctx.Done():
		return types.Step{}, ctx.Err()
	}
}

func (m *Mock) PlayAudio(ctx context.Context, file string) error  { return nil }
func (m *Mock) RecordAudio(ctx context.Context, file string) error { return nil }
func (m *Mock) StopRecording() (string, error)                     { return "", nil }
func (m *Mock) Stop() error                                        { return nil }

// QueueResponse adds a response to be returned by the next Expect call.
func (m *Mock) QueueResponse(step types.Step) {
	m.responses <- step
}

// Sent returns all messages sent through this endpoint.
func (m *Mock) Sent() []types.Step {
	return m.sent
}
```

- [ ] **Step 4: Run tests to verify they pass**

```bash
go test ./pkg/endpoint/ -v
```

Expected: PASS

- [ ] **Step 5: Create diago endpoint stub**

Create `pkg/endpoint/diago.go`:
```go
package endpoint

import (
	"context"
	"fmt"
	"time"

	"github.com/sipmaid/sipmaid/pkg/types"
)

// Diago is a real SIP endpoint backed by emiago/diago.
type Diago struct {
	name string
	cfg  types.Participant
}

// NewDiago creates a new diago-backed endpoint.
func NewDiago(name string) *Diago {
	return &Diago{name: name}
}

func (d *Diago) Name() string { return d.name }

func (d *Diago) Start(ctx context.Context, cfg types.Participant) error {
	d.cfg = cfg
	// TODO: Initialize diago UA, server, client based on cfg
	return fmt.Errorf("diago endpoint not yet implemented")
}

func (d *Diago) Send(ctx context.Context, step types.Step) error {
	return fmt.Errorf("diago send not yet implemented")
}

func (d *Diago) Expect(ctx context.Context, step types.Step, timeout time.Duration) (types.Step, error) {
	return types.Step{}, fmt.Errorf("diago expect not yet implemented")
}

func (d *Diago) PlayAudio(ctx context.Context, file string) error {
	return fmt.Errorf("diago play audio not yet implemented")
}

func (d *Diago) RecordAudio(ctx context.Context, file string) error {
	return fmt.Errorf("diago record audio not yet implemented")
}

func (d *Diago) StopRecording() (string, error) {
	return "", fmt.Errorf("diago stop recording not yet implemented")
}

func (d *Diago) Stop() error {
	return nil
}
```

- [ ] **Step 6: Commit**

```bash
git add pkg/endpoint/
git commit -m "feat: endpoint interface with mock implementation and diago stub"
```

---

### Task 6: Test Runner

**Files:**
- Create: `pkg/runner/runner.go`
- Create: `pkg/runner/runner_test.go`
- Create: `pkg/report/report.go`

- [ ] **Step 1: Write test for runner executing a simple two-party flow**

Create `pkg/runner/runner_test.go`:
```go
package runner

import (
	"context"
	"testing"
	"time"

	"github.com/sipmaid/sipmaid/pkg/endpoint"
	"github.com/sipmaid/sipmaid/pkg/types"
)

func TestRunnerSimpleFlow(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "simple-call",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{Index: 1, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
			{Index: 2, From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend},
			{Index: 3, From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend},
			{Index: 4, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	// When UAC sends INVITE, UAS should receive it
	// When UAS sends 200, UAC should receive it
	// Mock behavior: queue expected responses
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	})

	result := r.Run(context.Background())

	if !result.Passed {
		t.Errorf("expected test to pass, got failures:")
		for _, sr := range result.Steps {
			if !sr.Passed {
				t.Errorf("  step %d: %s (err: %v)", sr.Index, sr.Expected, sr.Error)
			}
		}
	}
	if len(result.Steps) != 5 {
		t.Errorf("expected 5 step results, got %d", len(result.Steps))
	}
}

func TestRunnerStepFailure(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "failing-call",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{Index: 1, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse, Timeout: 200 * time.Millisecond},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	// Don't queue any response — Expect will timeout

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	})

	result := r.Run(context.Background())

	if result.Passed {
		t.Error("expected test to fail")
	}
	if result.Steps[1].Passed {
		t.Error("expected step 1 to fail")
	}
}

func TestRunnerWrongStatusCode(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "wrong-status",
		Timeout: 5 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{Index: 1, From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	// Queue wrong status code
	uac.QueueResponse(types.Step{StatusCode: 486, Method: "Busy Here", Type: types.StepTypeResponse})

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	})

	result := r.Run(context.Background())

	if result.Passed {
		t.Error("expected test to fail on wrong status code")
	}
	if result.Steps[1].Error == nil {
		t.Error("expected step 1 to have error")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

```bash
go test ./pkg/runner/ -v
```

Expected: FAIL — runner not defined.

- [ ] **Step 3: Implement runner**

Create `pkg/runner/runner.go`:
```go
package runner

import (
	"context"
	"fmt"
	"time"

	"github.com/sipmaid/sipmaid/pkg/endpoint"
	"github.com/sipmaid/sipmaid/pkg/types"
)

// Result is the outcome of a full test run.
type Result struct {
	Name     string
	Passed   bool
	Duration time.Duration
	Steps    []StepResult
	Error    error // Non-nil if the test failed before steps (e.g., setup error)
}

// StepResult is the outcome of a single step.
type StepResult struct {
	Index    int
	Expected string
	Actual   string
	Passed   bool
	Skipped  bool
	Duration time.Duration
	Error    error
}

// Runner executes a test definition using the provided endpoints.
type Runner struct {
	td        *types.TestDefinition
	endpoints map[string]endpoint.Endpoint
}

// New creates a runner for the given test definition and endpoints.
func New(td *types.TestDefinition, endpoints map[string]endpoint.Endpoint) *Runner {
	return &Runner{
		td:        td,
		endpoints: endpoints,
	}
}

// Run executes the test and returns the result.
func (r *Runner) Run(ctx context.Context) Result {
	start := time.Now()
	result := Result{
		Name:  r.td.Name,
		Steps: make([]StepResult, 0, len(r.td.Steps)),
	}

	// Apply test-level timeout
	if r.td.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.td.Timeout)
		defer cancel()
	}

	failed := false

	for _, step := range r.td.Steps {
		if failed {
			result.Steps = append(result.Steps, StepResult{
				Index:    step.Index,
				Expected: stepLabel(step),
				Skipped:  true,
			})
			continue
		}

		sr := r.executeStep(ctx, step)
		result.Steps = append(result.Steps, sr)

		if !sr.Passed && !sr.Skipped {
			failed = true
		}
	}

	result.Duration = time.Since(start)
	result.Passed = !failed

	return result
}

func (r *Runner) executeStep(ctx context.Context, step types.Step) StepResult {
	start := time.Now()
	sr := StepResult{
		Index:    step.Index,
		Expected: stepLabel(step),
	}

	// Apply step-level timeout
	stepTimeout := step.Timeout
	if stepTimeout == 0 {
		stepTimeout = 5 * time.Second // default step timeout
	}

	switch step.Type {
	case types.StepTypeSend:
		sr = r.executeSend(ctx, step, start)
	case types.StepTypeResponse:
		sr = r.executeExpect(ctx, step, stepTimeout, start)
	case types.StepTypeMedia:
		sr = r.executeMedia(ctx, step, start)
	}

	return sr
}

func (r *Runner) executeSend(ctx context.Context, step types.Step, start time.Time) StepResult {
	sr := StepResult{
		Index:    step.Index,
		Expected: stepLabel(step),
	}

	ep, ok := r.endpoints[step.From]
	if !ok {
		sr.Error = fmt.Errorf("endpoint %q not found", step.From)
		sr.Duration = time.Since(start)
		return sr
	}

	// Only send if this endpoint is controlled
	if err := ep.Send(ctx, step); err != nil {
		sr.Error = err
		sr.Duration = time.Since(start)
		return sr
	}

	sr.Passed = true
	sr.Actual = sr.Expected
	sr.Duration = time.Since(start)
	return sr
}

func (r *Runner) executeExpect(ctx context.Context, step types.Step, timeout time.Duration, start time.Time) StepResult {
	sr := StepResult{
		Index:    step.Index,
		Expected: stepLabel(step),
	}

	// The receiver is step.To — they expect to receive this message
	ep, ok := r.endpoints[step.To]
	if !ok {
		sr.Error = fmt.Errorf("endpoint %q not found", step.To)
		sr.Duration = time.Since(start)
		return sr
	}

	actual, err := ep.Expect(ctx, step, timeout)
	if err != nil {
		sr.Error = fmt.Errorf("timeout waiting for %s: %w", stepLabel(step), err)
		sr.Duration = time.Since(start)
		return sr
	}

	// Validate response matches expected
	if step.StatusCode > 0 && actual.StatusCode != step.StatusCode {
		sr.Error = fmt.Errorf("expected status %d, got %d", step.StatusCode, actual.StatusCode)
		sr.Actual = fmt.Sprintf("%d %s", actual.StatusCode, actual.Method)
		sr.Duration = time.Since(start)
		return sr
	}

	sr.Passed = true
	sr.Actual = sr.Expected
	sr.Duration = time.Since(start)
	return sr
}

func (r *Runner) executeMedia(ctx context.Context, step types.Step, start time.Time) StepResult {
	sr := StepResult{
		Index:    step.Index,
		Expected: stepLabel(step),
	}

	if step.Media == nil {
		sr.Passed = true
		sr.Duration = time.Since(start)
		return sr
	}

	// Media execution is Phase 2 — for now, just wait the duration
	if step.Media.Duration > 0 {
		select {
		case <-time.After(step.Media.Duration):
		case <-ctx.Done():
			sr.Error = ctx.Err()
			sr.Duration = time.Since(start)
			return sr
		}
	}

	sr.Passed = true
	sr.Actual = sr.Expected
	sr.Duration = time.Since(start)
	return sr
}

// stepLabel returns a human-readable label for a step.
func stepLabel(step types.Step) string {
	if step.Type == types.StepTypeMedia {
		return fmt.Sprintf("RTP Media (%s)", step.Label)
	}
	if step.StatusCode > 0 {
		return fmt.Sprintf("%s -> %s: %d %s", step.From, step.To, step.StatusCode, step.Method)
	}
	return fmt.Sprintf("%s -> %s: %s", step.From, step.To, step.Method)
}
```

- [ ] **Step 4: Run tests to verify they pass**

```bash
go test ./pkg/runner/ -v
```

Expected: PASS (all 3 tests)

- [ ] **Step 5: Create report formatter**

Create `pkg/report/report.go`:
```go
package report

import (
	"fmt"
	"io"
	"strings"

	"github.com/sipmaid/sipmaid/pkg/runner"
)

// Console writes human-readable test results.
func Console(w io.Writer, result runner.Result) {
	fmt.Fprintf(w, "=== RUN   %s\n", result.Name)

	for _, sr := range result.Steps {
		if sr.Skipped {
			fmt.Fprintf(w, "  - Step %d: %s (skipped)\n", sr.Index+1, sr.Expected)
			continue
		}

		icon := "✓"
		if !sr.Passed {
			icon = "✗"
		}

		line := fmt.Sprintf("  %s Step %-2d: %s (%s)", icon, sr.Index+1, sr.Expected, sr.Duration.Round(time.Millisecond))
		if sr.Error != nil {
			line += fmt.Sprintf(" [%s]", sr.Error)
		}
		fmt.Fprintln(w, line)
	}

	verdict := "PASS"
	if !result.Passed {
		verdict = "FAIL"
	}
	fmt.Fprintf(w, "--- %s  %s (%s)\n", verdict, result.Name, result.Duration.Round(time.Millisecond))
}
```

Add import at top of report.go:
```go
import (
	"fmt"
	"io"
	"time"

	"github.com/sipmaid/sipmaid/pkg/runner"
)
```

Remove the unused `"strings"` import.

- [ ] **Step 6: Commit**

```bash
git add pkg/runner/ pkg/report/
git commit -m "feat: test runner with sequential step execution and console reporter"
```

---

### Task 7: CLI Run & Validate Commands

**Files:**
- Modify: `cmd/sipmaid/main.go`
- Create: `cmd/sipmaid/run.go`
- Create: `cmd/sipmaid/validate.go`

- [ ] **Step 1: Implement validate command**

Create `cmd/sipmaid/validate.go`:
```go
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/sipmaid/sipmaid/pkg/parser"
)

var validateCmd = &cobra.Command{
	Use:   "validate [file...]",
	Short: "Parse and validate test definitions without executing",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		hasError := false
		for _, path := range args {
			data, err := os.ReadFile(path)
			if err != nil {
				fmt.Fprintf(os.Stderr, "✗ %s: %v\n", path, err)
				hasError = true
				continue
			}

			td, err := parser.Parse(string(data))
			if err != nil {
				fmt.Fprintf(os.Stderr, "✗ %s: %v\n", path, err)
				hasError = true
				continue
			}

			fmt.Printf("✓ %s", path)
			if td.Name != "" {
				fmt.Printf(" (%s)", td.Name)
			}
			fmt.Printf(" — %d participants, %d steps\n", len(td.Participants), len(td.Steps))
		}

		if hasError {
			return fmt.Errorf("validation failed")
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(validateCmd)
}
```

- [ ] **Step 2: Implement run command (signaling only, mock endpoints for now)**

Create `cmd/sipmaid/run.go`:
```go
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/sipmaid/sipmaid/pkg/endpoint"
	"github.com/sipmaid/sipmaid/pkg/parser"
	"github.com/sipmaid/sipmaid/pkg/report"
	"github.com/sipmaid/sipmaid/pkg/runner"
	"github.com/sipmaid/sipmaid/pkg/types"
)

var runTags string

var runCmd = &cobra.Command{
	Use:   "run [file or directory...]",
	Short: "Execute test definitions",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		files, err := collectTestFiles(args)
		if err != nil {
			return err
		}

		if len(files) == 0 {
			return fmt.Errorf("no test files found")
		}

		ctx := context.Background()
		allPassed := true
		tagFilter := parseTags(runTags)

		for _, path := range files {
			data, err := os.ReadFile(path)
			if err != nil {
				fmt.Fprintf(os.Stderr, "✗ %s: %v\n", path, err)
				allPassed = false
				continue
			}

			td, err := parser.Parse(string(data))
			if err != nil {
				fmt.Fprintf(os.Stderr, "✗ %s: parse error: %v\n", path, err)
				allPassed = false
				continue
			}

			if len(tagFilter) > 0 && !matchesTags(td.Tags, tagFilter) {
				continue
			}

			// Create endpoints
			endpoints := make(map[string]endpoint.Endpoint)
			for _, p := range td.Participants {
				if p.IsControlled() {
					ep := endpoint.NewDiago(p.Name)
					endpoints[p.Name] = ep
				}
			}

			r := runner.New(td, endpoints)
			result := r.Run(ctx)

			report.Console(os.Stdout, result)
			fmt.Println()

			if !result.Passed {
				allPassed = false
			}
		}

		if !allPassed {
			return fmt.Errorf("some tests failed")
		}
		return nil
	},
}

func init() {
	runCmd.Flags().StringVar(&runTags, "tags", "", "filter tests by tags (comma-separated)")
	rootCmd.AddCommand(runCmd)
}

// collectTestFiles expands directories into .md files.
func collectTestFiles(args []string) ([]string, error) {
	var files []string
	for _, arg := range args {
		info, err := os.Stat(arg)
		if err != nil {
			return nil, fmt.Errorf("cannot access %s: %w", arg, err)
		}
		if info.IsDir() {
			matches, err := filepath.Glob(filepath.Join(arg, "*.md"))
			if err != nil {
				return nil, err
			}
			files = append(files, matches...)
		} else {
			files = append(files, arg)
		}
	}
	return files, nil
}

func parseTags(s string) []string {
	if s == "" {
		return nil
	}
	var tags []string
	for _, t := range strings.Split(s, ",") {
		t = strings.TrimSpace(t)
		if t != "" {
			tags = append(tags, t)
		}
	}
	return tags
}

func matchesTags(testTags, filter []string) bool {
	tagSet := make(map[string]bool)
	for _, t := range testTags {
		tagSet[t] = true
	}
	for _, f := range filter {
		if tagSet[f] {
			return true
		}
	}
	return false
}
```

- [ ] **Step 3: Create a sample test file**

Create `tests/basic-call.md`:
````
```mermaid
sequenceDiagram
  %% @name basic-call
  %% @description Basic INVITE/200/ACK/BYE flow
  %% @tags smoke
  %% @timeout 30s
  %% @participant.UAC bind=0.0.0.0:5060 transport=udp
  %% @participant.UAS bind=0.0.0.0:5062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
````

- [ ] **Step 4: Test validate command**

```bash
go build ./cmd/sipmaid && ./sipmaid validate tests/basic-call.md
```

Expected: `✓ tests/basic-call.md (basic-call) — 2 participants, 6 steps`

- [ ] **Step 5: Test run command (will fail since diago not implemented — that's expected)**

```bash
./sipmaid run tests/basic-call.md
```

Expected: Output showing the test with step failures (diago endpoint not yet implemented). The CLI structure works.

- [ ] **Step 6: Commit**

```bash
git add cmd/sipmaid/ tests/
git commit -m "feat: CLI with run and validate commands"
```

---

### Task 8: Diago Endpoint — UAC Send INVITE

**Files:**
- Modify: `pkg/endpoint/diago.go`
- Create: `pkg/endpoint/diago_integration_test.go`

This task replaces the diago stub with a real implementation that can send an INVITE and receive responses. This is where we actually wire up sipgo/diago.

- [ ] **Step 1: Write integration test for UAC sending INVITE to UAS**

Create `pkg/endpoint/diago_integration_test.go`:
```go
//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/sipmaid/sipmaid/pkg/types"
)

func TestDiagoUACInviteUAS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Start UAS
	uas := NewDiago("UAS")
	err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      "127.0.0.1:15062",
		Transport: "udp",
		Type:      types.ParticipantTypeSIP,
	})
	if err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer uas.Stop()

	// Start UAC
	uac := NewDiago("UAC")
	err = uac.Start(ctx, types.Participant{
		Name:      "UAC",
		Bind:      "127.0.0.1:15060",
		Transport: "udp",
		Type:      types.ParticipantTypeSIP,
	})
	if err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

	// UAC sends INVITE to UAS
	err = uac.Send(ctx, types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "INVITE",
		Type:   types.StepTypeSend,
	})
	if err != nil {
		t.Fatalf("UAC send INVITE: %v", err)
	}

	// UAS expects INVITE
	actual, err := uas.Expect(ctx, types.Step{
		Method: "INVITE",
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	if actual.Method != "INVITE" {
		t.Errorf("expected INVITE, got %q", actual.Method)
	}

	// UAS sends 200 OK
	err = uas.Send(ctx, types.Step{
		From:       "UAS",
		To:         "UAC",
		StatusCode: 200,
		Method:     "OK",
		Type:       types.StepTypeResponse,
	})
	if err != nil {
		t.Fatalf("UAS send 200 OK: %v", err)
	}

	// UAC expects 200 OK
	resp, err := uac.Expect(ctx, types.Step{
		StatusCode: 200,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}
	if resp.StatusCode != 200 {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
}
```

- [ ] **Step 2: Implement diago endpoint**

Replace `pkg/endpoint/diago.go` with the full implementation:
```go
package endpoint

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/sipmaid/sipmaid/pkg/types"
)

// Diago is a real SIP endpoint backed by emiago/sipgo.
type Diago struct {
	name   string
	cfg    types.Participant
	ua     *sipgo.UserAgent
	client *sipgo.Client
	server *sipgo.Server

	// Incoming message queue for Expect()
	incoming chan incomingMsg
	mu       sync.Mutex
	cancel   context.CancelFunc

	// Track current dialog state
	lastRequest  *sip.Request
	lastResponse *sip.Response
}

type incomingMsg struct {
	request  *sip.Request
	response *sip.Response
	tx       sip.ServerTransaction
}

// NewDiago creates a new sipgo-backed endpoint.
func NewDiago(name string) *Diago {
	return &Diago{
		name:     name,
		incoming: make(chan incomingMsg, 100),
	}
}

func (d *Diago) Name() string { return d.name }

func (d *Diago) Start(ctx context.Context, cfg types.Participant) error {
	d.cfg = cfg

	host, port, err := net.SplitHostPort(cfg.Bind)
	if err != nil {
		return fmt.Errorf("invalid bind address %q: %w", cfg.Bind, err)
	}

	portInt := 0
	fmt.Sscanf(port, "%d", &portInt)

	ua, err := sipgo.NewUA(
		sipgo.WithUserAgentHostname(host),
	)
	if err != nil {
		return fmt.Errorf("create UA: %w", err)
	}
	d.ua = ua

	srv, err := sipgo.NewServer(ua)
	if err != nil {
		return fmt.Errorf("create server: %w", err)
	}
	d.server = srv

	client, err := sipgo.NewClient(ua,
		sipgo.WithClientHostname(host),
		sipgo.WithClientPort(portInt),
	)
	if err != nil {
		return fmt.Errorf("create client: %w", err)
	}
	d.client = client

	// Register handlers for all SIP methods
	methods := []sip.RequestMethod{
		sip.INVITE, sip.ACK, sip.BYE, sip.CANCEL,
		sip.OPTIONS, sip.REGISTER, sip.REFER, sip.NOTIFY,
		sip.SUBSCRIBE, sip.INFO, sip.UPDATE, sip.PRACK,
		sip.MESSAGE, sip.PUBLISH,
	}
	for _, method := range methods {
		m := method
		srv.OnRequest(m, func(req *sip.Request, tx sip.ServerTransaction) {
			d.incoming <- incomingMsg{request: req, tx: tx}
		})
	}

	srvCtx, cancel := context.WithCancel(ctx)
	d.cancel = cancel

	go func() {
		if err := srv.ListenAndServe(srvCtx, cfg.Transport, cfg.Bind); err != nil {
			// Server stopped
		}
	}()

	// Give the server a moment to start listening
	time.Sleep(50 * time.Millisecond)

	return nil
}

func (d *Diago) Send(ctx context.Context, step types.Step) error {
	if step.Type == types.StepTypeResponse {
		return d.sendResponse(ctx, step)
	}
	return d.sendRequest(ctx, step)
}

func (d *Diago) sendRequest(ctx context.Context, step types.Step) error {
	// Resolve target address
	targetAddr := d.resolveTarget(step.To)
	if targetAddr == "" {
		return fmt.Errorf("cannot resolve target for %q", step.To)
	}

	req := sip.NewRequest(sip.RequestMethod(step.Method), sip.Uri{
		Scheme: "sip",
		Host:   targetAddr,
	})

	// Add custom headers
	for k, v := range step.Headers {
		req.AppendHeader(sip.NewHeader(k, v))
	}

	d.mu.Lock()
	d.lastRequest = req
	d.mu.Unlock()

	tx, err := d.client.TransactionRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("send %s: %w", step.Method, err)
	}

	// Collect responses asynchronously
	go func() {
		defer tx.Terminate()
		for {
			select {
			case res, ok := <-tx.Responses():
				if !ok {
					return
				}
				d.incoming <- incomingMsg{response: res}
			case <-tx.Done():
				return
			}
		}
	}()

	return nil
}

func (d *Diago) sendResponse(ctx context.Context, step types.Step) error {
	d.mu.Lock()
	lastReq := d.lastRequest
	d.mu.Unlock()

	if lastReq == nil {
		return fmt.Errorf("no pending request to respond to")
	}

	res := sip.NewResponseFromRequest(lastReq, step.StatusCode, step.Method, nil)

	for k, v := range step.Headers {
		res.AppendHeader(sip.NewHeader(k, v))
	}

	return d.client.WriteResponse(res)
}

func (d *Diago) Expect(ctx context.Context, step types.Step, timeout time.Duration) (types.Step, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		select {
		case msg := <-d.incoming:
			result := d.msgToStep(msg)

			// Check if this matches what we're expecting
			if step.StatusCode > 0 {
				// Expecting a response with a specific status code
				if result.StatusCode == step.StatusCode {
					return result, nil
				}
				// If we got a provisional and we're waiting for final, keep waiting
				if result.IsProvisional() && step.StatusCode >= 200 {
					continue
				}
			} else if step.Method != "" {
				// Expecting a request with a specific method
				if result.Method == step.Method {
					// Save the request so we can respond to it
					if msg.request != nil {
						d.mu.Lock()
						d.lastRequest = msg.request
						d.mu.Unlock()
					}
					return result, nil
				}
			}

			return result, nil

		case <-timer.C:
			return types.Step{}, fmt.Errorf("timeout after %s", timeout)
		case <-ctx.Done():
			return types.Step{}, ctx.Err()
		}
	}
}

func (d *Diago) msgToStep(msg incomingMsg) types.Step {
	if msg.response != nil {
		reason := msg.response.Reason
		return types.Step{
			StatusCode: int(msg.response.StatusCode),
			Method:     reason,
			Type:       types.StepTypeResponse,
		}
	}
	if msg.request != nil {
		return types.Step{
			Method: string(msg.request.Method),
			Type:   types.StepTypeSend,
		}
	}
	return types.Step{}
}

func (d *Diago) resolveTarget(name string) string {
	// For now, this is a placeholder. The runner will need to provide
	// a way to resolve participant names to addresses.
	// This will be populated from the test definition's participant config.
	return ""
}

// SetTargetResolver sets a function to resolve participant names to SIP addresses.
func (d *Diago) SetTargetResolver(resolver func(name string) string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resolveTarget = resolver
}

func (d *Diago) PlayAudio(ctx context.Context, file string) error {
	// Phase 2
	return nil
}

func (d *Diago) RecordAudio(ctx context.Context, file string) error {
	// Phase 2
	return nil
}

func (d *Diago) StopRecording() (string, error) {
	// Phase 2
	return "", nil
}

func (d *Diago) Stop() error {
	if d.cancel != nil {
		d.cancel()
	}
	if d.client != nil {
		d.client.Close()
	}
	if d.server != nil {
		d.server.Close()
	}
	if d.ua != nil {
		d.ua.Close()
	}
	return nil
}
```

Note: The `resolveTarget` field starts as a method but needs to be changed to a function field. Replace the method with:

In the struct definition, add:
```go
resolveTargetFn func(string) string
```

And change the method:
```go
func (d *Diago) resolveTarget(name string) string {
	if d.resolveTargetFn != nil {
		return d.resolveTargetFn(name)
	}
	return ""
}
```

And update `SetTargetResolver`:
```go
func (d *Diago) SetTargetResolver(resolver func(name string) string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resolveTargetFn = resolver
}
```

- [ ] **Step 3: Run unit tests (not integration — those need real SIP)**

```bash
go test ./pkg/endpoint/ -v
```

Expected: PASS (mock tests pass, integration tests skipped due to build tag)

- [ ] **Step 4: Run integration test**

```bash
go test ./pkg/endpoint/ -v -tags integration -run TestDiagoUACInviteUAS -timeout 15s
```

Expected: This may fail due to API mismatches with the actual sipgo library. Fix any compilation or runtime issues until the test passes. The key thing is establishing the wiring — UAC sends INVITE, UAS receives it, UAS sends 200, UAC receives it.

- [ ] **Step 5: Commit**

```bash
git add pkg/endpoint/
git commit -m "feat: diago endpoint with send/expect for SIP signaling"
```

---

### Task 9: Wire Runner to Diago Endpoints

**Files:**
- Modify: `pkg/runner/runner.go`
- Create: `pkg/runner/integration_test.go`

The runner needs to create real diago endpoints, wire up target resolution (so UAC knows UAS's address), and execute the flow.

- [ ] **Step 1: Write integration test for runner with diago endpoints**

Create `pkg/runner/integration_test.go`:
```go
//go:build integration

package runner

import (
	"context"
	"testing"
	"time"

	"github.com/sipmaid/sipmaid/pkg/endpoint"
	"github.com/sipmaid/sipmaid/pkg/parser"
	"github.com/sipmaid/sipmaid/pkg/report"
	"os"
)

func TestRunnerIntegrationBasicCall(t *testing.T) {
	input := `sequenceDiagram
  %% @name integration-basic-call
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK
  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`

	td, err := parser.Parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Create real endpoints
	uac := endpoint.NewDiago("UAC")
	uas := endpoint.NewDiago("UAS")

	endpoints := map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	}

	// Start endpoints
	for _, p := range td.Participants {
		ep := endpoints[p.Name]
		if err := ep.Start(ctx, p); err != nil {
			t.Fatalf("start %s: %v", p.Name, err)
		}
		defer ep.Stop()
	}

	// Wire up target resolution
	addrMap := make(map[string]string)
	for _, p := range td.Participants {
		addrMap[p.Name] = p.Bind
	}
	for _, ep := range endpoints {
		if dep, ok := ep.(*endpoint.Diago); ok {
			dep.SetTargetResolver(func(name string) string {
				return addrMap[name]
			})
		}
	}

	r := New(td, endpoints)
	result := r.Run(ctx)

	report.Console(os.Stdout, result)

	if !result.Passed {
		t.Errorf("test failed")
		for _, sr := range result.Steps {
			if !sr.Passed && !sr.Skipped {
				t.Errorf("  step %d (%s): %v", sr.Index, sr.Expected, sr.Error)
			}
		}
	}
}
```

- [ ] **Step 2: Update runner to set up target resolution for diago endpoints**

Add to `pkg/runner/runner.go`, in the `Run` method before the step loop:
```go
	// Set up target resolution for diago endpoints
	addrMap := make(map[string]string)
	for _, p := range r.td.Participants {
		addrMap[p.Name] = p.Bind
	}
	for _, ep := range r.endpoints {
		if dep, ok := ep.(*endpoint.Diago); ok {
			dep.SetTargetResolver(func(name string) string {
				return addrMap[name]
			})
		}
	}
```

Add import for `"github.com/sipmaid/sipmaid/pkg/endpoint"` in runner.go.

- [ ] **Step 3: Update runner to handle DUT steps**

In `executeStep`, add DUT awareness. When `step.From` is a DUT (not in endpoints map), skip the send. When `step.To` is a DUT, skip the expect. The real handling: if the sender is controlled, send. If the receiver is controlled, expect. If neither is controlled, skip.

Update `executeSend` and `executeExpect` to check if endpoints exist:
```go
func (r *Runner) executeSend(ctx context.Context, step types.Step, start time.Time) StepResult {
	sr := StepResult{
		Index:    step.Index,
		Expected: stepLabel(step),
	}

	ep, ok := r.endpoints[step.From]
	if !ok {
		// Sender is not controlled (e.g., DUT) — this is an expect on the receiver
		return r.executeExpect(ctx, step, r.stepTimeout(step), start)
	}

	if err := ep.Send(ctx, step); err != nil {
		sr.Error = err
		sr.Duration = time.Since(start)
		return sr
	}

	sr.Passed = true
	sr.Actual = sr.Expected
	sr.Duration = time.Since(start)
	return sr
}
```

Add helper:
```go
func (r *Runner) stepTimeout(step types.Step) time.Duration {
	if step.Timeout > 0 {
		return step.Timeout
	}
	return 5 * time.Second
}
```

- [ ] **Step 4: Run unit tests**

```bash
go test ./pkg/runner/ -v
```

Expected: PASS

- [ ] **Step 5: Run integration test**

```bash
go test ./pkg/runner/ -v -tags integration -run TestRunnerIntegrationBasicCall -timeout 20s
```

Expected: Test runs and exercises real SIP signaling between UAC and UAS. Fix any issues until it passes.

- [ ] **Step 6: Commit**

```bash
git add pkg/runner/ pkg/endpoint/
git commit -m "feat: wire runner to diago endpoints with target resolution"
```

---

### Task 10: End-to-End CLI Test

**Files:**
- Create: `tests/two-party-call.md`
- Create: `tests/three-party-dut.md`

- [ ] **Step 1: Create two-party test**

Create `tests/two-party-call.md`:
````
```mermaid
sequenceDiagram
  %% @name two-party-call
  %% @description Simple two-party INVITE/200/ACK/BYE
  %% @tags smoke, signaling
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
````

- [ ] **Step 2: Create three-party DUT test**

Create `tests/three-party-dut.md`:
````
```mermaid
sequenceDiagram
  %% @name three-party-dut
  %% @description Call through a DUT (proxy/PBX)
  %% @tags smoke, dut
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:15070

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  UAC->>DUT: INVITE
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
````

- [ ] **Step 3: Validate both tests**

```bash
go build ./cmd/sipmaid && ./sipmaid validate tests/two-party-call.md tests/three-party-dut.md
```

Expected:
```
✓ tests/two-party-call.md (two-party-call) — 2 participants, 5 steps
✓ tests/three-party-dut.md (three-party-dut) — 3 participants, 10 steps
```

- [ ] **Step 4: Run the two-party test (requires real SIP)**

```bash
./sipmaid run tests/two-party-call.md
```

Expected: Either PASS (if diago wiring is correct) or meaningful error output showing which step failed and why.

- [ ] **Step 5: Commit**

```bash
git add tests/
git commit -m "feat: example test definitions for two-party and three-party DUT flows"
```

---

### Task 11: Variable Resolution

**Files:**
- Create: `pkg/variables/variables.go`
- Create: `pkg/variables/variables_test.go`

- [ ] **Step 1: Write test for variable resolution**

Create `pkg/variables/variables_test.go`:
```go
package variables

import (
	"testing"
)

func TestResolve(t *testing.T) {
	vars := New()
	vars.Set("trunk_id", "123")
	vars.Set("UAC.local_ip", "10.0.0.1")

	tests := []struct {
		input    string
		expected string
	}{
		{"no vars here", "no vars here"},
		{"trunk {trunk_id}", "trunk 123"},
		{"ip={UAC.local_ip}", "ip=10.0.0.1"},
		{"{trunk_id} and {UAC.local_ip}", "123 and 10.0.0.1"},
		{"{unknown}", "{unknown}"},
	}

	for _, tt := range tests {
		got := vars.Resolve(tt.input)
		if got != tt.expected {
			t.Errorf("Resolve(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

func TestMerge(t *testing.T) {
	a := New()
	a.Set("x", "1")

	b := New()
	b.Set("y", "2")
	b.Set("x", "overwritten")

	a.Merge(b)

	if a.Get("x") != "overwritten" {
		t.Errorf("expected x=overwritten, got %q", a.Get("x"))
	}
	if a.Get("y") != "2" {
		t.Errorf("expected y=2, got %q", a.Get("y"))
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

```bash
go test ./pkg/variables/ -v
```

Expected: FAIL

- [ ] **Step 3: Implement variables**

Create `pkg/variables/variables.go`:
```go
package variables

import (
	"strings"
	"sync"
)

// Variables holds key-value pairs for template resolution.
type Variables struct {
	mu   sync.RWMutex
	data map[string]string
}

// New creates an empty Variables store.
func New() *Variables {
	return &Variables{data: make(map[string]string)}
}

// Set adds or updates a variable.
func (v *Variables) Set(key, value string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.data[key] = value
}

// Get retrieves a variable value.
func (v *Variables) Get(key string) string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.data[key]
}

// Resolve replaces all {key} patterns in the input string with their values.
// Unknown variables are left as-is.
func (v *Variables) Resolve(input string) string {
	v.mu.RLock()
	defer v.mu.RUnlock()

	result := input
	for key, val := range v.data {
		result = strings.ReplaceAll(result, "{"+key+"}", val)
	}
	return result
}

// Merge copies all variables from other into this store, overwriting on conflict.
func (v *Variables) Merge(other *Variables) {
	other.mu.RLock()
	defer other.mu.RUnlock()
	v.mu.Lock()
	defer v.mu.Unlock()

	for k, val := range other.data {
		v.data[k] = val
	}
}

// All returns a copy of all variables.
func (v *Variables) All() map[string]string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	cp := make(map[string]string, len(v.data))
	for k, val := range v.data {
		cp[k] = val
	}
	return cp
}
```

- [ ] **Step 4: Run tests to verify they pass**

```bash
go test ./pkg/variables/ -v
```

Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add pkg/variables/
git commit -m "feat: variable resolution for test definitions"
```

---

### Task 12: Setup/Teardown Interface

**Files:**
- Create: `pkg/setup/setup.go`
- Create: `pkg/setup/setup_test.go`

- [ ] **Step 1: Write test for setup registry**

Create `pkg/setup/setup_test.go`:
```go
package setup

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/sipmaid/sipmaid/pkg/variables"
)

type mockSetup struct {
	setupCalled    bool
	teardownCalled bool
	params         json.RawMessage
}

func (m *mockSetup) Setup(ctx context.Context, params json.RawMessage) (*variables.Variables, error) {
	m.setupCalled = true
	m.params = params
	vars := variables.New()
	vars.Set("trunk_id", "42")
	return vars, nil
}

func (m *mockSetup) Teardown(ctx context.Context) error {
	m.teardownCalled = true
	return nil
}

func TestRegistryRegisterAndGet(t *testing.T) {
	r := NewRegistry()
	mock := &mockSetup{}

	r.Register("provisioning.CreateTrunk", mock)

	fn, ok := r.Get("provisioning.CreateTrunk")
	if !ok {
		t.Fatal("expected to find registered setup func")
	}
	if fn != mock {
		t.Fatal("expected same instance")
	}
}

func TestRegistrySetupReturnsVariables(t *testing.T) {
	r := NewRegistry()
	mock := &mockSetup{}
	r.Register("provisioning.CreateTrunk", mock)

	fn, _ := r.Get("provisioning.CreateTrunk")
	vars, err := fn.Setup(context.Background(), json.RawMessage(`{"name":"test"}`))
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if !mock.setupCalled {
		t.Error("setup not called")
	}
	if vars.Get("trunk_id") != "42" {
		t.Errorf("expected trunk_id=42, got %q", vars.Get("trunk_id"))
	}
}

func TestRegistryTeardown(t *testing.T) {
	r := NewRegistry()
	mock := &mockSetup{}
	r.Register("provisioning.CreateTrunk", mock)

	fn, _ := r.Get("provisioning.CreateTrunk")
	fn.Setup(context.Background(), nil)
	fn.Teardown(context.Background())

	if !mock.teardownCalled {
		t.Error("teardown not called")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

```bash
go test ./pkg/setup/ -v
```

Expected: FAIL

- [ ] **Step 3: Implement setup registry**

Create `pkg/setup/setup.go`:
```go
package setup

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/sipmaid/sipmaid/pkg/variables"
)

// Func is the interface for setup/teardown operations.
type Func interface {
	// Setup performs provisioning and returns variables for the test.
	Setup(ctx context.Context, params json.RawMessage) (*variables.Variables, error)

	// Teardown cleans up resources created during Setup.
	Teardown(ctx context.Context) error
}

// Registry holds registered setup functions by name.
type Registry struct {
	mu    sync.RWMutex
	funcs map[string]Func
}

// NewRegistry creates an empty setup registry.
func NewRegistry() *Registry {
	return &Registry{funcs: make(map[string]Func)}
}

// Register adds a setup function to the registry.
func (r *Registry) Register(name string, fn Func) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.funcs[name] = fn
}

// Get retrieves a setup function by name.
func (r *Registry) Get(name string) (Func, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	fn, ok := r.funcs[name]
	return fn, ok
}
```

- [ ] **Step 4: Run tests to verify they pass**

```bash
go test ./pkg/setup/ -v
```

Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add pkg/setup/
git commit -m "feat: setup/teardown interface and registry"
```

---

## Verification

After completing all tasks, run the full test suite:

```bash
# Unit tests (no SIP required)
go test ./... -v

# Integration tests (requires network/SIP)
go test ./... -v -tags integration -timeout 30s

# CLI smoke test
go build ./cmd/sipmaid
./sipmaid validate tests/two-party-call.md tests/three-party-dut.md
./sipmaid run tests/two-party-call.md
```

Expected outcomes:
- All unit tests pass
- `validate` correctly parses both test files and reports participant/step counts
- `run` attempts to execute the test with real SIP (may need debugging against actual diago API — the integration test in Task 9 proves the core wiring)
- The parser correctly handles all `@keyword` annotations, Note blocks, and message arrows
