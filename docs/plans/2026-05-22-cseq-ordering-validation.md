# Plan: CSeq-Based Signaling-Order Validation

**Date:** 2026-05-22
**Status:** Implemented in `a734b7d` (v0.1.12). v6: precise matchMsg insertion site and parser edge cases

## Decision Record

<<<<<<< v1 — parser-side pairing
Initial draft proposed populating `Step.ExpectedCSeqMethod` at parse
time via a LIFO stack keyed on `(From, To)`.
||||||| codex review v1
v1 BLOCKERs: Mock.Expect can't carry CSeq; (From, To) ignores @dialog.
v1 HIGHs: discarded mismatched messages; unsupported "current tests pair cleanly" claim; empty-key silent fallback.
v1 LOW: runner-time simpler than parser-time.
=======
v2 — runner-side pairing keyed on `step.Dialog`; Diago-only validation; requeue buffer for CSeq mismatches.
||||||| codex review v2
v2 BLOCKER: `step.Dialog` is set ONLY on the annotated step; subsequent unannotated steps inherit the active dialog via `r.dm`. Keying on raw `step.Dialog` misses inherited-dialog steps.
v2 HIGH: requeue only covers CSeq-mismatch responses; out-of-order responses by status code are still discarded by the existing drain loop. Pre-existing limitation, but v2 didn't acknowledge it explicitly.
v2 LOW: "No AST schema change" is overstated — adding one additive field to `types.Step` is still a schema change.
=======
v3 — pair key uses `r.dm.ActiveName()` at execution time (honors inheritance); requeue scoped explicitly to CSeq mismatches with pre-existing drain behavior called out; schema change acknowledged.
||||||| user feedback
"i think cseq should be a basic transparent default.. and only a cseq override (where someone wants to test a bad scenario etc) should it bubble up into the test plan"
=======
v4 — adds `@cseq <method>` / `@cseq skip` scenario annotation. Default scenarios stay unchanged.
||||||| codex review v4
v4 HIGH #1: `@cseq` was misplaced in `parseAssertAnnotation`; belongs in `applyStepAttrs` (non-assert annotation pipeline).
v4 HIGH #2: Internal contradiction — annotation described as also applying to outbound sends, then declared sender-side out of scope. Pick one story.
v4 MEDIUM #3: matchMsg currently mutates negotiated SDP / last-received state BEFORE returning a match decision; CSeq validation must run earlier so a rejected mismatch is side-effect-free.
v4 MEDIUM #4: TestRunnerCSeqOverride against Mock can't prove validation behavior because Mock skips CSeq. Need a Diago-level override test.
v4 LOW #7: Need explicit handling for malformed `@cseq` values (bare key, whitespace-only).
v4 LOW #8: "Does NOT add scenario syntax" claim is now stale — `@cseq` IS new syntax.
=======
v5 — annotation in applyStepAttrs; receive-side ONLY; CSeq check runs BEFORE side-effects; Diago-level override test added; malformed-annotation handling; stale syntax claim removed.
||||||| codex review v5
v5 MEDIUM: matchMsg insertion is "top of response branch" — too early. Real shape is `if StatusCode > 0` then `if StatusCode == step.StatusCode` then side effects. CSeq check must go BETWEEN the status-code-equality check and the side effects — otherwise a wrong-status response gets misclassified as CSeq mismatch and stashed.
v5 LOW: Repeated `@cseq` on same step and sentinel normalization (`skip` vs `SKIP`, whitespace) unspecified.
=======
v6 — matchMsg insertion site pinned precisely between status-code equality check and side effects; duplicate-annotation rule (last-wins + warning) and sentinel normalization (trim + lowercase before comparing to "skip") specified.
>>>>>>> v6

## Goal

Make response-step matching transaction-accurate. Today, `Expect()`
matches an incoming response by `StatusCode/Type` alone. A 200 OK in
the scenario is satisfied by ANY 200 OK on the wire, even if the
actual message belongs to a different transaction.

After this change: a response step matches only when the received
SIP message's `CSeq` method (RFC 3261 §8.1.1.5, §17.1.3) equals the
method of the request the scenario implies it is acknowledging.

**Design principle (user direction):** CSeq is a **transparent
default** — scenarios do not mention it; the runner infers it from
request/response pairing automatically. CSeq surfaces in the
scenario syntax ONLY via an explicit `@cseq <method>` override,
which the test author uses to test bad-scenario shapes (a
deliberately wrong-CSeq response from a DUT or a sipmaid-controlled
endpoint).

## User Constraints (verbatim)

- "no tests themselves should have to change"
- "everything should continue to pass"

Both translate to: scenarios stay as-is; pairing is inferred
automatically; validation only fires where it makes sense (real SIP
wire, not the Mock test double).

## Approach: Runner-Side Pairing, Dialog-Scoped, Diago-Only

```
parser → AST (unchanged)
            │
            ▼
runner.Run loop
            │
            ├─ maintain per-(dialog) request stacks
            ├─ on each response step, infer ExpectedCSeqMethod
            ├─ stamp it onto the step copy passed to Expect
            │
            ▼
endpoint.Expect (Diago)
            │
            └─ matchMsg validates received CSeq method against
               step.ExpectedCSeqMethod
               (Mock endpoint: ignored — no SIP wire)
```

Three architectural shifts from v1:

1. **Pairing lives in the runner, not the parser.** One additive
   schema change (`ExpectedCSeqMethod` on `types.Step`), but no
   parser/AST logic touched. Works for parsed scenarios AND
   manually-constructed `types.TestDefinition` values (the
   runner-test mocks).
2. **Stack key is `(activeDialog, From, To)`** where `activeDialog =
   r.dm.ActiveName()` AT THE TIME OF STEP EXECUTION (not
   `step.Dialog`). The runner already inherits dialog forward —
   `@dialog name` SETS the active dialog and subsequent unannotated
   steps inherit it via `dialog.Manager`. Keying on raw `step.Dialog`
   would be wrong because most steps in a named-dialog flow have an
   empty `step.Dialog` field. Use `r.dm.ActiveName()` after the
   existing `if step.Dialog != "" { r.dm.Set(...) }` block at
   `runner.go:110`.
3. **Validation is Diago-only.** Mock endpoints synthesize responses
   without a SIP wire — they have no CSeq. Mock.Expect ignores
   `ExpectedCSeqMethod`. Existing runner_test.go tests stay green.

## Pairing Algorithm (runner runtime)

The runner walks steps in order via the existing `Run` loop. Add
bookkeeping:

```go
type Runner struct {
    // ... existing fields ...

    // cseqPending tracks request methods awaiting their final response
    // per dialog + sender→receiver direction. Stack of method strings;
    // top is the most recent unfinalized request.
    cseqPending map[cseqKey][]string
}
type cseqKey struct { dialog, from, to string }
```

**Pairing site:** insert AFTER the existing dialog set block
(`runner.go:110-116`), so the active dialog is current when we
compute the key. Use `r.dm.ActiveName()` — NOT `step.Dialog` — so
inherited-dialog steps pair against the right dialog stack.

For each step before executing:

- **Request step** (`StepTypeSend`):
  - `key := cseqKey{r.dm.ActiveName(), step.From, step.To}`
  - If `Method == "ACK"` — pop top of `cseqPending[key]` if it's an
    INVITE (already-finalized — pop is a no-op of any other state).
    No expected-CSeq stamping on the ACK itself.
  - Else push `Method` onto `cseqPending[key]`.

- **Response step** (`StepTypeResponse`):
  - `key := cseqKey{r.dm.ActiveName(), step.To, step.From}` (reverse).
  - Peek `cseqPending[key]`.
  - If non-empty: stamp `resolvedStep.ExpectedCSeqMethod = top`.
  - If empty (orphan response): `ExpectedCSeqMethod` stays empty;
    validation skipped for this step (explicit v1 limitation — see
    "Out of Scope" below).
  - On a final response (≥200), pop the request AFTER stamping. On
    provisional (1xx), leave the request in place so the subsequent
    final also stamps.

The stamped step is then passed to `executeExpect`/`endpoint.Expect`.

**Why `r.dm.ActiveName()` not `step.Dialog`:** the existing runner
behavior at `runner.go:110-116` sets the active dialog ONLY on a
step that explicitly carries the `@dialog` annotation. Subsequent
unannotated steps run with that dialog still active. Codex v2
review identified this — if we keyed on raw `step.Dialog`, only the
annotated step pairs against the named dialog stack; every
inherited-dialog step would fall into `"default"` and collide.

## Override Syntax — `@cseq <method>` (RECEIVE-SIDE ONLY for v1)

Optional annotation on a **response step that observes an inbound
message**. Overrides the inferred CSeq method that the validator
expects to see on the wire. v1 scope: this is RECEIVE-SIDE
validation override only. Sender-side override (making sipmaid
emit a deliberately-wrong CSeq) is out of scope and tracked
separately.

**Syntax:**

```
UAC->>DUT: INVITE
DUT->>UAC: 200 OK
%% @cseq BYE
```

Says: the test EXPECTS this inbound 200 OK from the DUT to carry
CSeq method `BYE`. If the DUT actually sends `BYE`, the test
passes. If it sends `INVITE` (correct per RFC), the test fails
because the override expectation was not met. This is the
mechanism for asserting DUT misbehavior or for confirming a
known-bad path.

**Semantics:**

- **No `@cseq` annotation (default, 99% of cases):** runner infers
  `ExpectedCSeqMethod` via pairing. Validation runs automatically.
- **`@cseq <method>` annotation on a response step:** overrides the
  inferred value. The validator compares the received CSeq method
  to the override; mismatch fails the step.
- **`@cseq skip`:** disables CSeq validation for this step entirely
  (accept any CSeq). Useful when the system under test produces a
  CSeq the test does not want to constrain.
- **`@cseq <method>` on a request step (outbound):** **NOT
  SUPPORTED in v1.** Parser emits a warning ("@cseq override on
  request step is sender-side; not supported in this release").
  Field is still populated for forward compatibility; runner does
  not act on it.

**Schema for the override:**

```go
type Step struct {
    // ... existing ...

    // ExpectedCSeqMethod is the CSeq method (INVITE, BYE, ...) the
    // runner stamps via request/response pairing. Empty on request
    // steps and on response steps the runner could not pair.
    ExpectedCSeqMethod string

    // CSeqOverride is the optional `@cseq <method>` value supplied
    // by the scenario. When non-empty, it overrides the inferred
    // ExpectedCSeqMethod for this step. The special value "skip"
    // disables CSeq validation for the step.
    CSeqOverride string
}
```

Resolution order in the runner / Diago.matchMsg:
1. If `step.CSeqOverride == "skip"` → no validation
2. Else if `step.CSeqOverride != ""` → validate against the override
3. Else if `step.ExpectedCSeqMethod != ""` → validate against the
   inferred value (default path)
4. Else (orphan response, no inference possible) → no validation

**Parser placement (codex v4 HIGH #1):** the `@cseq` annotation is
NOT an assertion. It belongs in the non-assert step-attribute
pipeline: parsed by the existing annotation tokenizer and applied
via `applyStepAttrs` (parser.go around line 516). The
`parseAssertAnnotation` path is only for `assert.*` keys.

**Warning emission wiring:** `applyStepAttrs` today does not have
direct access to `td.Warnings`. Implementer must either (a) pass
the `*TestDefinition` (already in scope at the top of the parse
loop) into `applyStepAttrs`, or (b) collect warnings into a
slice the caller drains after `applyStepAttrs` returns. Either is
fine; the contract is just that the warning surfaces in the
returned `td.Warnings` slice so test output shows duplicates and
malformed annotations.

**Malformed annotation handling:**
- Bare `%% @cseq` (no value) → parser emits a warning, field stays
  empty
- Whitespace-only value → same: warning, empty field
- Unknown SIP method ("foo", "TRANSFER") → field populated as-given
  for forward compatibility; the validator at runtime simply
  rejects all wire CSeqs that don't match the literal string
- `@cseq skip` → recognized as the sentinel value, no warning
- **Sentinel normalization:** before comparison, the parser trims
  whitespace and lowercases the value. So `@cseq skip`,
  `@cseq SKIP`, `@cseq  Skip  ` all resolve to the same `"skip"`
  sentinel internally. SIP methods are uppercased by convention,
  but the runtime validator uses `strings.EqualFold` already, so
  case is non-issue for non-sentinel values.
- **Duplicate annotation on the same step:** parser keeps the
  last `@cseq` value (matches general "last-write-wins" semantics
  for step-level annotations) AND emits a warning
  ("duplicate @cseq annotation; using the last value"). Authors
  rarely intend duplicates; the warning surfaces accidents
  without breaking the test.

**Override use cases (motivating examples):**

1. *DUT misbehavior assertion (the v1 use case):*
   ```
   UAC->>DUT: INVITE
   DUT->>UAC: 200 OK
   %% @cseq BYE
   ```
   sipmaid EXPECTS the DUT to emit a 200 with CSeq=BYE. If it
   does, test passes (asserts the misbehavior the test was
   designed to catch). If the DUT sends CSeq=INVITE (correct),
   test fails because the override expectation was not met.

2. *Tolerating ambiguous transactions:*
   ```
   UAC->>UAS: INVITE
   UAS->>UAC: 200 OK
   %% @cseq skip
   ```
   Skip CSeq validation for this step. Useful when the system
   under test produces a CSeq the test does not want to constrain.

3. *Future: sipmaid as malformed peer (out of v1):*
   ```
   UAC->>UAS: INVITE
   UAS->>UAC: 200 OK
   %% @cseq BYE   <-- on outbound from controlled UAS — NOT in v1
   ```
   Would drive sipmaid's UAS to emit a deliberately-wrong CSeq.
   Requires sendResponse hook. Tracked in "Out of Scope".

## Runner-Side Validation (Diago)

In `pkg/endpoint/diago.go` `matchMsg`:

**Critical ordering (codex v4 MEDIUM, refined in v5 review):** the
CSeq validation must run:
1. AFTER the status-code-equality check (`msg.response.StatusCode
   == step.StatusCode` at current `pkg/endpoint/diago.go:1643`), so
   that a wrong-status response is rejected for the right reason
   and NOT classified as a CSeq mismatch (which would then be
   stashed by the requeue logic — wrong behavior).
2. BEFORE any state-mutating side effects: SDP parsing,
   `captureLastReceived`, `negotiatedSDP` updates (lines 1644-1656
   in the current code).

Concretely the insertion site is the small window between line
1643 (status code matches) and line 1644 (start of side-effect
work).

```go
// Inside matchMsg, response branch. AFTER status-code equality,
// BEFORE captureLastReceived / SDP parsing / negotiatedSDP updates.
if msg.response.StatusCode != step.StatusCode {
    return false, types.Step{}
}

// --- NEW: CSeq validation ---
expected := step.ExpectedCSeqMethod
switch strings.ToLower(strings.TrimSpace(step.CSeqOverride)) {
case "":
    // no override; use inferred
case "skip":
    expected = "" // validation disabled
default:
    expected = step.CSeqOverride
}
if expected != "" && msg.response != nil {
    actualCSeq := cseqMethodFromHeader(msg.response)
    if !strings.EqualFold(actualCSeq, expected) {
        return false, types.Step{}  // no state mutation has occurred
    }
}
// --- existing side-effect code continues here ---
// d.captureLastReceived(...)
// SDP parsing
// negotiatedSDP update
```

`Mock.Expect` is **not** touched. Mock-based tests construct
`types.Step` responses with no SIP message backing them; ignoring
`ExpectedCSeqMethod` there preserves their behavior.

## Mismatched-Message Handling

Today `Diago.matchMsg` drains a non-matching message from the
`incoming` channel and discards it. Under stricter CSeq matching, a
not-yet-due response could be discarded prematurely.

**Mitigation (scoped to CSeq-mismatch only):** when `matchMsg`
returns false specifically because of CSeq mismatch (status code and
type otherwise match), requeue the message into a small bounded
stash on the Diago endpoint. Subsequent `Expect` calls check the
stash before pulling from `incoming`, and pop matching messages out
of it.

Cap stash at 100; on overflow drop oldest with a log line. The cap
guards against runaway message accumulation in degenerate scenarios.

**Pre-existing limitation acknowledged (not solved by this plan):**
the existing drain loop ALSO discards any non-matching message —
including status-code mismatches and out-of-order responses to
different transactions. Codex v2 review flagged this as a broader
HIGH; this plan does NOT widen the stash beyond CSeq mismatches.
Rationale:
- Today's tests already rely on in-order arrival (they pass with
  status-only matching). They have no way to exercise the
  out-of-order discard path without scenario changes.
- Adding general-purpose message stashing changes existing
  pass/fail semantics and risks breaking tests that depend on
  discarding "wrong" messages.
- The CSeq-only stash is the minimum needed to keep "everything
  keeps passing" honest under the new validation.

If a future scenario or DUT actually exercises out-of-order
transactions, that becomes a separate workstream.

If no later step claims a stashed message before timeout, the test
fails with the existing timeout diagnostic plus a one-line
"unclaimed stashed message: 200 OK CSeq=BYE" record.

## Test Strategy

**Existing test scenarios:** zero changes required. The mock-based
runner tests stay green because Mock.Expect ignores
`ExpectedCSeqMethod`. The real-wire integration tests stay green
because their existing scenarios pair cleanly — but this requires
empirical verification, not assumption (see "Verification Gate"
below).

**New tests added by this change:**

1. **`pkg/parser/parser_test.go` — TestParseCSeqOverride**
   - Mermaid scenario with `@cseq BYE`, `@cseq skip`, and a plain
     step
   - Assert `step.CSeqOverride` populates correctly for each
   - Assert no warnings emitted

2. **`pkg/runner/cseq_pairing_test.go` — TestRunnerPairsCSeqByDialog**
   - Build `types.TestDefinition` covering:
     - `INVITE → 100 → 180 → 200` — all three responses stamped INVITE
     - `INVITE → 200 → ACK → BYE → 200` — first 200 INVITE, second 200 BYE
     - `INVITE → 100 → CANCEL → 200/CANCEL → 487/INVITE → ACK` —
       real shape from `e2e/tests/dut-cancel.md`
     - Two `@dialog`-scoped concurrent INVITEs between same parties
       — each dialog's responses pair to its own INVITE
     - **Inherited dialog case:** `@dialog original` annotation on
       INVITE step; subsequent 200 OK step has no annotation; the
       200 must still stamp INVITE under `original` (proves
       `r.dm.ActiveName()` keying works)
   - For each, assert the runner stamps `step.ExpectedCSeqMethod`
     with the expected SIP method on the response step (the field
     introduced by this plan, not `step.Method`)

3. **`pkg/runner/cseq_pairing_test.go` — TestRunnerCSeqOverrideStamping**
   - Confirms the runner stamps `CSeqOverride` correctly onto the
     resolved step before passing to Expect. Uses Mock endpoint —
     Mock ignores validation, but this test only proves the field
     plumbs through (not that validation honors it).

4. **`pkg/endpoint/diago_cseq_test.go` — TestDiagoCSeqOverridePrecedence (integration)**
   - Drives an actual Diago UAC + UAS over the loopback.
   - Sub-cases:
     - Inferred=INVITE, override="" → validator expects INVITE (wire matches: pass)
     - Inferred=INVITE, override=BYE → validator expects BYE.
       UAS sends correct CSeq=INVITE on the wire; UAC.Expect
       rejects (wire does not match override).
     - Inferred=INVITE, override=skip → validator accepts any
       CSeq, even a deliberately-wrong one stuffed via the
       lower-level construction hook.
     - Inferred="" (orphan), override=BYE → validator uses override.
   - Confirms that rejected wrong-CSeq messages do NOT mutate
     `LastReceivedHeaders` / `NegotiatedSDP` (no side effects on
     reject).

5. **`pkg/endpoint/diago_cseq_test.go` — TestDiagoCSeqValidation (integration)**
   - UAC sends INVITE; UAS sends a 200 OK with CSeq "2 BYE" (wrong)
     via a lower-level construction hook
   - UAC.Expect with `ExpectedCSeqMethod=INVITE` rejects it, times out
   - Then UAS sends a correct 200 OK with CSeq "1 INVITE"
   - UAC.Expect now passes

6. **`pkg/endpoint/diago_cseq_test.go` — TestDiagoCSeqStash (integration)**
   - UAS sends two responses interleaved: a late 200/BYE first, then
     200/INVITE. The expectation is for the INVITE response.
   - matchMsg rejects the BYE response (stashes it), accepts the INVITE
   - Subsequent BYE expectation pulls the stashed 200/BYE

7. **TestDiagoCSeqRejectIsSideEffectFree (integration)**
   - Confirms `LastReceivedHeaders` and `NegotiatedSDP` are unchanged
     after a rejected wrong-CSeq response — pins the codex v4
     MEDIUM #3 ordering requirement.

**Verification Gate:** before merging, run the FULL existing suite
with strict CSeq validation enabled, no flag gating:

```bash
go test -race ./...
go test -race -tags=integration -p 1 ./...
golangci-lint run ./...
```

Document any test that breaks. Fix or explicitly declare scope. Do
NOT merge with a "they probably pair fine" claim.

## Edge Cases & Handling

| Case | Handling |
|---|---|
| `INVITE → 200 → ACK → BYE → 200` | Final 2xx pops INVITE; ACK no-ops (already popped); BYE pushes; second 200 pops BYE. Both 200s pair correctly. |
| `INVITE → 100 → 180 → 200` | Provisionals stamp without popping; the final 200 pops. |
| Re-INVITE in established dialog (same `@dialog`) | Second INVITE pushes onto the same dialog's stack; its 200 pops it. |
| `INVITE → 100 → CANCEL → 200(CANCEL) → 487(INVITE) → ACK` | CANCEL pushes its own pending; 200/CANCEL pairs with CANCEL and pops it; 487 pairs with INVITE and pops it; ACK pops the INVITE (no-op, already popped). All four responses stamped correctly. |
| Parallel `@dialog`-scoped flows | Per-dialog stacks isolate them. |
| `Mock.Expect` callsites | Skipped — Mock has no CSeq. |
| Orphan response (no prior request) | `ExpectedCSeqMethod = ""`; validation skipped; the runner logs a one-line warning ("response step without prior request; CSeq validation skipped"). This is an explicit v1 limitation, not a silent escape hatch. |
| Forked dialogs (multiple final responses to one INVITE) | Out of scope for v1. INVITEs pop on first 2xx. If a 6xx follows after a 2xx, current behavior preserved (likely test error). |
| ACK to non-2xx | Absorbed by sipgo (Round 12 finding); never surfaces. Plan does not need to handle. |
| Diago not deployed (Mock-only tests) | Validation never fires. Mock test suite stays green. |

## Implementation Order

1. Add `ExpectedCSeqMethod string` and `CSeqOverride string` to
   `types.Step` (additive)
2. Extend `pkg/parser/parser.go` annotation parser with `@cseq
   <method>` (and `@cseq skip`) branch
3. Add `cseqPending` map + pairing logic to `Runner.Run` loop
4. Wire `step.ExpectedCSeqMethod` stamping into the resolved step
   passed to `executeExpect`
5. Extend `Diago.matchMsg` with the CSeq check honoring override
   precedence
6. Add the requeue buffer to `Diago` for CSeq-rejected-but-valid messages
7. **Verification Gate:** run `go test -race ./... && go test -race -tags=integration -p 1 ./...`. Fix or document any regression.
8. Add `pkg/parser/parser_test.go::TestParseCSeqOverride`
9. Add `pkg/runner/cseq_pairing_test.go` (covers both inference and override)
10. Add `pkg/endpoint/diago_cseq_test.go` (integration)
11. `golangci-lint run` clean

Estimated diff: ~150 LOC production + ~250 LOC tests. Small parser
change for the override annotation; no Mock change.

## Risks (explicit, codex-flagged)

- **Existing tests may rely on lax matching.** The "everything passes"
  constraint forces us to find any such case in the Verification Gate
  step, not after merge. The codex HIGH #4 stands: I will NOT claim
  the suite pairs cleanly without running it.

- **Cross-dialog flows that don't carry `@dialog` will pair under the
  `"default"` sentinel.** If a scenario implicitly uses parallel
  dialogs without naming them, they'd collide on the default stack.
  Today's scenarios that do this presumably already pass with lax
  matching; under strict matching they may not. Mitigation: the
  Verification Gate will surface this; the fix is to add `@dialog`
  to the scenario (which is a test change — violates the constraint).
  **Open question for user if it occurs:** accept the change to the
  scenario (it's a correctness fix), or carve out a per-dialog fallback?

- **Requeue buffer growth.** A misbehaving DUT or runaway test could
  fill the buffer indefinitely. Cap buffer size at 100; drop oldest
  on overflow with a log entry.

## What This Plan Explicitly Does NOT Do

- Change SIP wire behavior on the SEND side (no malformed-CSeq
  emission from sipmaid-controlled endpoints in v1)
- Modify existing test scenarios in any repo (zero churn to
  current tests)
- Replace sipgo's transaction layer matching
- Force authors to add CSeq annotations to scenarios that work
  today

This plan DOES add one new optional scenario annotation:
`%% @cseq <method>` / `%% @cseq skip`. It is opt-in only and
exclusively for tests that need to express bad-scenario
expectations.

## Out of Scope (acknowledged)

- **Sender-side CSeq method override on outbound requests/responses.**
  Today `Diago.sendRequest` and `sendResponse` derive the CSeq
  method from the actual SIP method. To make `@cseq BYE` actually
  TRANSMIT a 200 OK with CSeq=BYE (test scenario 1 in "Override use
  cases"), the send path needs a hook to override the CSeq method.
  This is a larger surgery into sipgo response construction. For
  v1, the receive-side override (test scenario 2) is fully working
  — that already covers DUT misbehavior testing, which is the
  primary motivating case.
- **Out-of-order responses by status code:** the general
  drain-on-mismatch behavior in `Diago.Expect` predates this plan;
  the CSeq-only stash is the narrow change. Widening to all
  mismatched would touch existing test behavior unpredictably.
- **Forking** (multiple final responses to one INVITE)
- **100rel / PRACK**
- **Runtime-order-inversion detection at parse time** — impossible
  statically; runtime stash handles it where it matters
- **CSeq number** (integer portion) — sipgo's transaction layer
  handles uniqueness; we only validate the method portion
- **Endpoint-side automatic transaction matching** parallel to
  sipgo's existing implementation

## Open Questions for User

1. **Cross-dialog parallel scenarios without `@dialog`:** if any
   existing test breaks because it implicitly uses multiple dialogs
   between the same parties without naming them, do we (a) add
   `@dialog` to the scenario (test change — one-time constraint
   relaxation), or (b) widen the pairing scope to allow undeclared
   parallel? Codex confirms (a) is the correct fix.
2. **Stash buffer cap:** default 100 messages with overflow drop +
   log. Acceptable?
3. **Sender-side `@cseq` override scope.** The plan leaves
   transmission-side CSeq override out of v1 (only receive-side
   works). Does the user want the transmission path included in v1
   for completeness, or is the receive-side override (DUT
   misbehavior testing) sufficient to ship?
