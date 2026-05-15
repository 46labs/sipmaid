# Sipmaid v2 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Evolve sipmaid from single-dialog to multi-dialog with assertion framework, media analysis, and benchmark mode.

**Architecture:** Approach B from design — extracted packages for dialog state machine, assertions, media collectors, and number generation. Two runners (functional + benchmark) share the same parser, types, dialog, and assertion packages. Diago endpoint refactored to delegate dialog state to `pkg/dialog`.

**Tech Stack:** Go 1.24+, diago v0.28.0, sipgo v1.3.0, pion/rtp, pion/srtp, pion/rtcp, cobra CLI, testify for tests.

**Spec:** `docs/superpowers/specs/2026-05-14-sipmaid-v2-design.md`

**Plan structure:** Tasks 1-9 are fully prescriptive — test code, implementation code, exact commands. Tasks 10-16 are scope definitions with clear inputs/outputs but require a follow-up planning pass once the foundation is in place. An agent should not attempt Tasks 10-16 without first expanding them to the same detail level as Tasks 1-9. This split exists because Tasks 10-16 depend on implementation details that emerge from Tasks 1-9.

---

## Phase 1: Types and Dialog State Machine

Extends existing structs (`Step`, `TestDefinition`, `MediaConfig`) with new fields and adds new types. No behavioral changes — existing tests pass without modification. However, any code that initializes these structs with positional (non-named) fields will break at compile time. All existing sipmaid code uses named fields, so this is safe.

### Task 1: Extend AST types

**Files:**
- Modify: `pkg/types/types.go`
- Modify: `pkg/types/types_test.go`

- [ ] **Step 1: Write tests for new types**

```go
// pkg/types/types_test.go — append to existing file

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
		MediaSamplePct: 1,
	}
	assert.Equal(t, 500, bc.CPS)
	assert.Equal(t, float64(95), bc.PassThreshold)
}

func TestDurationRange(t *testing.T) {
	dr := DurationRange{
		Min: 30 * time.Second,
		Max: 120 * time.Second,
	}
	assert.True(t, dr.Max >= dr.Min)
}

func TestStepNewFields(t *testing.T) {
	step := Step{
		Dialog: "original",
		Assertions: []AssertRule{
			{Domain: AssertHeader, Subject: "Contact", Operator: AssertPresent},
		},
		SDP: &SDPConfig{Direction: "inactive"},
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
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/types/ -v -run "TestAssertRule|TestGenerate|TestBenchmark|TestDuration|TestStep|TestMediaConfig"`
Expected: FAIL — types not defined yet

- [ ] **Step 3: Add new types to types.go**

Add the following after the existing types in `pkg/types/types.go`:

```go
// --- Dialog ---

// Dialog name carried forward by the parser from @dialog annotations.
// Empty string means no explicit dialog (implicit "default" for single-dialog tests).

// --- Assertions ---

// AssertDomain identifies what layer an assertion checks.
type AssertDomain string

const (
	AssertHeader AssertDomain = "header"
	AssertAllow  AssertDomain = "allow"
	AssertSDP    AssertDomain = "sdp"
	AssertMedia  AssertDomain = "media"
	AssertTLS    AssertDomain = "tls"
	AssertICE    AssertDomain = "ice"
	AssertBody   AssertDomain = "body"
)

// AssertOp identifies the comparison operator for an assertion.
type AssertOp string

const (
	AssertPresent  AssertOp = "present"
	AssertAbsent   AssertOp = "absent"
	AssertMatches  AssertOp = "matches"  // glob pattern
	AssertContains AssertOp = "contains" // substring or set membership
	AssertEquals   AssertOp = "equals"   // exact match
	AssertFormat   AssertOp = "format"   // regex/template
	AssertStable   AssertOp = "stable"   // value unchanged over time
	AssertRange    AssertOp = "range"    // numeric range
)

// AssertRule is a single assertion parsed from @assert.* annotations.
type AssertRule struct {
	Domain   AssertDomain
	Subject  string   // what to check: "Contact", "crypto", "direction", etc.
	Operator AssertOp // how to check
	Value    string   // expected value
}

// --- SDP Config ---

// SDPConfig holds outbound SDP overrides from @sdp.* annotations.
type SDPConfig struct {
	Direction string   // sendrecv, inactive, sendonly, recvonly
	Codecs    []string // override codec list
	Crypto    string   // SRTP crypto suite
	RTCPMux   *bool    // force rtcp-mux on/off
}

// --- Body Config ---

// BodyConfig holds structured body from @body.type + @body.content or @body.file.
type BodyConfig struct {
	ContentType string // "message/sipfrag", "application/sdp", etc.
	Content     string // inline body content
	File        string // load from file
}

// --- Media Assertions ---

// MediaAssertRule is a per-participant media assertion from @assert.media annotations.
type MediaAssertRule struct {
	Participant string            // participant name or "both"
	Checks      []string          // ssrc_stable, bidirectional, etc.
	Properties  map[string]string // srtp=sdes, crypto=AES_CM_128_HMAC_SHA1_80, etc.
}

// --- Number Generation ---

// GenerateType identifies how numbers are generated.
type GenerateType string

const (
	GenerateRandom GenerateType = "random"
	GenerateFile   GenerateType = "file"
)

// GenerateConfig holds number generation config from @from/@to annotations.
type GenerateConfig struct {
	Type    GenerateType
	Pattern string // "+1NXXNXXXXXX" for random
	File    string // "numbers/originating.csv" for file
}

// --- Benchmark ---

// BenchmarkConfig holds benchmark mode configuration. Non-nil means benchmark mode.
type BenchmarkConfig struct {
	CPS            int
	Concurrency    int
	Duration       time.Duration
	RampUp         *RampConfig
	CallDuration   *DurationRange
	PassThreshold  float64 // 0-100, default 95
	MediaSamplePct float64 // 0-100, default 1
}

// RampConfig holds gradual CPS ramp configuration.
type RampConfig struct {
	From     int
	To       int
	Duration time.Duration
}

// DurationRange holds a min-max duration range for random call durations.
type DurationRange struct {
	Min time.Duration
	Max time.Duration
}
```

- [ ] **Step 4: Add new fields to existing Step and TestDefinition**

In the `Step` struct, add after the existing `Label` field:

```go
	// v2 fields
	Dialog         string        // active dialog name (carried forward by parser)
	Assertions     []AssertRule  // evaluated after this step
	SDP            *SDPConfig    // outbound SDP overrides
	StructuredBody *BodyConfig   // @body.type + @body.content or @body.file
```

In the `TestDefinition` struct, add after the existing `Steps` field:

```go
	// v2 fields
	Benchmark *BenchmarkConfig // nil = functional, non-nil = benchmark
	From      *GenerateConfig  // @from random/file
	To        *GenerateConfig  // @to random/file
```

In the `MediaConfig` struct, add after `Threshold`:

```go
	// v2 fields
	Assertions []MediaAssertRule // per-participant media assertions
```

- [ ] **Step 5: Run tests to verify they pass**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/types/ -v`
Expected: ALL PASS (new + existing)

- [ ] **Step 6: Commit**

```bash
cd /home/jarrod/.local/dev/sipmaid
git add pkg/types/types.go pkg/types/types_test.go
git commit -m "feat: add v2 AST types — dialog, assertions, SDP config, benchmark, number generation"
```

---

### Task 2: Dialog state machine

**Files:**
- Create: `pkg/dialog/state.go`
- Create: `pkg/dialog/dialog_test.go`

Note: `manager.go` is created in Task 3. This task owns only the state machine and its tests.

- [ ] **Step 1: Write tests for dialog state transitions**

```go
// pkg/dialog/dialog_test.go
package dialog

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewState(t *testing.T) {
	s := NewState("original")
	assert.Equal(t, "original", s.Name)
	assert.Equal(t, PhaseInit, s.Phase)
}

func TestHappyPathTransitions(t *testing.T) {
	s := NewState("call")

	require.NoError(t, s.Transition(EventInviteSent))
	assert.Equal(t, PhaseDialing, s.Phase)

	require.NoError(t, s.Transition(EventProvisional))
	assert.Equal(t, PhaseEarly, s.Phase)

	require.NoError(t, s.Transition(EventAnswered))
	assert.Equal(t, PhaseAnswered, s.Phase)

	require.NoError(t, s.Transition(EventBye))
	assert.Equal(t, PhaseTerminating, s.Phase)

	require.NoError(t, s.Transition(EventByeOK))
	assert.Equal(t, PhaseTerminated, s.Phase)
}

func TestHoldResumeTransitions(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseAnswered // skip to answered

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.Phase)

	require.NoError(t, s.Transition(EventHeld))
	assert.Equal(t, PhaseHeld, s.Phase)

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.Phase)

	require.NoError(t, s.Transition(EventResumed))
	assert.Equal(t, PhaseAnswered, s.Phase)
}

func TestDialingDirectToAnswered(t *testing.T) {
	// Some calls skip 1xx provisionals and go straight to 2xx.
	s := NewState("call")

	require.NoError(t, s.Transition(EventInviteSent))
	assert.Equal(t, PhaseDialing, s.Phase)

	require.NoError(t, s.Transition(EventAnswered))
	assert.Equal(t, PhaseAnswered, s.Phase)
}

func TestCancelTransition(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseDialing

	require.NoError(t, s.Transition(EventCancelled))
	assert.Equal(t, PhaseTerminated, s.Phase)
}

func TestErrorResponseTransition(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseEarly

	require.NoError(t, s.Transition(EventErrorResponse))
	assert.Equal(t, PhaseTerminated, s.Phase)
}

func TestRejectedReInviteReverts(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseAnswered

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.Phase)

	require.NoError(t, s.Transition(EventReInviteRejected))
	assert.Equal(t, PhaseAnswered, s.Phase) // reverts to pre-update
}

func TestInvalidTransition(t *testing.T) {
	s := NewState("call")
	assert.Equal(t, PhaseInit, s.Phase)

	err := s.Transition(EventBye)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid transition")
}

func TestTransportFailure(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseAnswered

	require.NoError(t, s.Transition(EventTransportFailure))
	assert.Equal(t, PhaseTerminated, s.Phase)
}

func TestTransportFailureFromTerminated(t *testing.T) {
	s := NewState("call")
	s.Phase = PhaseTerminated

	err := s.Transition(EventTransportFailure)
	assert.Error(t, err) // already terminated, can't transition again
}

func TestRejectedReInviteFromHeld(t *testing.T) {
	// When a re-INVITE is rejected while in held state, revert to held (not answered).
	s := NewState("call")
	s.Phase = PhaseHeld

	require.NoError(t, s.Transition(EventReInviteSent))
	assert.Equal(t, PhaseUpdating, s.Phase)

	require.NoError(t, s.Transition(EventReInviteRejected))
	assert.Equal(t, PhaseHeld, s.Phase) // reverts to held, not answered
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/dialog/ -v`
Expected: FAIL — package does not exist

- [ ] **Step 3: Implement dialog state**

```go
// pkg/dialog/state.go
package dialog

import "fmt"

// Phase represents the current state of a SIP dialog.
type Phase string

const (
	PhaseInit        Phase = "init"
	PhaseDialing     Phase = "dialing"
	PhaseEarly       Phase = "early"
	PhaseAnswered    Phase = "answered"
	PhaseHeld        Phase = "held"
	PhaseUpdating    Phase = "updating"
	PhaseTerminating Phase = "terminating"
	PhaseTerminated  Phase = "terminated"
)

// Event triggers a dialog state transition.
type Event string

const (
	EventInviteSent      Event = "invite_sent"
	EventProvisional     Event = "provisional"
	EventAnswered        Event = "answered"
	EventBye             Event = "bye"
	EventByeOK           Event = "bye_ok"
	EventCancelled       Event = "cancelled"
	EventErrorResponse   Event = "error_response"
	EventReInviteSent    Event = "reinvite_sent"
	EventHeld            Event = "held"
	EventResumed         Event = "resumed"
	EventReInviteRejected Event = "reinvite_rejected"
	EventTransportFailure Event = "transport_failure"
)

// State tracks a single named SIP dialog.
type State struct {
	Name      string
	Phase     Phase
	CallID    string
	LocalTag  string
	RemoteTag string
	CSeq      uint32

	// preUpdatePhase stores the phase before a re-INVITE so rejected
	// re-INVITEs can revert to the prior stable state.
	preUpdatePhase Phase
}

// NewState creates a dialog in the init phase.
func NewState(name string) *State {
	return &State{
		Name:  name,
		Phase: PhaseInit,
	}
}

// transitions maps (current phase, event) → next phase.
// Missing entries are invalid transitions.
var transitions = map[Phase]map[Event]Phase{
	PhaseInit: {
		EventInviteSent: PhaseDialing,
	},
	PhaseDialing: {
		EventProvisional:      PhaseEarly,
		EventAnswered:         PhaseAnswered,
		EventCancelled:        PhaseTerminated,
		EventErrorResponse:    PhaseTerminated,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseEarly: {
		EventAnswered:         PhaseAnswered,
		EventCancelled:        PhaseTerminated,
		EventErrorResponse:    PhaseTerminated,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseAnswered: {
		EventReInviteSent:     PhaseUpdating,
		EventBye:              PhaseTerminating,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseUpdating: {
		EventResumed:          PhaseAnswered,
		EventHeld:             PhaseHeld,
		EventReInviteRejected: PhaseAnswered, // default target; Transition() uses preUpdatePhase instead
		EventTransportFailure: PhaseTerminated,
	},
	PhaseHeld: {
		EventReInviteSent:     PhaseUpdating,
		EventBye:              PhaseTerminating,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseTerminating: {
		EventByeOK:            PhaseTerminated,
		EventTransportFailure: PhaseTerminated,
	},
}

// Transition validates and applies a state change.
func (s *State) Transition(event Event) error {
	phaseMap, ok := transitions[s.Phase]
	if !ok {
		return fmt.Errorf("dialog %q: invalid transition from %s on %s", s.Name, s.Phase, event)
	}
	next, ok := phaseMap[event]
	if !ok {
		return fmt.Errorf("dialog %q: invalid transition from %s on %s", s.Name, s.Phase, event)
	}

	// Track pre-update phase for re-INVITE rejection revert.
	if event == EventReInviteSent {
		s.preUpdatePhase = s.Phase
	}

	// Rejected re-INVITE reverts to the phase before the re-INVITE.
	if event == EventReInviteRejected && s.preUpdatePhase != "" {
		s.Phase = s.preUpdatePhase
		s.preUpdatePhase = ""
		return nil
	}

	s.Phase = next
	return nil
}
```

**Note on `Track()`:** The `Manager.Track(name string, msg sip.Message)` method is defined in the spec but not implemented here. It parses real SIP messages to extract Call-ID, tags, and trigger state transitions — which couples to `sipgo/sip.Message` types and requires the endpoint refactor context. `Track()` is implemented in Task 10 alongside the endpoint refactor. This task builds the foundation: state machine, manager, and variable resolution. The FSM is exercised via direct `Transition()` calls in tests, which is sufficient to validate the state machine logic independently.

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/dialog/ -v`
Expected: ALL PASS

- [ ] **Step 5: Commit**

```bash
cd /home/jarrod/.local/dev/sipmaid
git add pkg/dialog/
git commit -m "feat: dialog state machine with phase transitions and error paths"
```

---

### Task 3: Dialog manager

**Files:**
- Create: `pkg/dialog/manager.go`
- Modify: `pkg/dialog/dialog_test.go`

- [ ] **Step 1: Write tests for dialog manager**

Append to `pkg/dialog/dialog_test.go`:

```go
func TestManagerSetAndActive(t *testing.T) {
	m := NewManager()

	m.Set("original")
	assert.Equal(t, "original", m.ActiveName())
	assert.NotNil(t, m.Active())
	assert.Equal(t, PhaseInit, m.Active().Phase)
}

func TestManagerSwitchDialog(t *testing.T) {
	m := NewManager()

	m.Set("original")
	m.Active().CallID = "call-1"

	m.Set("consult")
	m.Active().CallID = "call-2"

	assert.Equal(t, "consult", m.ActiveName())
	assert.Equal(t, "call-2", m.Active().CallID)

	// Switch back
	m.Set("original")
	assert.Equal(t, "call-1", m.Active().CallID)
}

func TestManagerGet(t *testing.T) {
	m := NewManager()
	m.Set("original")
	m.Active().CallID = "abc"

	s := m.Get("original")
	require.NotNil(t, s)
	assert.Equal(t, "abc", s.CallID)

	assert.Nil(t, m.Get("nonexistent"))
}

func TestManagerNames(t *testing.T) {
	m := NewManager()
	m.Set("original")
	m.Set("consult")
	m.Set("merged")

	names := m.Names()
	assert.Len(t, names, 3)
	assert.Contains(t, names, "original")
	assert.Contains(t, names, "consult")
	assert.Contains(t, names, "merged")
}

func TestManagerResolve(t *testing.T) {
	m := NewManager()
	m.Set("original")
	m.Active().CallID = "abc-123"
	m.Active().LocalTag = "from-tag"
	m.Active().RemoteTag = "to-tag"

	assert.Equal(t, "abc-123", m.Resolve("dialog.original.call_id"))
	assert.Equal(t, "from-tag", m.Resolve("dialog.original.local_tag"))
	assert.Equal(t, "to-tag", m.Resolve("dialog.original.remote_tag"))
	assert.Equal(t, "", m.Resolve("dialog.original.unknown_field"))
	assert.Equal(t, "", m.Resolve("dialog.nonexistent.call_id"))
	assert.Equal(t, "", m.Resolve("not_a_dialog_ref"))
}

func TestManagerDefaultDialog(t *testing.T) {
	m := NewManager()
	// No Set() called — Active should return nil
	assert.Nil(t, m.Active())
	assert.Equal(t, "", m.ActiveName())
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/dialog/ -v -run "TestManager"`
Expected: FAIL — Manager not defined

- [ ] **Step 3: Implement dialog manager**

```go
// pkg/dialog/manager.go
package dialog

import (
	"sort"
	"strings"
)

// Manager tracks multiple named dialogs and resolves {dialog.*} references.
type Manager struct {
	active  string
	dialogs map[string]*State
}

// NewManager creates an empty dialog manager.
func NewManager() *Manager {
	return &Manager{
		dialogs: make(map[string]*State),
	}
}

// Set switches the active dialog. Creates a new dialog if the name is new.
func (m *Manager) Set(name string) {
	if _, ok := m.dialogs[name]; !ok {
		m.dialogs[name] = NewState(name)
	}
	m.active = name
}

// Active returns the current dialog state, or nil if none is set.
func (m *Manager) Active() *State {
	if m.active == "" {
		return nil
	}
	return m.dialogs[m.active]
}

// ActiveName returns the name of the current dialog.
func (m *Manager) ActiveName() string {
	return m.active
}

// Get returns a dialog by name, or nil if not found.
func (m *Manager) Get(name string) *State {
	return m.dialogs[name]
}

// Names returns all dialog names in sorted order.
func (m *Manager) Names() []string {
	names := make([]string, 0, len(m.dialogs))
	for name := range m.dialogs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Resolve resolves a dialog reference like "dialog.original.call_id" to its value.
// Returns empty string if the reference is invalid or the dialog/field doesn't exist.
func (m *Manager) Resolve(ref string) string {
	// Expected format: "dialog.<name>.<field>"
	parts := strings.SplitN(ref, ".", 3)
	if len(parts) != 3 || parts[0] != "dialog" {
		return ""
	}

	name := parts[1]
	field := parts[2]

	s, ok := m.dialogs[name]
	if !ok {
		return ""
	}

	switch field {
	case "call_id":
		return s.CallID
	case "local_tag":
		return s.LocalTag
	case "remote_tag":
		return s.RemoteTag
	default:
		return ""
	}
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/dialog/ -v`
Expected: ALL PASS

- [ ] **Step 5: Run all existing tests to verify nothing broke**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./... 2>&1 | tail -20`
Expected: All existing tests still pass

- [ ] **Step 6: Commit**

```bash
cd /home/jarrod/.local/dev/sipmaid
git add pkg/dialog/manager.go pkg/dialog/dialog_test.go
git commit -m "feat: dialog manager — multi-dialog tracking and variable resolution"
```

---

## Phase 2: Number Generation

Independent of other phases. Can be built and tested in isolation.

### Task 4: Pattern-based number generation

**Files:**
- Create: `pkg/generate/pattern.go`
- Create: `pkg/generate/pool.go`
- Create: `pkg/generate/generate_test.go`

- [ ] **Step 1: Write tests for N/P/X pattern expansion**

```go
// pkg/generate/generate_test.go
package generate

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPatternExpand(t *testing.T) {
	result := ExpandPattern("+1NXXNXXXXXX")
	assert.Len(t, result, 12) // +1 = 2 chars, then 10 digits
	assert.True(t, result[0] == '+')
	assert.True(t, result[1] == '1')
	// N (index 2): must be 2-9
	assert.True(t, result[2] >= '2' && result[2] <= '9')
	// X (index 3,4): must be 0-9
	assert.True(t, result[3] >= '0' && result[3] <= '9')
	assert.True(t, result[4] >= '0' && result[4] <= '9')
	// N (index 5): must be 2-9
	assert.True(t, result[5] >= '2' && result[5] <= '9')
}

func TestPatternP(t *testing.T) {
	// P = 1-9 (no zero)
	for range 100 {
		result := ExpandPattern("P")
		assert.Len(t, result, 1)
		assert.True(t, result[0] >= '1' && result[0] <= '9', "got %c", result[0])
	}
}

func TestPatternLiterals(t *testing.T) {
	result := ExpandPattern("+44")
	assert.Equal(t, "+44", result)
}

func TestPatternValidate(t *testing.T) {
	assert.NoError(t, ValidatePattern("+1NXXNXXXXXX"))
	assert.NoError(t, ValidatePattern("+44XXXXXXXXXX"))
	assert.NoError(t, ValidatePattern("+1212PXXXXXX"))
	assert.Error(t, ValidatePattern("+1QXXNXXXXXX")) // Q is not a valid wildcard
	assert.Error(t, ValidatePattern(""))               // empty pattern
}

func TestFilePool(t *testing.T) {
	// Create temp CSV
	dir := t.TempDir()
	path := filepath.Join(dir, "numbers.csv")
	err := os.WriteFile(path, []byte("+15551234567\n+15559876543\n+15550001111\n"), 0644)
	require.NoError(t, err)

	pool, err := NewFilePool(path)
	require.NoError(t, err)
	assert.Equal(t, 3, pool.Len())

	// Draw all three
	n1 := pool.Next()
	n2 := pool.Next()
	n3 := pool.Next()
	assert.Equal(t, "+15551234567", n1)
	assert.Equal(t, "+15559876543", n2)
	assert.Equal(t, "+15550001111", n3)

	// Recycle — wraps back to start
	n4 := pool.Next()
	assert.Equal(t, "+15551234567", n4)
}

func TestFilePoolEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.csv")
	err := os.WriteFile(path, []byte(""), 0644)
	require.NoError(t, err)

	_, err = NewFilePool(path)
	assert.Error(t, err)
}

func TestFilePoolConcurrent(t *testing.T) {
	// Verify FilePool.Next() is safe for concurrent access (benchmark workers call it in parallel).
	dir := t.TempDir()
	path := filepath.Join(dir, "numbers.csv")
	err := os.WriteFile(path, []byte("+15551000001\n+15551000002\n+15551000003\n"), 0644)
	require.NoError(t, err)

	pool, err := NewFilePool(path)
	require.NoError(t, err)

	var wg sync.WaitGroup
	results := make([]string, 100)
	for i := range 100 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = pool.Next()
		}(i)
	}
	wg.Wait()

	// All results should be valid numbers from the pool.
	for _, r := range results {
		assert.True(t, r == "+15551000001" || r == "+15551000002" || r == "+15551000003",
			"unexpected number: %s", r)
	}
}

func TestGeneratorNext(t *testing.T) {
	gen, err := NewGenerator(
		&types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+1NXXNXXXXXX"},
		&types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+44XXXXXXXXXX"},
	)
	require.NoError(t, err)

	from, to := gen.Next()
	assert.True(t, strings.HasPrefix(from, "+1"), "from should start with +1, got %s", from)
	assert.Len(t, from, 12) // +1 + 10 digits
	assert.True(t, strings.HasPrefix(to, "+44"), "to should start with +44, got %s", to)
	assert.Len(t, to, 13) // +44 + 10 digits

	// Verify format compliance on multiple calls.
	for range 10 {
		f, tt := gen.Next()
		assert.True(t, strings.HasPrefix(f, "+1"), "from should start with +1")
		assert.Len(t, f, 12)
		assert.True(t, strings.HasPrefix(tt, "+44"), "to should start with +44")
		assert.Len(t, tt, 13)
	}
}

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/generate/ -v`
Expected: FAIL — package does not exist

- [ ] **Step 3: Implement pattern expansion**

```go
// pkg/generate/pattern.go
package generate

import (
	"fmt"
	"math/rand/v2"
	"strings"
)

// ExpandPattern generates a number from a pattern string.
// N = random digit 2-9, P = random digit 1-9, X = random digit 0-9.
// All other characters are literal.
func ExpandPattern(pattern string) string {
	var b strings.Builder
	b.Grow(len(pattern))
	for _, c := range pattern {
		switch c {
		case 'N':
			b.WriteByte(byte('2' + rand.IntN(8))) // 2-9
		case 'P':
			b.WriteByte(byte('1' + rand.IntN(9))) // 1-9
		case 'X':
			b.WriteByte(byte('0' + rand.IntN(10))) // 0-9
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// ValidatePattern checks that a pattern contains only valid characters.
func ValidatePattern(pattern string) error {
	if pattern == "" {
		return fmt.Errorf("pattern is empty")
	}
	for i, c := range pattern {
		if c >= '0' && c <= '9' {
			continue
		}
		if c == '+' || c == 'N' || c == 'P' || c == 'X' {
			continue
		}
		return fmt.Errorf("invalid character %q at position %d", c, i)
	}
	return nil
}
```

- [ ] **Step 4: Implement file pool**

```go
// pkg/generate/pool.go
package generate

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	"github.com/46labs/sipmaid/pkg/types"
)

// FilePool reads numbers from a CSV file (one per line) and recycles on exhaustion.
type FilePool struct {
	numbers []string
	index   atomic.Int64
}

// NewFilePool loads numbers from a file. Returns error if file is empty or unreadable.
func NewFilePool(path string) (*FilePool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open number pool %s: %w", path, err)
	}
	defer f.Close()

	var numbers []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			numbers = append(numbers, line)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read number pool %s: %w", path, err)
	}
	if len(numbers) == 0 {
		return nil, fmt.Errorf("number pool %s is empty", path)
	}

	return &FilePool{numbers: numbers}, nil
}

// Next returns the next number, recycling to the start on exhaustion.
// Safe for concurrent use.
func (p *FilePool) Next() string {
	idx := p.index.Add(1) - 1
	return p.numbers[idx%int64(len(p.numbers))]
}

// Len returns the number of entries in the pool.
func (p *FilePool) Len() int {
	return len(p.numbers)
}

// Generator produces from/to number pairs for each call.
type Generator struct {
	fromPattern string
	fromPool    *FilePool
	toPattern   string
	toPool      *FilePool
}

// NewGenerator creates a generator from parsed GenerateConfig values.
func NewGenerator(from, to *types.GenerateConfig) (*Generator, error) {
	g := &Generator{}
	if from != nil {
		switch from.Type {
		case types.GenerateRandom:
			if err := ValidatePattern(from.Pattern); err != nil {
				return nil, fmt.Errorf("from pattern: %w", err)
			}
			g.fromPattern = from.Pattern
		case types.GenerateFile:
			pool, err := NewFilePool(from.File)
			if err != nil {
				return nil, fmt.Errorf("from pool: %w", err)
			}
			g.fromPool = pool
		}
	}
	if to != nil {
		switch to.Type {
		case types.GenerateRandom:
			if err := ValidatePattern(to.Pattern); err != nil {
				return nil, fmt.Errorf("to pattern: %w", err)
			}
			g.toPattern = to.Pattern
		case types.GenerateFile:
			pool, err := NewFilePool(to.File)
			if err != nil {
				return nil, fmt.Errorf("to pool: %w", err)
			}
			g.toPool = pool
		}
	}
	return g, nil
}

// Next returns the next from/to number pair.
func (g *Generator) Next() (from, to string) {
	if g.fromPool != nil {
		from = g.fromPool.Next()
	} else if g.fromPattern != "" {
		from = ExpandPattern(g.fromPattern)
	}
	if g.toPool != nil {
		to = g.toPool.Next()
	} else if g.toPattern != "" {
		to = ExpandPattern(g.toPattern)
	}
	return from, to
}
```

**Package decoupling:** The `GenerateConfig` type lives in `pkg/types`. The `pkg/generate` package imports `pkg/types` to use it — this is a one-directional dependency (generate → types) with no circular risk since types has no imports. The runner constructs a `Generator` by passing `*types.GenerateConfig` values from the parsed `TestDefinition`.

- [ ] **Step 5: Run tests to verify they pass**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/generate/ -v`
Expected: ALL PASS

- [ ] **Step 6: Commit**

```bash
cd /home/jarrod/.local/dev/sipmaid
git add pkg/generate/
git commit -m "feat: number generation — N/P/X pattern expansion and file pools with recycling"
```

---

## Phase 3: Assertion Engine

Independent evaluation functions. No runner integration yet.

### Task 5: Header and Allow assertions

**Files:**
- Create: `pkg/assert/engine.go`
- Create: `pkg/assert/header.go`
- Create: `pkg/assert/assert_test.go`

- [ ] **Step 1: Write tests**

```go
// pkg/assert/assert_test.go
package assert

import (
	"testing"

	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
)

func TestHeaderPresent(t *testing.T) {
	headers := map[string]string{"Contact": "<sip:foo@bar.com>"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertPresent}
	r := EvaluateHeader(rule, headers)
	assert.True(t, r.Passed)
}

func TestHeaderAbsent(t *testing.T) {
	headers := map[string]string{"Contact": "<sip:foo@bar.com>"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "X-Custom", Operator: types.AssertAbsent}
	r := EvaluateHeader(rule, headers)
	assert.True(t, r.Passed)
}

func TestHeaderAbsentFails(t *testing.T) {
	headers := map[string]string{"Contact": "<sip:foo@bar.com>"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertAbsent}
	r := EvaluateHeader(rule, headers)
	assert.False(t, r.Passed)
}

func TestHeaderMatches(t *testing.T) {
	headers := map[string]string{"Contact": "<sip:foo@unprotected.dallas.sbc.peeredge.test:5061>"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertMatches, Value: "*.dallas.sbc.peeredge.test*"}
	r := EvaluateHeader(rule, headers)
	assert.True(t, r.Passed, "actual: %s, error: %s", r.Actual, r.Error)
}

func TestHeaderContains(t *testing.T) {
	headers := map[string]string{"Via": "SIP/2.0/TLS 10.0.0.1:5061;branch=z9hG4bK776"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Via", Operator: types.AssertContains, Value: "TLS"}
	r := EvaluateHeader(rule, headers)
	assert.True(t, r.Passed)
}

func TestHeaderEquals(t *testing.T) {
	headers := map[string]string{"X-MS-SBC": "46labs/PEE/1.0.0"}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "X-MS-SBC", Operator: types.AssertEquals, Value: "46labs/PEE/1.0.0"}
	r := EvaluateHeader(rule, headers)
	assert.True(t, r.Passed)
}

func TestHeaderMissing(t *testing.T) {
	headers := map[string]string{}
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertPresent}
	r := EvaluateHeader(rule, headers)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "not present")
}

func TestAllowContains(t *testing.T) {
	allow := "INVITE, ACK, BYE, CANCEL, REFER, NOTIFY"
	rule := types.AssertRule{Domain: types.AssertAllow, Operator: types.AssertContains, Value: "REFER, NOTIFY"}
	r := EvaluateAllow(rule, allow)
	assert.True(t, r.Passed)
}

func TestAllowAbsent(t *testing.T) {
	allow := "INVITE, ACK, BYE, CANCEL, NOTIFY"
	rule := types.AssertRule{Domain: types.AssertAllow, Operator: types.AssertAbsent, Value: "REFER"}
	r := EvaluateAllow(rule, allow)
	assert.True(t, r.Passed)
}

func TestAllowContainsFails(t *testing.T) {
	allow := "INVITE, ACK, BYE, CANCEL"
	rule := types.AssertRule{Domain: types.AssertAllow, Operator: types.AssertContains, Value: "REFER, NOTIFY"}
	r := EvaluateAllow(rule, allow)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "REFER")
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/assert/ -v`
Expected: FAIL — package does not exist

- [ ] **Step 3: Implement assertion engine and header evaluator**

```go
// pkg/assert/engine.go
package assert

import "github.com/46labs/sipmaid/pkg/types"

// Result is the outcome of evaluating a single assertion rule.
type Result struct {
	Rule   types.AssertRule
	Passed bool
	Actual string // what was found
	Error  string // why it failed (empty on pass)
}
```

```go
// pkg/assert/header.go
package assert

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

// EvaluateHeader evaluates a header assertion against a map of SIP headers.
func EvaluateHeader(rule types.AssertRule, headers map[string]string) Result {
	value, exists := headers[rule.Subject]

	switch rule.Operator {
	case types.AssertPresent:
		if !exists {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("header %q not present", rule.Subject)}
		}
		return Result{Rule: rule, Passed: true, Actual: value}

	case types.AssertAbsent:
		if exists {
			return Result{Rule: rule, Passed: false, Actual: value, Error: fmt.Sprintf("header %q present but expected absent", rule.Subject)}
		}
		return Result{Rule: rule, Passed: true}

	case types.AssertEquals:
		if !exists {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("header %q not present", rule.Subject)}
		}
		if value != rule.Value {
			return Result{Rule: rule, Passed: false, Actual: value, Error: fmt.Sprintf("expected %q, got %q", rule.Value, value)}
		}
		return Result{Rule: rule, Passed: true, Actual: value}

	case types.AssertContains:
		if !exists {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("header %q not present", rule.Subject)}
		}
		if !strings.Contains(value, rule.Value) {
			return Result{Rule: rule, Passed: false, Actual: value, Error: fmt.Sprintf("header %q does not contain %q", rule.Subject, rule.Value)}
		}
		return Result{Rule: rule, Passed: true, Actual: value}

	case types.AssertMatches:
		if !exists {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("header %q not present", rule.Subject)}
		}
		matched, err := filepath.Match(rule.Value, value)
		if err != nil {
			return Result{Rule: rule, Passed: false, Actual: value, Error: fmt.Sprintf("invalid glob pattern: %v", err)}
		}
		if !matched {
			return Result{Rule: rule, Passed: false, Actual: value, Error: fmt.Sprintf("header %q value %q does not match pattern %q", rule.Subject, value, rule.Value)}
		}
		return Result{Rule: rule, Passed: true, Actual: value}

	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for header assertion", rule.Operator)}
	}
}

// EvaluateAllow evaluates an Allow header assertion.
// For "contains", splits on comma and checks set membership.
// For "absent", checks that the method is NOT in the set.
func EvaluateAllow(rule types.AssertRule, allow string) Result {
	methods := parseCSV(allow)

	switch rule.Operator {
	case types.AssertContains:
		required := parseCSV(rule.Value)
		var missing []string
		for _, r := range required {
			found := false
			for _, m := range methods {
				if m == r {
					found = true
					break
				}
			}
			if !found {
				missing = append(missing, r)
			}
		}
		if len(missing) > 0 {
			return Result{Rule: rule, Passed: false, Actual: allow, Error: fmt.Sprintf("Allow missing: %s", strings.Join(missing, ", "))}
		}
		return Result{Rule: rule, Passed: true, Actual: allow}

	case types.AssertAbsent:
		check := strings.TrimSpace(rule.Value)
		for _, m := range methods {
			if m == check {
				return Result{Rule: rule, Passed: false, Actual: allow, Error: fmt.Sprintf("Allow contains %q but expected absent", check)}
			}
		}
		return Result{Rule: rule, Passed: true, Actual: allow}

	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for allow assertion", rule.Operator)}
	}
}

func parseCSV(s string) []string {
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}
```

**Assertion package decoupling:** `EvaluateHeader` takes `map[string]string` intentionally, not `sip.Message`. The assertion package should have zero dependency on sipgo types — it evaluates extracted data, not raw SIP messages. The runner (Task 11) is responsible for extracting headers from `sip.Message` into `map[string]string` before calling the assertion engine. This keeps `pkg/assert` independently testable with plain data and reusable outside SIP contexts. Repeated-header canonicalization (e.g., multiple Via headers) is the runner's extraction responsibility, not the assertion engine's.

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/assert/ -v`
Expected: ALL PASS

- [ ] **Step 5: Commit**

```bash
cd /home/jarrod/.local/dev/sipmaid
git add pkg/assert/
git commit -m "feat: assertion engine — header and Allow evaluation with glob, contains, equals"
```

---

### Task 6: SDP and body assertions

**Files:**
- Create: `pkg/assert/sdp.go`
- Create: `pkg/assert/body.go`
- Modify: `pkg/assert/assert_test.go`

- [ ] **Step 1: Write tests for SDP assertions**

Append to `pkg/assert/assert_test.go`:

```go
func TestSDPCryptoPresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/SAVP 0\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:key\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "crypto", Operator: types.AssertEquals, Value: "AES_CM_128_HMAC_SHA1_80"}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPDirectionInactive(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=inactive\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "direction", Operator: types.AssertEquals, Value: "inactive"}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPRtcpMuxPresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtcp-mux\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "rtcp-mux", Operator: types.AssertPresent}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPCodecPresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0 8\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "codec", Operator: types.AssertContains, Value: "PCMU"}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPCodecAbsent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0 8\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "codec", Operator: types.AssertAbsent, Value: "G729"}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPTelephoneEvent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0 101\r\na=rtpmap:101 telephone-event/8000\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "telephone-event", Operator: types.AssertRange, Value: "96-127"}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s, actual: %s", r.Error, r.Actual)
}

func TestSDPProfile(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/SAVP 0\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "profile", Operator: types.AssertEquals, Value: "RTP/SAVP"}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPNoBody(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "crypto", Operator: types.AssertPresent}
	r := EvaluateSDP(rule, nil)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "no SDP body")
}

func TestSDPComfortNoisePresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0 13\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:13 CN/8000\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "cn", Operator: types.AssertPresent}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPIceUfragPresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=ice-ufrag:abcd1234\r\na=ice-pwd:secret\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "ice-ufrag", Operator: types.AssertPresent}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPIcePwdPresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=ice-ufrag:abcd1234\r\na=ice-pwd:secret\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "ice-pwd", Operator: types.AssertPresent}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPCandidatePresent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=candidate:1 1 UDP 2130706431 10.0.0.1 49170 typ host\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "candidate", Operator: types.AssertPresent}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestSDPCandidateAbsent(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n")
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "candidate", Operator: types.AssertAbsent}
	r := EvaluateSDP(rule, sdp)
	assert.True(t, r.Passed, "error: %s", r.Error)
}

func TestBodyTypeEquals(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertBody, Subject: "type", Operator: types.AssertEquals, Value: "message/sipfrag"}
	r := EvaluateBody(rule, "message/sipfrag", "SIP/2.0 200 OK")
	assert.True(t, r.Passed)
}

func TestBodyContentContains(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertBody, Subject: "content", Operator: types.AssertContains, Value: "200 OK"}
	r := EvaluateBody(rule, "message/sipfrag", "SIP/2.0 200 OK")
	assert.True(t, r.Passed)
}

func TestBodyContentContainsFails(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertBody, Subject: "content", Operator: types.AssertContains, Value: "200 OK"}
	r := EvaluateBody(rule, "message/sipfrag", "SIP/2.0 100 Trying")
	assert.False(t, r.Passed)
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/assert/ -v -run "TestSDP|TestBody"`
Expected: FAIL — functions not defined

- [ ] **Step 3: Implement SDP assertion evaluator**

```go
// pkg/assert/sdp.go
package assert

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

// EvaluateSDP evaluates an SDP assertion against a raw SDP body.
func EvaluateSDP(rule types.AssertRule, sdpBody []byte) Result {
	if len(sdpBody) == 0 {
		return Result{Rule: rule, Passed: false, Error: "no SDP body present"}
	}

	body := string(sdpBody)

	switch rule.Subject {
	case "crypto":
		return evaluateSDPCrypto(rule, body)
	case "direction":
		return evaluateSDPDirection(rule, body)
	case "rtcp-mux":
		return evaluateSDPAttribute(rule, body, "a=rtcp-mux")
	case "codec":
		return evaluateSDPCodec(rule, body)
	case "telephone-event":
		return evaluateSDPTelephoneEvent(rule, body)
	case "cn":
		return evaluateSDPAttribute(rule, body, "a=rtpmap:13 CN/")
	case "ice-ufrag":
		return evaluateSDPAttribute(rule, body, "a=ice-ufrag:")
	case "ice-pwd":
		return evaluateSDPAttribute(rule, body, "a=ice-pwd:")
	case "profile":
		return evaluateSDPProfile(rule, body)
	case "candidate":
		return evaluateSDPAttribute(rule, body, "a=candidate:")
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unknown SDP attribute %q", rule.Subject)}
	}
}

func evaluateSDPCrypto(rule types.AssertRule, body string) Result {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "a=crypto:") && strings.Contains(line, rule.Value) {
			return Result{Rule: rule, Passed: true, Actual: line}
		}
	}
	return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("no a=crypto line with %q", rule.Value)}
}

func evaluateSDPDirection(rule types.AssertRule, body string) Result {
	directions := []string{"sendrecv", "recvonly", "sendonly", "inactive"}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		for _, dir := range directions {
			if line == "a="+dir {
				if rule.Operator == types.AssertEquals && dir == rule.Value {
					return Result{Rule: rule, Passed: true, Actual: dir}
				}
				if rule.Operator == types.AssertEquals && dir != rule.Value {
					return Result{Rule: rule, Passed: false, Actual: dir, Error: fmt.Sprintf("expected direction %q, got %q", rule.Value, dir)}
				}
			}
		}
	}
	// No explicit direction attribute means sendrecv (RFC default)
	actual := "sendrecv"
	if rule.Operator == types.AssertEquals && rule.Value == actual {
		return Result{Rule: rule, Passed: true, Actual: actual}
	}
	return Result{Rule: rule, Passed: false, Actual: actual, Error: fmt.Sprintf("expected direction %q, got %q (default)", rule.Value, actual)}
}

func evaluateSDPAttribute(rule types.AssertRule, body, prefix string) Result {
	found := false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, prefix) {
			found = true
			break
		}
	}
	switch rule.Operator {
	case types.AssertPresent:
		if found {
			return Result{Rule: rule, Passed: true, Actual: prefix + " found"}
		}
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("%s not found in SDP", prefix)}
	case types.AssertAbsent:
		if !found {
			return Result{Rule: rule, Passed: true}
		}
		return Result{Rule: rule, Passed: false, Actual: prefix + " found", Error: fmt.Sprintf("%s present but expected absent", prefix)}
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for SDP attribute check", rule.Operator)}
	}
}

func evaluateSDPCodec(rule types.AssertRule, body string) Result {
	codecs := extractRTPMapCodecs(body)
	codecStr := strings.Join(codecs, ", ")

	switch rule.Operator {
	case types.AssertContains:
		for _, c := range codecs {
			if strings.EqualFold(c, rule.Value) {
				return Result{Rule: rule, Passed: true, Actual: codecStr}
			}
		}
		return Result{Rule: rule, Passed: false, Actual: codecStr, Error: fmt.Sprintf("codec %q not found in SDP", rule.Value)}
	case types.AssertAbsent:
		for _, c := range codecs {
			if strings.EqualFold(c, rule.Value) {
				return Result{Rule: rule, Passed: false, Actual: codecStr, Error: fmt.Sprintf("codec %q present but expected absent", rule.Value)}
			}
		}
		return Result{Rule: rule, Passed: true, Actual: codecStr}
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for codec assertion", rule.Operator)}
	}
}

func evaluateSDPTelephoneEvent(rule types.AssertRule, body string) Result {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "telephone-event") && strings.HasPrefix(line, "a=rtpmap:") {
			// Extract payload type: "a=rtpmap:101 telephone-event/8000" → 101
			parts := strings.Fields(line)
			if len(parts) >= 1 {
				ptStr := strings.TrimPrefix(parts[0], "a=rtpmap:")
				pt, err := strconv.Atoi(ptStr)
				if err != nil {
					continue
				}
				if rule.Operator == types.AssertRange {
					rangeParts := strings.Split(rule.Value, "-")
					if len(rangeParts) == 2 {
						low, _ := strconv.Atoi(rangeParts[0])
						high, _ := strconv.Atoi(rangeParts[1])
						if pt >= low && pt <= high {
							return Result{Rule: rule, Passed: true, Actual: fmt.Sprintf("telephone-event PT %d", pt)}
						}
						return Result{Rule: rule, Passed: false, Actual: fmt.Sprintf("telephone-event PT %d", pt), Error: fmt.Sprintf("PT %d outside range %s", pt, rule.Value)}
					}
				}
			}
		}
	}
	return Result{Rule: rule, Passed: false, Error: "telephone-event not found in SDP"}
}

func evaluateSDPProfile(rule types.AssertRule, body string) Result {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "m=audio") {
			parts := strings.Fields(line)
			if len(parts) >= 3 {
				profile := parts[2]
				if rule.Operator == types.AssertEquals && profile == rule.Value {
					return Result{Rule: rule, Passed: true, Actual: profile}
				}
				return Result{Rule: rule, Passed: false, Actual: profile, Error: fmt.Sprintf("expected profile %q, got %q", rule.Value, profile)}
			}
		}
	}
	return Result{Rule: rule, Passed: false, Error: "no m=audio line found"}
}

func extractRTPMapCodecs(body string) []string {
	var codecs []string
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "a=rtpmap:") {
			// "a=rtpmap:0 PCMU/8000" → "PCMU"
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				codecParts := strings.Split(parts[1], "/")
				codecs = append(codecs, codecParts[0])
			}
		}
	}
	return codecs
}
```

**SDP assertion coverage note:** This task implements a pragmatic subset of the spec's SDP assertions. What's covered: `crypto` (equals), `direction` (equals), `rtcp-mux` (present/absent), `codec` (contains/absent), `telephone-event` (range), `cn` (present), `ice-ufrag`/`ice-pwd` (present), `profile` (equals), `candidate` (present/absent). What's deferred: candidate type matching (e.g., `host` vs `srflx`) and multi-operator support for crypto/profile. The telephone-event parser splits on `a=rtpmap:` prefix and extracts the payload type number — this is fragile to whitespace changes and has a dedicated test (`TestSDPTelephoneEvent`) to catch regressions. Missing operators will be added in later tasks as cert test scenarios require them.

- [ ] **Step 4: Implement body assertion evaluator**

```go
// pkg/assert/body.go
package assert

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

// EvaluateBody evaluates a body assertion against content type and body content.
func EvaluateBody(rule types.AssertRule, contentType, content string) Result {
	switch rule.Subject {
	case "type":
		return evaluateBodyType(rule, contentType)
	case "content":
		return evaluateBodyContent(rule, content)
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unknown body subject %q", rule.Subject)}
	}
}

func evaluateBodyType(rule types.AssertRule, contentType string) Result {
	if contentType == "" {
		return Result{Rule: rule, Passed: false, Error: "no Content-Type present"}
	}
	switch rule.Operator {
	case types.AssertEquals:
		if contentType == rule.Value {
			return Result{Rule: rule, Passed: true, Actual: contentType}
		}
		return Result{Rule: rule, Passed: false, Actual: contentType, Error: fmt.Sprintf("expected Content-Type %q, got %q", rule.Value, contentType)}
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for body.type", rule.Operator)}
	}
}

func evaluateBodyContent(rule types.AssertRule, content string) Result {
	if content == "" {
		return Result{Rule: rule, Passed: false, Error: "no body content present"}
	}
	switch rule.Operator {
	case types.AssertContains:
		if strings.Contains(content, rule.Value) {
			return Result{Rule: rule, Passed: true, Actual: content}
		}
		return Result{Rule: rule, Passed: false, Actual: content, Error: fmt.Sprintf("body does not contain %q", rule.Value)}
	case types.AssertEquals:
		if content == rule.Value {
			return Result{Rule: rule, Passed: true, Actual: content}
		}
		return Result{Rule: rule, Passed: false, Actual: content, Error: fmt.Sprintf("expected body %q, got %q", rule.Value, content)}
	case types.AssertMatches:
		matched, err := filepath.Match(rule.Value, content)
		if err != nil {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("invalid glob: %v", err)}
		}
		if matched {
			return Result{Rule: rule, Passed: true, Actual: content}
		}
		return Result{Rule: rule, Passed: false, Actual: content, Error: fmt.Sprintf("body does not match pattern %q", rule.Value)}
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for body.content", rule.Operator)}
	}
}
```

- [ ] **Step 5: Run tests to verify they pass**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/assert/ -v`
Expected: ALL PASS

- [ ] **Step 6: Commit**

```bash
cd /home/jarrod/.local/dev/sipmaid
git add pkg/assert/sdp.go pkg/assert/body.go pkg/assert/assert_test.go
git commit -m "feat: SDP and body assertions — crypto, codec, direction, rtcp-mux, telephone-event, profile, body type/content"
```

---

## Phase 4: Parser Extensions

Add support for new annotations to the parser.

### Task 7: Parse dialog, assertion, SDP, body, and benchmark annotations

**Files:**
- Modify: `pkg/parser/parser.go`
- Modify: `pkg/parser/parser_test.go`

- [ ] **Step 1: Write tests for new annotation parsing**

Append to `pkg/parser/parser_test.go`:

```go
func TestParseDialogAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @dialog original
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK

  %% @dialog consult
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	assert.Equal(t, "original", td.Steps[0].Dialog)
	assert.Equal(t, "original", td.Steps[1].Dialog) // carried forward
	assert.Equal(t, "consult", td.Steps[2].Dialog)
}

func TestParseAssertAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.header Contact present
  %% @assert.allow contains REFER, NOTIFY
`
	td, err := Parse(input)
	require.NoError(t, err)
	// Assertions attach to the preceding step (200 OK)
	step := td.Steps[1]
	require.Len(t, step.Assertions, 2)
	assert.Equal(t, types.AssertHeader, step.Assertions[0].Domain)
	assert.Equal(t, "Contact", step.Assertions[0].Subject)
	assert.Equal(t, types.AssertPresent, step.Assertions[0].Operator)
	assert.Equal(t, types.AssertAllow, step.Assertions[1].Domain)
	assert.Equal(t, types.AssertContains, step.Assertions[1].Operator)
	assert.Equal(t, "REFER, NOTIFY", step.Assertions[1].Value)
}

func TestParseSDPAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @sdp.direction inactive
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Steps[0].SDP)
	assert.Equal(t, "inactive", td.Steps[0].SDP.Direction)
}

func TestParseBodyAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @body.type message/sipfrag
  %% @body.content SIP/2.0 200 OK
  UAC->>UAS: NOTIFY
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Steps[0].StructuredBody)
	assert.Equal(t, "message/sipfrag", td.Steps[0].StructuredBody.ContentType)
	assert.Equal(t, "SIP/2.0 200 OK", td.Steps[0].StructuredBody.Content)
}

func TestParseBenchmarkAnnotations(t *testing.T) {
	input := `sequenceDiagram
  %% @cps 500
  %% @concurrency 200
  %% @duration 300s
  %% @ramp 0-500 over 30s
  %% @call.duration 30s-120s
  %% @from random +1NXXNXXXXXX
  %% @to file numbers/dest.csv
  %% @participant.UAC bind=0.0.0.0:0 transport=udp
  %% @participant.UAS bind=0.0.0.0:0 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Benchmark)
	assert.Equal(t, 500, td.Benchmark.CPS)
	assert.Equal(t, 200, td.Benchmark.Concurrency)
	assert.Equal(t, 300*time.Second, td.Benchmark.Duration)
	require.NotNil(t, td.Benchmark.RampUp)
	assert.Equal(t, 0, td.Benchmark.RampUp.From)
	assert.Equal(t, 500, td.Benchmark.RampUp.To)
	assert.Equal(t, 30*time.Second, td.Benchmark.RampUp.Duration)
	require.NotNil(t, td.Benchmark.CallDuration)
	assert.Equal(t, 30*time.Second, td.Benchmark.CallDuration.Min)
	assert.Equal(t, 120*time.Second, td.Benchmark.CallDuration.Max)
	require.NotNil(t, td.From)
	assert.Equal(t, types.GenerateRandom, td.From.Type)
	assert.Equal(t, "+1NXXNXXXXXX", td.From.Pattern)
	require.NotNil(t, td.To)
	assert.Equal(t, types.GenerateFile, td.To.Type)
	assert.Equal(t, "numbers/dest.csv", td.To.File)
}

func TestParseMediaAssertAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 3s
  %% @assert.media UAC srtp=sdes crypto=AES_CM_128_HMAC_SHA1_80
  %% @assert.media UAS rtp=plain
  %% @assert.media both bidirectional ssrc_stable
  Note over UAC,UAS: RTP Media
`
	td, err := Parse(input)
	require.NoError(t, err)
	// Find the media step
	var mediaStep *types.Step
	for i := range td.Steps {
		if td.Steps[i].Type == types.StepTypeMedia {
			mediaStep = &td.Steps[i]
			break
		}
	}
	require.NotNil(t, mediaStep)
	require.NotNil(t, mediaStep.Media)
	require.Len(t, mediaStep.Media.Assertions, 3)
	assert.Equal(t, "UAC", mediaStep.Media.Assertions[0].Participant)
	assert.Equal(t, "sdes", mediaStep.Media.Assertions[0].Properties["srtp"])
	assert.Equal(t, "both", mediaStep.Media.Assertions[2].Participant)
	assert.Contains(t, mediaStep.Media.Assertions[2].Checks, "bidirectional")
	assert.Contains(t, mediaStep.Media.Assertions[2].Checks, "ssrc_stable")
}

func TestParseAssertSDPAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.sdp.crypto AES_CM_128_HMAC_SHA1_80
  %% @assert.sdp.rtcp-mux present
  %% @assert.sdp.direction sendrecv
  %% @assert.sdp.codec absent G729
`
	td, err := Parse(input)
	require.NoError(t, err)
	step := td.Steps[1] // 200 OK
	require.Len(t, step.Assertions, 4)
	assert.Equal(t, types.AssertSDP, step.Assertions[0].Domain)
	assert.Equal(t, "crypto", step.Assertions[0].Subject)
	assert.Equal(t, types.AssertEquals, step.Assertions[0].Operator)
	assert.Equal(t, "AES_CM_128_HMAC_SHA1_80", step.Assertions[0].Value)
	assert.Equal(t, "rtcp-mux", step.Assertions[1].Subject)
	assert.Equal(t, types.AssertPresent, step.Assertions[1].Operator)
	assert.Equal(t, "codec", step.Assertions[3].Subject)
	assert.Equal(t, types.AssertAbsent, step.Assertions[3].Operator)
	assert.Equal(t, "G729", step.Assertions[3].Value)
}

func TestParseAssertBodyAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: NOTIFY
  %% @assert.body.type equals message/sipfrag
  %% @assert.body.content contains 200 OK
`
	td, err := Parse(input)
	require.NoError(t, err)
	step := td.Steps[0]
	require.Len(t, step.Assertions, 2)
	assert.Equal(t, types.AssertBody, step.Assertions[0].Domain)
	assert.Equal(t, "type", step.Assertions[0].Subject)
	assert.Equal(t, types.AssertEquals, step.Assertions[0].Operator)
	assert.Equal(t, "message/sipfrag", step.Assertions[0].Value)
	assert.Equal(t, "content", step.Assertions[1].Subject)
	assert.Equal(t, types.AssertContains, step.Assertions[1].Operator)
	assert.Equal(t, "200 OK", step.Assertions[1].Value)
}

func TestParsePassThresholdAndMediaSample(t *testing.T) {
	input := `sequenceDiagram
  %% @cps 1000
  %% @concurrency 500
  %% @duration 60s
  %% @pass.threshold 99
  %% @media.sample 5
  %% @from random +1NXXNXXXXXX
  %% @to random +1NXXNXXXXXX
  %% @participant.UAC bind=0.0.0.0:0 transport=udp
  %% @participant.UAS bind=0.0.0.0:0 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Benchmark)
	assert.Equal(t, float64(99), td.Benchmark.PassThreshold)
	assert.Equal(t, float64(5), td.Benchmark.MediaSamplePct)
}

func TestParseTeardownAnnotation(t *testing.T) {
	input := `sequenceDiagram
  %% @setup.run test.provision
  %% @teardown.run test.cleanup
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	require.NoError(t, err)
	require.NotNil(t, td.Setup)
	assert.Equal(t, "test.provision", td.Setup.Run)
	require.NotNil(t, td.Teardown)
	assert.Equal(t, "test.cleanup", td.Teardown.Run)
}

func TestParseAnnotationLifetime(t *testing.T) {
	// @header annotations are consumed by the next message and cleared.
	// The second INVITE should NOT carry the From-User from the first.
	input := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @header From-User: +15551234567
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: BYE
`
	td, err := Parse(input)
	require.NoError(t, err)
	// First step (INVITE) has the header.
	assert.Equal(t, "+15551234567", td.Steps[0].Headers["From-User"])
	// Third step (BYE) should NOT have the header — it was consumed by INVITE.
	_, hasFromUser := td.Steps[2].Headers["From-User"]
	assert.False(t, hasFromUser, "From-User header should not carry forward to BYE")
}

func TestBackwardCompatibility(t *testing.T) {
	// Existing v0.1.x test format must still parse correctly.
	// No @dialog, no @assert, no benchmark — just plain INVITE/200/ACK/BYE.
	input := `# Basic Call

` + "```mermaid" + `
sequenceDiagram
  %% @name basic-call
  %% @description INVITE through SBC
  %% @tags smoke, sip
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  %% @header From-User: +15551234567
  %% @header To-User: +18005559999
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
` + "```"

	td, err := Parse(input)
	require.NoError(t, err)
	assert.Equal(t, "basic-call", td.Name)
	assert.Nil(t, td.Benchmark, "v0.1.x tests should not trigger benchmark mode")
	assert.Len(t, td.Participants, 3)
	assert.Len(t, td.Steps, 11) // INVITE, 100, INVITE, 200, 200, ACK, ACK, BYE, BYE, 200, 200
	// All steps should have empty Dialog (implicit default).
	for _, step := range td.Steps {
		assert.Empty(t, step.Dialog, "v0.1.x steps should have no explicit dialog")
		assert.Empty(t, step.Assertions, "v0.1.x steps should have no assertions")
	}
}
```

**Corrections from review:**
1. The existing parser already handles `@teardown.run` and `@teardown.params` in `applyConfigAttrs` — no new parser code needed for this. The parser task bullets focus on *new* annotations only.
2. The backward compat test step count is corrected below — the flow has 11 SIP messages (INVITE, 100, INVITE, 200, 200, ACK, ACK, BYE, BYE, 200, 200), not 10.

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/parser/ -v -run "TestParseDialog|TestParseAssert|TestParseSDP|TestParseBody|TestParseBenchmark|TestParseMedia|TestParsePassThreshold|TestParseTeardown|TestParseAnnotationLifetime|TestBackwardCompatibility"`
Expected: FAIL — new annotations not handled

- [ ] **Step 3: Extend parser — dialog carry-forward and assertion attachment**

This is the largest parser change (~100 lines). No code block is provided for this step because the implementation touches many functions across the existing 570-line parser. **The tests in Step 1 are the contract** — the agent should make all parser tests pass. Here is the exact specification of what to implement:

**New parser state** (add to `parseBlock()` local variables):
- `currentDialog string` — set by `@dialog`, carried forward to every subsequent step until changed
- `lastStepIndex int` — index of the most recently added step (for post-message assertion attachment)
- `pendingMediaAssertions []types.MediaAssertRule` — buffer for `@assert.media` lines before a Note

**Config-level annotations** (add to `applyConfigAttrs`):
- `cps`, `concurrency`, `duration` → populate `td.Benchmark` (create if nil)
- `ramp` → parse `"0-500 over 30s"` format into `td.Benchmark.RampUp`
- `call.duration` → parse `"30s-120s"` format into `td.Benchmark.CallDuration`
- `pass.threshold`, `media.sample` → populate `td.Benchmark` float64 fields
- `from`, `to` → parse `"random +1NXXNXXXXXX"` or `"file path.csv"` into `td.From`/`td.To`

**Step-level annotations** (add to `applyStepAttrs`):
- `dialog` → set `step.Dialog`, update `currentDialog` in parseBlock
- `sdp.direction`, `sdp.codec`, `sdp.crypto`, `sdp.rtcp-mux` → populate `step.SDP` (create if nil)
- `body.type`, `body.content`, `body.file` → populate `step.StructuredBody` (create if nil)

**New function `parseAssertAttr(key, value string) types.AssertRule`:**
- `assert.header Contact present` → Domain=header, Subject=Contact, Operator=present
- `assert.header Contact matches *.example.com` → Domain=header, Subject=Contact, Operator=matches, Value=*.example.com
- `assert.allow contains REFER, NOTIFY` → Domain=allow, Operator=contains, Value=REFER, NOTIFY
- `assert.sdp.crypto AES_CM_128_HMAC_SHA1_80` → Domain=sdp, Subject=crypto, Operator=equals, Value=AES_CM...
- `assert.sdp.codec absent G729` → Domain=sdp, Subject=codec, Operator=absent, Value=G729
- `assert.sdp.rtcp-mux present` → Domain=sdp, Subject=rtcp-mux, Operator=present
- `assert.body.type equals message/sipfrag` → Domain=body, Subject=type, Operator=equals, Value=message/sipfrag
- `assert.body.content contains 200 OK` → Domain=body, Subject=content, Operator=contains, Value=200 OK

**New function `parseMediaAssertAttr(value string) types.MediaAssertRule`:**
- `PROXY srtp=sdes crypto=AES_CM_128_HMAC_SHA1_80` → Participant=PROXY, Properties={srtp:sdes, crypto:AES...}
- `both bidirectional ssrc_stable` → Participant=both, Checks=[bidirectional, ssrc_stable]

**Assertion attachment — two mechanisms:**

1. **Post-message assertions** (`@assert.header`, `@assert.sdp.*`, `@assert.allow`, `@assert.body.*`, `@assert.tls.*`): Append directly to `td.Steps[lastStepIndex].Assertions`. No buffering. These always appear after the message they check, so `lastStepIndex` points to the right step.

2. **Pre-media assertions** (`@assert.media`): Collect into `pendingMediaAssertions`. When the Note line creates the media step, drain the buffer into `mediaStep.Media.Assertions` and clear it.

**Annotation lifetime**: `@dialog` carries forward. All other step-level annotations (`@header`, `@sdp.*`, `@body.*`) are consumed by the next message and cleared. The existing parser already clears `pending` attributes after each step — this behavior must be preserved for the new annotation types.

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/parser/ -v`
Expected: ALL PASS (new + existing)

- [ ] **Step 5: Commit**

```bash
cd /home/jarrod/.local/dev/sipmaid
git add pkg/parser/parser.go pkg/parser/parser_test.go
git commit -m "feat: parser extensions — dialog, assertions, SDP config, body, benchmark, number generation annotations"
```

---

## Phase 5: Validation

### Task 8: Pre-run validation

**Files:**
- Create: `pkg/validate/validate.go`
- Create: `pkg/validate/validate_test.go`

- [ ] **Step 1: Write tests for validation rules**

```go
// pkg/validate/validate_test.go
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
			{Name: "UAC"},
			{Name: "DUT", Type: types.ParticipantTypeDUT},
		},
		Steps: []types.Step{
			{Dialog: "original", Method: "INVITE", From: "UAC", To: "DUT"},
			{Dialog: "original", Method: "OK", StatusCode: 200, From: "DUT", To: "UAC"},
		},
	}
	errs := Validate(td)
	assert.Empty(t, errs)
}

func TestInvalidDialogName(t *testing.T) {
	td := &types.TestDefinition{
		Steps: []types.Step{
			{Dialog: "INVALID", Method: "INVITE"},
		},
	}
	errs := Validate(td)
	assert.NotEmpty(t, errs)
	assert.Contains(t, errs[0].Rule, "dialog_name")
}

func TestUndeclaredParticipant(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC"},
		},
		Steps: []types.Step{
			{From: "UAC", To: "UNKNOWN", Method: "INVITE"},
		},
	}
	errs := Validate(td)
	assert.NotEmpty(t, errs)
	assert.Contains(t, errs[0].Rule, "participant")
}

func TestBenchmarkRequiresFromTo(t *testing.T) {
	td := &types.TestDefinition{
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
		From: &types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+1NXXNXXXXXX"},
	}
	errs := Validate(td)
	assert.Empty(t, errs)
}

func TestInvalidPatternChars(t *testing.T) {
	td := &types.TestDefinition{
		From: &types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+1QXXNXXXXXX"},
	}
	errs := Validate(td)
	assert.NotEmpty(t, errs)
}

func TestDialogRefBeforeInvite(t *testing.T) {
	// Referencing dialog.original.call_id before original has an INVITE step
	// should be caught. The call_id isn't populated until the INVITE is sent.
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
			{Name: "UAS", Bind: "127.0.0.1:15060"}, // same address
		},
	}
	errs := Validate(td)
	var rules []string
	for _, e := range errs {
		rules = append(rules, e.Rule)
	}
	assert.Contains(t, rules, "bind_conflict")
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/validate/ -v`
Expected: FAIL — package does not exist

- [ ] **Step 3: Implement validation**

```go
// pkg/validate/validate.go
package validate

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/46labs/sipmaid/pkg/generate"
	"github.com/46labs/sipmaid/pkg/types"
)

// Error represents a single validation failure.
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

var dialogNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// Validate checks a TestDefinition for correctness before execution.
func Validate(td *types.TestDefinition) []Error {
	var errs []Error

	// Collect participant names and check for at-least-one passthrough and bind conflicts.
	participants := make(map[string]bool)
	hasPassthrough := false
	binds := make(map[string]string) // bind addr → participant name
	for _, p := range td.Participants {
		participants[p.Name] = true
		if p.Type == types.ParticipantTypeDUT {
			hasPassthrough = true
		}
		if p.Bind != "" && p.Type != types.ParticipantTypeDUT {
			if other, ok := binds[p.Bind]; ok {
				errs = append(errs, Error{
					Rule:    "bind_conflict",
					Message: fmt.Sprintf("participants %q and %q bind to the same address %s", other, p.Name, p.Bind),
				})
			}
			binds[p.Bind] = p.Name
		}
	}
	if len(td.Participants) > 0 && !hasPassthrough {
		errs = append(errs, Error{
			Rule:    "passthrough_required",
			Message: "at least one participant must have type=passthrough",
		})
	}

	// Collect declared dialog names.
	dialogs := make(map[string]bool)

	for _, step := range td.Steps {
		// Dialog name validation.
		if step.Dialog != "" {
			if !dialogNameRe.MatchString(step.Dialog) {
				errs = append(errs, Error{
					Rule:    "dialog_name",
					Message: fmt.Sprintf("dialog name %q must match [a-z][a-z0-9_-]*", step.Dialog),
				})
			}
			dialogs[step.Dialog] = true
		}

		// Participant validation.
		if step.From != "" && !participants[step.From] {
			errs = append(errs, Error{
				Rule:    "participant_undeclared",
				Message: fmt.Sprintf("participant %q in From not declared", step.From),
			})
		}
		if step.To != "" && !participants[step.To] {
			errs = append(errs, Error{
				Rule:    "participant_undeclared",
				Message: fmt.Sprintf("participant %q in To not declared", step.To),
			})
		}

		// Assertion validation.
		for _, a := range step.Assertions {
			errs = append(errs, validateAssertRule(a)...)
		}

		// Media assertion validation.
		if step.Media != nil {
			for _, ma := range step.Media.Assertions {
				if ma.Participant != "both" && !participants[ma.Participant] {
					errs = append(errs, Error{
						Rule:    "media_assert_participant",
						Message: fmt.Sprintf("media assertion participant %q not declared", ma.Participant),
					})
				}
			}
		}
	}

	// Benchmark validation.
	if td.Benchmark != nil {
		if td.Benchmark.CPS <= 0 || td.Benchmark.Concurrency <= 0 || td.Benchmark.Duration <= 0 {
			errs = append(errs, Error{
				Rule:    "benchmark_required",
				Message: "benchmark requires cps > 0, concurrency > 0, duration > 0",
			})
		}
		if td.From == nil || td.To == nil {
			errs = append(errs, Error{
				Rule:    "benchmark_from_to",
				Message: "benchmark tests require @from and @to for number generation",
			})
		}
		if td.Benchmark.CallDuration != nil {
			if td.Benchmark.CallDuration.Min <= 0 || td.Benchmark.CallDuration.Max < td.Benchmark.CallDuration.Min {
				errs = append(errs, Error{
					Rule:    "benchmark_call_duration",
					Message: "call.duration: min must be > 0 and max >= min",
				})
			}
		}
		if td.Benchmark.PassThreshold < 0 || td.Benchmark.PassThreshold > 100 {
			errs = append(errs, Error{
				Rule:    "benchmark_pass_threshold",
				Message: "pass.threshold must be 0-100",
			})
		}
		if td.Benchmark.MediaSamplePct < 0 || td.Benchmark.MediaSamplePct > 100 {
			errs = append(errs, Error{
				Rule:    "benchmark_media_sample",
				Message: "media.sample must be 0-100",
			})
		}
	}

	// Number generation validation.
	if td.From != nil && td.From.Type == types.GenerateRandom {
		if err := generate.ValidatePattern(td.From.Pattern); err != nil {
			errs = append(errs, Error{Rule: "from_pattern", Message: err.Error()})
		}
	}
	if td.To != nil && td.To.Type == types.GenerateRandom {
		if err := generate.ValidatePattern(td.To.Pattern); err != nil {
			errs = append(errs, Error{Rule: "to_pattern", Message: err.Error()})
		}
	}

	// Variable reference validation: check {dialog.X.Y} references.
	for _, step := range td.Steps {
		for _, v := range extractVariableRefs(step) {
			if strings.HasPrefix(v, "dialog.") {
				parts := strings.SplitN(v, ".", 3)
				if len(parts) != 3 {
					errs = append(errs, Error{Rule: "dialog_ref", Message: fmt.Sprintf("malformed dialog reference {%s}", v)})
					continue
				}
				dialogName := parts[1]
				field := parts[2]
				if !dialogs[dialogName] {
					errs = append(errs, Error{Rule: "dialog_ref", Message: fmt.Sprintf("dialog %q referenced but not declared", dialogName)})
				}
				validFields := map[string]bool{"call_id": true, "local_tag": true, "remote_tag": true}
				if !validFields[field] {
					errs = append(errs, Error{Rule: "dialog_ref", Message: fmt.Sprintf("unknown dialog field %q", field)})
				}
			}
		}
	}

	return errs
}

func validateAssertRule(a types.AssertRule) []Error {
	var errs []Error
	validHeaderOps := map[types.AssertOp]bool{
		types.AssertPresent: true, types.AssertAbsent: true, types.AssertMatches: true,
		types.AssertContains: true, types.AssertEquals: true, types.AssertFormat: true,
	}
	validBodyContentOps := map[types.AssertOp]bool{
		types.AssertContains: true, types.AssertEquals: true, types.AssertMatches: true,
	}

	switch a.Domain {
	case types.AssertHeader:
		if !validHeaderOps[a.Operator] {
			errs = append(errs, Error{Rule: "assert_header_op", Message: fmt.Sprintf("unsupported header operator %q", a.Operator)})
		}
	case types.AssertBody:
		if a.Subject == "type" && a.Operator != types.AssertEquals {
			errs = append(errs, Error{Rule: "assert_body_type_op", Message: "body.type operator must be equals"})
		}
		if a.Subject == "content" && !validBodyContentOps[a.Operator] {
			errs = append(errs, Error{Rule: "assert_body_content_op", Message: fmt.Sprintf("unsupported body.content operator %q", a.Operator)})
		}
	}
	return errs
}

// `validateAssertRule` covers header and body operator constraints only. SDP, Allow, and TLS
// domains have no operator restrictions beyond what the parser enforces — their operators are
// validated implicitly by the parser's `parseAssertAttr` function which only produces valid
// domain/operator combinations. Adding empty switch cases here would be dead code.

// extractVariableRefs finds all {variable} references in step headers.
func extractVariableRefs(step types.Step) []string {
	var refs []string
	for _, v := range step.Headers {
		refs = append(refs, extractBraceRefs(v)...)
	}
	return refs
}

// extractVariableRefs scans step.Headers only. This is intentional — {dialog.*} references
// only appear in @header annotations (e.g., Refer-To with {dialog.original.call_id}).
// Body content, SDP fields, and other step fields do not use dialog variable interpolation.

func extractBraceRefs(s string) []string {
	var refs []string
	for {
		start := strings.Index(s, "{")
		if start == -1 {
			break
		}
		end := strings.Index(s[start:], "}")
		if end == -1 {
			break
		}
		refs = append(refs, s[start+1:start+end])
		s = s[start+end+1:]
	}
	return refs
}
```

**Context-sensitive validation** (from the spec's canonical validation list): This task also includes TLS and DUT-originated checks. Add to the `Validate` function:

```go
	// Build participant maps for context-sensitive checks.
	participantTransport := make(map[string]string)
	participantType := make(map[string]types.ParticipantType)
	for _, p := range td.Participants {
		participantTransport[p.Name] = p.Transport
		participantType[p.Name] = p.Type
	}

	for _, step := range td.Steps {
		// TLS assertions on non-TLS participants are invalid.
		for _, a := range step.Assertions {
			if a.Domain == types.AssertTLS {
				receiver := step.To
				if participantTransport[receiver] != "tls" {
					errs = append(errs, Error{
						Rule:    "tls_on_non_tls",
						Message: fmt.Sprintf("TLS assertion on participant %q which uses transport %q", receiver, participantTransport[receiver]),
					})
				}
			}
		}

		// Pre-step outbound annotations on DUT-originated steps are invalid.
		senderIsDUT := participantType[step.From] == types.ParticipantTypeDUT
		if senderIsDUT {
			if step.SDP != nil {
				errs = append(errs, Error{
					Rule:    "dut_outbound_sdp",
					Message: fmt.Sprintf("@sdp.* annotation on DUT-originated step %s -> %s", step.From, step.To),
				})
			}
			if step.StructuredBody != nil {
				errs = append(errs, Error{
					Rule:    "dut_outbound_body",
					Message: fmt.Sprintf("@body.* annotation on DUT-originated step %s -> %s", step.From, step.To),
				})
			}
			if len(step.Headers) > 0 && step.Type == types.StepTypeSend {
				errs = append(errs, Error{
					Rule:    "dut_outbound_header",
					Message: fmt.Sprintf("@header annotation on DUT-originated step %s -> %s", step.From, step.To),
				})
			}
		}
	}
```

Add corresponding tests to `validate_test.go`:

```go
func TestTLSAssertOnNonTLS(t *testing.T) {
	td := &types.TestDefinition{
		Participants: []types.Participant{
			{Name: "UAC", Transport: "udp"},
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
```

**Note:** `types.ParticipantType`, `types.ParticipantTypeDUT`, `types.ParticipantTypeSIP`, `types.StepTypeSend`, and `types.StepTypeResponse` all exist in the current codebase (`pkg/types/types.go` lines 12-26). No new types needed for this validation code.

**Dialog reference ordering:** The validator tracks which dialogs have had an INVITE step via a `dialogHasInvite map[string]bool`. When processing steps in order, if a step's `Method == "INVITE"` and the step's dialog is set, mark that dialog as having an INVITE. When checking `{dialog.X.*}` references, verify `dialogHasInvite[X]` is true. This catches the `TestDialogRefBeforeInvite` case where `{dialog.original.call_id}` is referenced before the original dialog's INVITE has been encountered in the step sequence.

Add to the validation loop, after the existing dialog name tracking:

```go
	// Track which dialogs have had an INVITE (for ordering validation).
	dialogHasInvite := make(map[string]bool)

	for i, step := range td.Steps {
		// ... existing dialog name and participant checks ...

		// Mark dialog as having INVITE for ordering validation.
		if step.Method == "INVITE" && step.Dialog != "" {
			dialogHasInvite[step.Dialog] = true
		}

		// Variable reference validation with ordering check.
		for _, v := range extractVariableRefs(step) {
			if strings.HasPrefix(v, "dialog.") {
				parts := strings.SplitN(v, ".", 3)
				if len(parts) != 3 {
					errs = append(errs, Error{Rule: "dialog_ref", Message: fmt.Sprintf("malformed dialog reference {%s}", v)})
					continue
				}
				dialogName := parts[1]
				field := parts[2]
				if !dialogs[dialogName] {
					errs = append(errs, Error{Rule: "dialog_ref", Message: fmt.Sprintf("dialog %q referenced but not declared", dialogName)})
				} else if !dialogHasInvite[dialogName] {
					errs = append(errs, Error{Rule: "dialog_ref", Message: fmt.Sprintf("dialog %q referenced at step %d before its INVITE", dialogName, i)})
				}
				validFields := map[string]bool{"call_id": true, "local_tag": true, "remote_tag": true}
				if !validFields[field] {
					errs = append(errs, Error{Rule: "dialog_ref", Message: fmt.Sprintf("unknown dialog field %q", field)})
				}
			}
		}
	}
```

This replaces the existing variable reference loop at the end of the `Validate` function (which iterates steps a second time). Fold it into the main step loop instead.

Setup/teardown hook validation is omitted — hook names are registered at runtime by the consumer, so unknown names can only fail at execution time.

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/validate/ -v`
Expected: ALL PASS

- [ ] **Step 5: Run all tests**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./... 2>&1 | tail -20`
Expected: All pass

- [ ] **Step 6: Commit**

```bash
cd /home/jarrod/.local/dev/sipmaid
git add pkg/validate/
git commit -m "feat: pre-run validation — dialog refs, participants, assertions, benchmark, patterns"
```

---

## Phase 6: Markdown Reports

### Task 9: Extended result types and functional markdown report

Task 9 has two parts: first define the extended result types that the report consumes (since the existing `runner.Result` and `StepResult` lack assertion/dialog/media fields), then build the markdown report generator against those types. This makes the report independently testable with constructed result data before the runner is modified to produce it.

**Files:**
- Create: `pkg/report/types.go`
- Create: `pkg/report/functional.go`
- Create: `pkg/report/report_test.go`

- [ ] **Step 1: Define extended report input types**

```go
// pkg/report/types.go
package report

import (
	"time"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
)

// FunctionalResult is the input to the functional markdown report.
type FunctionalResult struct {
	Name     string
	Passed   bool
	Duration time.Duration
	Dialogs  []string // dialog names in order of first appearance
	Steps    []StepResult
	Assertions []AssertionResult
	Media    []MediaResult
	DialogTransitions []DialogTransition
	Error    error
}

// StepResult is the outcome of a single step.
type StepResult struct {
	Index    int
	Dialog   string
	Label    string // "PSTN -> DUT: INVITE"
	Duration time.Duration
	Passed   bool
	Error    string
}

// AssertionResult wraps an assertion evaluation with step context.
type AssertionResult struct {
	StepIndex int
	Dialog    string
	Result    assertpkg.Result
}

// MediaResult is the outcome of a media phase.
type MediaResult struct {
	Dialog       string
	Participants string // "PSTN / PROXY"
	Duration     time.Duration
	Bidirectional bool
	SSRCStable   bool
	SRTP         string // "PROXY: SDES / PSTN: plain"
	Codec        string
	AudioScore   float64
}

// DialogTransition records the phase history of a dialog.
type DialogTransition struct {
	Name        string
	Transitions string // "init -> dialing -> answered -> terminating -> terminated"
}
```

- [ ] **Step 2: Write tests for markdown report generation**

```go
// pkg/report/report_test.go
package report

import (
	"testing"
	"time"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
)

func TestFunctionalReportMarkdown(t *testing.T) {
	result := FunctionalResult{
		Name:     "basic-call",
		Passed:   true,
		Duration: 2 * time.Second,
		Dialogs:  []string{"default"},
		Steps: []StepResult{
			{Index: 1, Dialog: "default", Label: "UAC -> DUT: INVITE", Duration: 2 * time.Millisecond, Passed: true},
			{Index: 2, Dialog: "default", Label: "DUT -> UAS: INVITE", Duration: 45 * time.Millisecond, Passed: true},
		},
		Assertions: []AssertionResult{
			{StepIndex: 2, Dialog: "default", Result: assertpkg.Result{
				Rule:   types.AssertRule{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertPresent},
				Passed: true,
				Actual: "<sip:foo@bar.com>",
			}},
		},
		DialogTransitions: []DialogTransition{
			{Name: "default", Transitions: "init -> dialing -> answered -> terminating -> terminated"},
		},
	}

	md := RenderFunctional(result)
	assert.Contains(t, md, "# basic-call")
	assert.Contains(t, md, "**Result:** PASS")
	assert.Contains(t, md, "UAC -> DUT: INVITE")
	assert.Contains(t, md, "Contact")
	assert.Contains(t, md, "init -> dialing")
}

func TestFunctionalReportFailed(t *testing.T) {
	result := FunctionalResult{
		Name:   "failed-test",
		Passed: false,
		Steps: []StepResult{
			{Index: 1, Label: "UAC -> DUT: INVITE", Passed: true},
			{Index: 2, Label: "DUT -> UAS: INVITE", Passed: false, Error: "timeout"},
		},
	}

	md := RenderFunctional(result)
	assert.Contains(t, md, "**Result:** FAIL")
	assert.Contains(t, md, "timeout")
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/report/ -v -run "TestFunctionalReport"`
Expected: FAIL — `RenderFunctional` not defined

- [ ] **Step 4: Implement functional markdown report**

```go
// pkg/report/functional.go
package report

import (
	"fmt"
	"strings"
)

// RenderFunctional produces a markdown report from a functional test result.
func RenderFunctional(r FunctionalResult) string {
	var b strings.Builder

	// Header
	fmt.Fprintf(&b, "# %s\n\n", r.Name)
	if r.Passed {
		b.WriteString("**Result:** PASS\n")
	} else {
		b.WriteString("**Result:** FAIL\n")
	}
	fmt.Fprintf(&b, "**Duration:** %s\n", r.Duration)
	if len(r.Dialogs) > 0 {
		fmt.Fprintf(&b, "**Dialogs:** %s\n", strings.Join(r.Dialogs, ", "))
	}

	// Steps table
	b.WriteString("\n## Steps\n\n")
	b.WriteString("| # | Dialog | Step | Duration | Result |\n")
	b.WriteString("|---|--------|------|----------|--------|\n")
	for _, s := range r.Steps {
		result := "pass"
		if !s.Passed {
			result = fmt.Sprintf("FAIL: %s", s.Error)
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n", s.Index, s.Dialog, s.Label, s.Duration, result)
	}

	// Assertions table
	if len(r.Assertions) > 0 {
		b.WriteString("\n## Assertions\n\n")
		b.WriteString("| # | Dialog | Assertion | Expected | Actual | Result |\n")
		b.WriteString("|---|--------|-----------|----------|--------|--------|\n")
		for _, a := range r.Assertions {
			result := "pass"
			if !a.Result.Passed {
				result = fmt.Sprintf("FAIL: %s", a.Result.Error)
			}
			expected := fmt.Sprintf("%s %s %s", a.Result.Rule.Subject, a.Result.Rule.Operator, a.Result.Rule.Value)
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s |\n",
				a.StepIndex, a.Dialog, a.Result.Rule.Domain, expected, a.Result.Actual, result)
		}
	}

	// Media table
	if len(r.Media) > 0 {
		b.WriteString("\n## Media\n\n")
		b.WriteString("| Dialog | Participants | Duration | Bidirectional | SSRC Stable | SRTP | Codec | Audio Score |\n")
		b.WriteString("|--------|-------------|----------|---------------|-------------|------|-------|-------------|\n")
		for _, m := range r.Media {
			bidir := "no"
			if m.Bidirectional {
				bidir = "yes"
			}
			ssrc := "no"
			if m.SSRCStable {
				ssrc = "yes"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %.2f |\n",
				m.Dialog, m.Participants, m.Duration, bidir, ssrc, m.SRTP, m.Codec, m.AudioScore)
		}
	}

	// Dialog transitions
	if len(r.DialogTransitions) > 0 {
		b.WriteString("\n## Dialog Transitions\n\n")
		b.WriteString("| Dialog | Transitions |\n")
		b.WriteString("|--------|------------|\n")
		for _, dt := range r.DialogTransitions {
			fmt.Fprintf(&b, "| %s | %s |\n", dt.Name, dt.Transitions)
		}
	}

	return b.String()
}
```

- [ ] **Step 5: Run tests to verify they pass**

Run: `cd /home/jarrod/.local/dev/sipmaid && go test ./pkg/report/ -v`
Expected: ALL PASS

- [ ] **Step 6: Commit**

```bash
cd /home/jarrod/.local/dev/sipmaid
git add pkg/report/types.go pkg/report/functional.go pkg/report/report_test.go
git commit -m "feat: functional markdown report with extended result types — steps, assertions, media, dialog transitions"
```

---

## Remaining Phases (Task 10+)

The following tasks complete the implementation but depend on the parser + dialog + assert foundation from Phases 1-5:

### Task 10: Endpoint refactor — extract dialog state to Manager
- Extract single-dialog fields from `diago.go` into `dialog.Manager`
- Each endpoint owns a `dialog.Manager` instead of flat callID/tag fields
- Multi-dialog: each `@dialog` name gets its own dialog state
- Existing tests continue to work (implicit `default` dialog)

### Task 11: Functional runner — integrate dialog tracking and assertions
- Update `runner.go` to use `dialog.Manager` for dialog context per step
- After each step, evaluate `step.Assertions` using the assert package
- Add assertion results to `StepResult`
- Variable interpolation resolves `{dialog.*}` via `Manager.Resolve()`

### Task 12: Media collectors
- Create `pkg/media/collector.go` — hooks into diago `RTPSession` via `OnReadRTCP`
- Tracks SSRC stability, RTCP counts, energy levels, CN detection
- Create `pkg/media/stats.go` — the `Stats` struct
- Runner starts/stops collectors during media steps
- Media assertions evaluate against collected stats

### Task 13: Benchmark runner
- Create `pkg/runner/benchmark.go`
- Token bucket rate limiter for CPS control
- Worker pool with concurrency limit
- Ramp controller adjusts rate over time
- Each worker: generate numbers → create ephemeral endpoints → run template → report
- Stats aggregator: CPS, latency percentiles, success/failure by category

### Task 14: Benchmark markdown report
- Create `pkg/report/benchmark.go`
- Summary, latency, ramp, failures (SIP/assertion/transport/runner), media sampling

### Task 15: CLI updates
- Add `validate` subcommand
- Update `run` to support benchmark output
- Wire validation into the run pipeline (validate before execute)

### Task 16: Integration and backward compatibility tests
- End-to-end test: parse → validate → run functional test with dialog + assertions
- End-to-end test: parse → validate → run benchmark with number generation
- Backward compatibility: existing v0.1.x test files (`tests/basic-call.md`, `tests/two-party-call.md`, `tests/three-party-dut.md`, `tests/media-call.md`) must parse, validate, and produce the same step sequence as before. No `@dialog`, no `@assert.*`, no benchmark annotations — these use the implicit `default` dialog and flow-only pass/fail. This is the regression safety net for the entire refactor.

---

## Self-Review Checklist

1. **Spec coverage**: Types (Task 1), Dialog (Tasks 2-3), Generate (Task 4), Assert (Tasks 5-6), Parser (Task 7), Validate (Task 8), Report (Task 9), Endpoint refactor (Task 10), Runner (Task 11), Media (Task 12), Benchmark (Tasks 13-14), CLI (Task 15). All spec sections covered.

2. **Placeholder scan**: Tasks 10-16 are outlined but not fully code-specified. This is intentional — they depend on the foundation from Tasks 1-9 and the exact implementation details will be informed by those tasks. The first 9 tasks are fully specified with code.

3. **Type consistency**: `AssertRule`, `AssertDomain`, `AssertOp` used consistently across types, parser, assert, and validate. `dialog.Manager` API (`Set`, `Active`, `ActiveName`, `Get`, `Resolve`, `Names`) consistent between Task 3 and Task 11. `GenerateConfig`, `GenerateType` consistent between Task 1 and Task 4.
