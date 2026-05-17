# Sipmaid v2 Integration Plan (Tasks 10-16)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Wire the v2 packages (dialog, assert, validate, generate, report) into the functional runner and execution pipeline. After this plan, a test file with `@dialog`, `@assert.*`, and `@sdp.*` annotations will execute end-to-end with assertions evaluated and markdown reports produced.

**Prereq:** Tasks 1-9 from the Phase 1 plan are complete. All packages exist and pass tests in isolation.

**Branch:** `feat/v2-design` in `/home/jarrod/.local/dev/sipmaid`

---

## Task 10: Endpoint refactor — multi-dialog support

Extract single-dialog state from `pkg/endpoint/diago.go` into `pkg/dialog/manager.go`. Each endpoint owns a `dialog.Manager`. The endpoint delegates dialog state tracking (call-id, tags, route set) to the manager while keeping SIP transport mechanics.

**Files:**
- Modify: `pkg/endpoint/diago.go`
- Modify: `pkg/endpoint/endpoint.go` (extend interface)
- Modify: `pkg/dialog/manager.go` (add Track method)
- Modify: `pkg/dialog/state.go` (add RouteSet, RemoteURI fields)
- Modify: `pkg/dialog/dialog_test.go`
- Modify: `pkg/endpoint/endpoint_test.go`

### What changes

**dialog.State** gets new fields (currently only has Name, Phase, CallID, LocalTag, RemoteTag, CSeq):
```go
RouteSet  []string // Record-Route URIs (stored as strings to avoid sipgo dependency)
RemoteURI string   // Remote Contact URI
Established bool   // Dialog confirmed (2xx + ACK)
```

**dialog.Manager** gets Track method:
```go
// Track updates the active dialog state from SIP message metadata.
// Called by the endpoint after sending/receiving messages.
func (m *Manager) Track(callID, localTag, remoteTag, remoteURI string, routeSet []string)
```

This avoids importing sipgo into pkg/dialog — the endpoint extracts strings from sip.Message and passes them to Track.

**Diago endpoint** changes:
- Replace flat fields (`callID`, `dialogFromTag`, `dialogToTag`, `dialogRouteSet`, `dialogRemoteURI`, `dialogEstablished`) with `dialogs *dialog.Manager`
- `sendRequest()` reads from `dialogs.Active()` instead of flat fields
- `captureDialogState()` calls `dialogs.Track()` instead of setting flat fields
- New method `SetDialog(name string)` that calls `dialogs.Set(name)` — the runner calls this before each step

**Endpoint interface** extends:
```go
SetDialog(name string)         // switch active dialog context
DialogManager() *dialog.Manager // expose for variable resolution
```

**Mock endpoint** gets stub implementations.

### Steps

- [ ] **Step 1: Add fields to dialog.State and Track to Manager**

Add `RouteSet`, `RemoteURI`, `Established` to State. Add Track method to Manager. Write tests:

```go
func TestManagerTrack(t *testing.T) {
	m := NewManager()
	m.Set("original")
	m.Track("call-123", "from-tag", "to-tag", "sip:foo@bar.com", []string{"sip:proxy@p.com"})

	s := m.Active()
	assert.Equal(t, "call-123", s.CallID)
	assert.Equal(t, "from-tag", s.LocalTag)
	assert.Equal(t, "to-tag", s.RemoteTag)
	assert.Equal(t, "sip:foo@bar.com", s.RemoteURI)
	assert.Equal(t, []string{"sip:proxy@p.com"}, s.RouteSet)
}
```

Run: `go test ./pkg/dialog/ -v`

- [ ] **Step 2: Extend Endpoint interface**

Add `SetDialog(name string)` and `DialogManager() *dialog.Manager` to the Endpoint interface. Add stub implementations to Mock. Verify compile:

Run: `go build ./...`

- [ ] **Step 3: Refactor Diago endpoint to use dialog.Manager**

Replace the 6 flat dialog fields with `dialogs *dialog.Manager`. In `Start()`, initialize `dialogs = dialog.NewManager()` and `dialogs.Set("default")`.

Refactor `sendRequest()`:
- Line ~354: replace `d.dialogEstablished` with `d.dialogs.Active().Established`
- Lines ~387-419: replace `d.dialogFromTag`/`d.dialogToTag` with `d.dialogs.Active().LocalTag`/`.RemoteTag`
- Lines ~421-426: replace `d.dialogRouteSet` with route set from active dialog
- Replace `d.callID` with `d.dialogs.Active().CallID`
- Replace `d.cseq` with `d.dialogs.Active().CSeq`

Refactor `captureDialogState()`:
- Replace flat field assignments with `d.dialogs.Track(callID, localTag, remoteTag, remoteURI, routeSet)`
- Set `d.dialogs.Active().Established = true`

Add `SetDialog(name string)` method:
```go
func (d *Diago) SetDialog(name string) {
	d.dialogs.Set(name)
}

func (d *Diago) DialogManager() *dialog.Manager {
	return d.dialogs
}
```

- [ ] **Step 4: Run all tests**

Run: `go test ./... -v 2>&1 | tail -30`

Existing endpoint tests (diago_integration_test.go, endpoint_test.go, srtp_test.go, tls_test.go) must still pass — they use the implicit "default" dialog.

- [ ] **Step 5: Commit**

```
git commit -am "refactor: extract dialog state from diago to dialog.Manager"
```

---

## Task 11: Runner integration — dialog tracking and assertion evaluation

Wire dialog.Manager, assertion evaluation, and variable resolution into the functional runner's step loop.

**Files:**
- Modify: `pkg/runner/runner.go`
- Modify: `pkg/runner/runner_test.go`

### What changes

**Runner struct** gets new fields:
```go
type Runner struct {
	td        *types.TestDefinition
	endpoints map[string]endpoint.Endpoint
	dm        *dialog.Manager    // NEW: multi-dialog tracking
	vars      *variables.Variables // NEW: for {dialog.*} resolution
}
```

**New() constructor** updated:
```go
func New(td *types.TestDefinition, endpoints map[string]endpoint.Endpoint, vars *variables.Variables) *Runner
```

**Result type** extended to produce report.FunctionalResult-compatible data:
```go
type Result struct {
	Name       string
	Passed     bool
	Duration   time.Duration
	Steps      []StepResult
	Assertions []AssertResult // NEW
	Dialogs    []string       // NEW: dialog names in order
	Error      error
}

type AssertResult struct {
	StepIndex int
	Dialog    string
	Result    assert.Result
}

type StepResult struct {
	// existing fields...
	Dialog string // NEW
}
```

**Run() method** updated step loop:
```go
for _, step := range r.td.Steps {
	// 1. Dialog context
	if step.Dialog != "" {
		r.dm.Set(step.Dialog)
		// Tell endpoints to switch dialog
		for _, ep := range r.endpoints {
			ep.SetDialog(step.Dialog)
		}
	}

	// 2. Resolve variables including {dialog.*} refs
	resolvedStep := r.resolveStep(step)

	// 3. Execute step (existing logic)
	sr := r.executeStep(ctx, resolvedStep)
	sr.Dialog = r.dm.ActiveName()

	// 4. Evaluate assertions
	for _, rule := range step.Assertions {
		ar := r.evaluateAssertion(rule, sr)
		result.Assertions = append(result.Assertions, ar)
		if !ar.Result.Passed {
			failed = true
			result.Passed = false
		}
	}

	// 5. Existing failure handling
	if !sr.Passed {
		failed = true
		result.Passed = false
	}
}
```

**New method: resolveStep()** — resolves `{dialog.*}` references in step.Headers:
```go
func (r *Runner) resolveStep(step types.Step) types.Step {
	if len(step.Headers) == 0 {
		return step
	}
	resolved := step
	resolved.Headers = make(map[string]string, len(step.Headers))
	for k, v := range step.Headers {
		resolved.Headers[k] = r.resolveVars(v)
	}
	return resolved
}

func (r *Runner) resolveVars(s string) string {
	// First resolve {dialog.*} via dialog manager
	s = r.vars.Resolve(s) // handles {pod_ip} etc
	// Then resolve {dialog.*} refs
	// Find {dialog.name.field} patterns and resolve via dm.Resolve()
	// ... string replacement loop ...
	return s
}
```

**New method: evaluateAssertion()** — dispatches to assert package:
```go
func (r *Runner) evaluateAssertion(rule types.AssertRule, sr StepResult) AssertResult {
	// Extract headers/SDP from the received message
	// Call assert.EvaluateHeader, assert.EvaluateSDP, etc.
	// Return AssertResult with step context
}
```

Note: evaluateAssertion needs access to the actual SIP message (headers, SDP body) from the step execution. This means executeExpect and executeResponse need to return the received message data, not just pass/fail. The Expect() method already returns `types.Step` which has Headers — but those are the step's declared headers, not the received message's headers. **The Endpoint interface or the expect result needs to carry received message data.**

This is the key integration challenge. Options:
1. Add a `ReceivedHeaders map[string]string` and `ReceivedBody []byte` to types.Step (returned by Expect)
2. Add a `LastReceived() (headers map[string]string, body []byte)` method to the Endpoint interface
3. Extend StepResult to carry received data

Option 2 is cleanest — add to the Endpoint interface:
```go
LastReceivedHeaders() map[string]string
LastReceivedBody() []byte
```

The Diago endpoint stores the last received message's headers and body, the runner reads them after Expect() returns.

### Steps

- [ ] **Step 1: Add LastReceivedHeaders/Body to Endpoint interface and Diago**

Extend the interface. In Diago, store headers and body from received messages in matchMsg(). Mock returns empty maps.

- [ ] **Step 2: Write runner integration tests**

Test that:
- Dialog name propagates to StepResult
- Assertions are evaluated after step execution
- Variable resolution replaces {dialog.*} refs
- Failed assertion stops the run

Use Mock endpoints with QueueResponse to simulate SIP exchanges.

- [ ] **Step 3: Update Runner struct and New() constructor**

Add `dm *dialog.Manager` and `vars *variables.Variables`. Update callers in run.go.

- [ ] **Step 4: Implement dialog tracking in Run()**

Before each step, check step.Dialog and call dm.Set() + endpoint.SetDialog().

- [ ] **Step 5: Implement assertion evaluation**

After each step, evaluate step.Assertions using assert.EvaluateHeader/SDP/Body with data from endpoint.LastReceivedHeaders/Body.

- [ ] **Step 6: Implement variable resolution**

resolveStep() replaces {dialog.*} patterns in step.Headers using dm.Resolve().

- [ ] **Step 7: Update Result types**

Add Dialog to StepResult, add Assertions to Result.

- [ ] **Step 8: Run all tests**

Run: `go test ./... -v 2>&1 | tail -30`

- [ ] **Step 9: Commit**

```
git commit -am "feat: runner integration — dialog tracking, assertion evaluation, variable resolution"
```

---

## Task 12: Run.go wiring and report output

Wire validation, variable resolution, and markdown report into the execution pipeline.

**Files:**
- Modify: `run.go`
- Modify: `pkg/report/report.go` (or replace Console with markdown)

### What changes

**run.go Run() function:**
1. After parsing, call `validate.Validate(td)` and fail fast on errors
2. Pass `vars` to `runner.New(td, endpoints, vars)` (currently vars is only used for participant resolution)
3. Convert `runner.Result` to `report.FunctionalResult` and call `report.RenderFunctional()`
4. Write markdown report to file and stdout

### Steps

- [ ] **Step 1: Add validation to run pipeline**
- [ ] **Step 2: Pass variables to runner**
- [ ] **Step 3: Wire markdown report output**
- [ ] **Step 4: Run all tests**
- [ ] **Step 5: Commit**

---

## Task 13: Parser and validator bug fixes

Address findings 4 and 5 — parser silently drops malformed assertions, validator missing SDP checks.

**Files:**
- Modify: `pkg/parser/parser.go`
- Modify: `pkg/validate/validate.go`
- Modify: `pkg/parser/parser_test.go`
- Modify: `pkg/validate/validate_test.go`

### What changes

**Parser:** When parseAssertAnnotation returns false (unrecognized annotation), add the raw line to a warnings list on TestDefinition (new field: `Warnings []string`). This surfaces typos without breaking parsing.

**Validator:** Add SDP assertion subject validation — known subjects are: crypto, codec, direction, rtcp-mux, telephone-event, cn, ice-ufrag, ice-pwd, candidate, profile. Unknown subjects are validation errors.

### Steps

- [ ] **Step 1: Write tests for parser warnings on bad assertions**
- [ ] **Step 2: Add Warnings field to TestDefinition, parser populates it**
- [ ] **Step 3: Write tests for SDP subject validation**
- [ ] **Step 4: Add SDP subject check to validator**
- [ ] **Step 5: Run all tests, commit**

---

## Task 14: CLI updates

Add validate subcommand that runs parse + validate and reports errors. Update run to validate before execution.

**Files:**
- Modify: `cmd/sipmaid/validate.go`
- Modify: `cmd/sipmaid/run.go`

### Steps

- [ ] **Step 1: Update validate command to call validate.Validate()**
- [ ] **Step 2: Update run command to validate before executing**
- [ ] **Step 3: Test manually with existing test files**
- [ ] **Step 4: Commit**

---

## Task 15: Media collectors (scope definition)

Create `pkg/media/collector.go` that hooks into diago's RTPSession to collect per-participant stats during media phases. This task requires detailed planning once the runner integration (Task 11) is stable, because the collector lifecycle (start/stop per media step) depends on how the runner orchestrates media phases.

**Deferred until Tasks 10-12 are complete and tested.**

---

## Task 16: Integration tests

End-to-end tests that exercise the full pipeline: parse → validate → run with dialog + assertions.

**Files:**
- Create: `pkg/runner/integration_v2_test.go`

### Steps

- [ ] **Step 1: Write integration test with multi-dialog mock scenario**

Parse a test file with `@dialog`, `@assert.header`, `@assert.sdp.*` annotations. Run against Mock endpoints. Verify assertions are evaluated and results contain dialog info.

- [ ] **Step 2: Write integration test for backward compatibility**

Parse and run existing test files (tests/basic-call.md, tests/two-party-call.md). Verify they produce the same results as before.

- [ ] **Step 3: Run full suite, commit**
