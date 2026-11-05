# Cluster: Forking + Multi-Early-Dialog Implementation Plan

**Date:** 2026-05-27
**Status:** Implemented in `c37b72a` (v0.1.15). v7: fork-group lifecycle scoped to sipmaid's no-cross-call-name-reuse invariant; reset hooks correct for all supported cases (codex v6)

> Conflict-marker blocks below are intentional cross-agent decision
> records per the project documentation convention; they are NOT
> unresolved merge conflicts and stay in the final doc.
**Design:** `docs/specs/2026-05-27-forking-design.md` (codex-APPROVED v3)
**Branch:** `feat/fork`
**Roadmap:** cluster 6 (A6 + E4 partial + E5), re-prioritized 2026-05-27.

## Goal

Implement the approved forking design so the ~10 forking-gated Teams DR
cert tests (`11310`, `11570`, `11620`, `11812`, `11821`–`11824`,
`11831`/`11832`) become buildable. Both directions: emit side (sipmaid
generates N early dialogs to one INVITE) and receive side (UAC tracks
forked responses by branch).

Scope is exactly the approved design. No new scope. E4 (true concurrent
Expect) stays deferred.

## Resolved Open Questions (from design spec)

<<<<<<< spec open questions
1. Branch binding on receive side: first-by-arrival vs pinned To-tag.
2. pendingMsgs cap (cseqStashLimit currently 100).
3. Fork parent identity = active dialog name at INVITE time?
4. Abandoned-branch state: explicit terminal phase or "no responses"?
=======
Resolutions for implementation:
1. **First-by-arrival**, with label-reuse for cross-branch identity (per
   design "Why serialized Expect is sufficient"). No To-tag pinning
   syntax in this cluster.
2. **Keep cap at 100** (`cseqStashLimit`, renamed `pendingMsgsLimit`).
   A fork of N branches × few responses is far under 100; no separate
   fork cap.
3. **Fork parent = the dialog active at INVITE time.** A `@dialog name`
   flow that forks uses `name` as the parent; default flows use
   `"default"`. Branch keys are `name + "#" + branchTag`.
4. **No explicit terminal phase for abandoned branches in this cluster.**
   An abandoned branch keeps its early-dialog State (unpromoted). Adding
   a visible `PhaseCancelled` per abandoned branch is deferred; it is not
   needed for any of the ~10 cert tests (they assert on the answered
   branch + clean teardown, not on abandoned-branch terminal events).
||||||| codex review v1 (of the plan)
v1 BLOCKER: label->tag binding storage never allocated; labels are stable
identities but nothing remembers "A bound to tag X".
v1 BLOCKER: promotion underspecified vs async FSM writers; firing on
captured pt.dialog/originDialog means the promoted branch may never get
Answering/Answered and OnAck's PhaseAnswering gate fails.
v1 HIGH: Names()/Transitions() expose all dialogs -> parent#tag leaks
into result.Dialogs + reports; runner/run.go/report not in file map.
v1 HIGH: Phase A not behavior-preserving -- A4 populating inviteAckKey
while OnAck lookup unchanged breaks the map key match.
v1 MEDIUM: stale-pointer risk broader than pendingInvites
(pendingTransaction.dialog, originDialog, inviteAckRouting).
v1 MEDIUM: C-tests don't prove visible semantics (parent-name resolution,
report non-leak, full-repo non-regression).
=======
v2: branch keyed by LABEL not tag, tag stored on State.BranchTag (P1);
captured-pointer discipline -- branch State IS pt.dialog/originDialog/
inviteAckRouting value from creation, Promote only rebinds the name (P2,
resolves both promotion + stale-pointer blockers); Names()/Transitions()
exclude ForkParent!="" branches + runner/run.go/report added to map; A4
narrowed to dead-field-only (populate+lookup atomic in B6); C5 adds
parent-name resolution, report non-leak, full-repo `go test ./...`
non-regression checks.
||||||| codex review v2 (of the plan)
v2 BLOCKER: receive-side P2 not fully closed. The UAC response goroutine
fires captureDialogState/fireOnReceived on originDialog at ARRIVAL,
before matchMsg binds the label. For out-of-order (200-B before the
180-B step) the goroutine cannot know label B, so side effects land on
the pre-fork State. v2 keyed branches by label, which the arrival
goroutine does not have.
v2 confirmed closed: P1 storage, emit-side P2 (waitForPendingTx returns a
value copy so pt.dialog can be swapped), A4 dead-field, Names/Transitions
filter sufficient (Get/Resolve/ActiveName correctly not filtered).
=======
v3: branch key is the TAG (parent#tag), present on the wire at arrival;
label is a Manager alias (labelToTag) bound at match. Receive-side
response goroutine routes each response to its branch State by To-tag at
arrival (EnsureBranch(parent, toTag)), firing captureDialogState/
fireOnReceived there — so the branch State is the captured FSM pointer
even for out-of-order finals, no label needed at arrival. EnsureBranch
returns the PARENT State for the first/only tag (single-dialog
preserved). This is the spec's original parent#tag keying; plan v1's
label-keying was wrong because the arrival goroutine has no label.
||||||| codex review v3 (of the plan)
v3 BLOCKER: EnsureBranch parent-adopt keyed on "RemoteTag empty" fails --
RemoteTag is set only on 2xx (captureDialogState), so all early 18x
branches (before any 2xx) collapse onto the parent; the out-of-order
200 also lands on the parent. The first observed branch tag must be
remembered BEFORE 2xx state capture.
v3 MEDIUM: label-keyed leftovers in v3 text (Promote(parent, label),
parent#label) -- editorial drift to clean.
v3 confirmed: tag-keyed routing closes v2 only with the above fix;
same-tag in-dialog responses (re-INVITE 2xx) still resolve to the parent.
=======
v4: EnsureBranch parent-adopt uses a per-parent `primaryTag` map set at
the FIRST tagged response (provisional OR final), independent of
RemoteTag. First distinct To-tag adopts the parent (branch-zero); each
additional distinct tag forks parent#tag. Non-forked path only sets
primaryTag and routes to the parent -- byte-identical, RemoteTag still
set on 2xx as before. Cleaned all label-keyed leftovers to tag.
||||||| codex review v4 (of the plan)
v4 BLOCKER: A3's EnsureBranch step still had the old "return parent if
remote-tag empty or == tag" rule, contradicting the corrected primaryTag
rule in P1 — would re-introduce the early-18x collapse if implemented
from A3.
v4 MEDIUM: primaryTag/labelToTag/branchOrder lifecycle (reset on a fresh
initial INVITE reusing the parent name) unspecified.
=======
v5: A3 EnsureBranch text rewritten to the primaryTag rule (single source
of truth with P1, no split). Added the fork-group routing-state
lifecycle: per-parent primaryTag/labelToTag/branchOrder cleared on a new
initial INVITE on that parent name; re-INVITE on an established dialog
does not reset; one fork group per parent name at a time (multi-fork
sequential consult is REFER-cluster scope).
||||||| codex review v5 (of the plan)
v5 MEDIUM: lifecycle rule correct but not assigned to a concrete hook.
Manager.Set reuses the *State (does not replace it), so a stale
primaryTag/labelToTag/branchOrder can survive into a fresh inbound
initial INVITE on the same parent name unless an explicit
ResetForkGroup(parent) call is added on that receive path.
v5 confirmed: P1/A3 consistent (no old-rule leftovers outside the
historical record); keep-on-re-INVITE correct.
=======
v6: adds `Manager.ResetForkGroup(parent)` and assigns it to two concrete
hooks — outbound !inDialog INVITE in sendRequest (before Call-ID/CSeq
reuse), and inbound PhaseInit INVITE in the OnInvite handler
(:682-691); re-INVITE (PhaseAnswered/PhaseHeld) does not reset.
||||||| codex review v6 (of the plan)
v6 MEDIUM: the !inDialog / PhaseInit reset predicates miss "fresh initial
INVITE on a parent name reused after a terminal/established call" — the
reused *State stays Established (outbound never hits !inDialog) or
terminal (inbound never hits PhaseInit). Either phrase the trigger as
"new initial INVITE on this parent name" or state+enforce an invariant
that parent names are not reused after a terminal call.
v6 confirmed: a named @dialog switch then INVITE funnels through
sendRequest (no third path); dropping parent#tag siblings does not
invalidate captured pointers (Go map delete does not free the State).
=======
v7: takes the invariant option. sipmaid's current dialog model already
does not support reusing a parent name for a second independent call
(State reused, initial-vs-re-INVITE is phase-based on that pointer). The
cluster inherits that boundary: a parent name is not reused after a
terminal phase; a second call uses a fresh @dialog name (no prior fork
state). ResetForkGroup is idempotent/no-op when no group exists, so the
hooks are safe. Flagged: if cross-call name reuse is ever added, the
reset must move to that reuse point.
>>>>>>> v7

## Two load-bearing principles (codex v1 BLOCKERs)

### P1 — Branch key is the TAG; label is an author alias

The SIP tag is the only branch identifier present on the wire at message
arrival. The receive-side response goroutine (:1231) fires side effects
BEFORE any step/label is known (codex v2 BLOCKER), so branches MUST be
keyed by tag, not label. Design:

- **Manager keys branches by `parent + "#" + tag`.** `State.BranchTag`
  holds that tag.
- **Label is an author-facing alias.** A per-parent `labelToTag
  map[string]string` binds `@branch A` → an actual tag. The alias is
  bound when the author first references the label in a matching step;
  resolved on subsequent references.
- **Emit side:** the first `@branch A` step mints a local-tag X →
  `EnsureBranch(parent, X)` → alias A→X. Later `@branch A` resolves A→X
  and reuses that branch.
- **Receive side:** responses arrive with To-tags Y1, Y2 → the goroutine
  ensures `parent#Y1`, `parent#Y2` at arrival (no label needed). The
  first `@branch A` step that matches a response binds A→that response's
  To-tag; later `@branch A` steps assert the same tag.

**Single-dialog preservation via a primary-tag (codex v3 BLOCKER).**
The parent's `RemoteTag` is only populated on a 2xx (`captureDialogState`,
:1236) — so "adopt when RemoteTag empty" would collapse ALL early `18x`
branches onto the parent before any answer. Instead the Manager tracks a
per-parent `primaryTag map[string]string` set at the FIRST tagged
response (provisional OR final), independent of `RemoteTag`:

```
EnsureBranch(parent, tag):
  if tag == ""                  -> return parent State   (untagged / 100)
  if primaryTag[parent] == ""   -> primaryTag[parent]=tag; return parent
  if tag == primaryTag[parent]  -> return parent State
  otherwise                     -> find/create dialogs[parent + "#" + tag]
```

So the FIRST distinct To-tag adopts the parent State (branch-zero); each
ADDITIONAL distinct tag forks a `parent#tag` branch. A non-forked call
(one To-tag) only ever sets `primaryTag` and routes to the parent —
byte-identical to today; `RemoteTag` is still set on 2xx exactly as
before (`primaryTag` is a separate routing-only field). Untagged
provisionals (early dialog not formed) route to the parent per RFC 3261
§12.1.

This matches the design spec's `parent#tag` keying. (Plan v1's
"key by label" was wrong — the arrival goroutine has no label.)

**Fork-group routing-state lifecycle (codex v4 MEDIUM).** The
per-parent routing state — `primaryTag[parent]`, `labelToTag[parent]`,
`branchOrder[parent]` — is scoped to ONE fork group per parent dialog
name and is cleared by `ResetForkGroup(parent)` at TWO concrete hooks
(codex v4/v5 — `Manager.Set` reuses the State, so reset must be an
explicit call, not implied by Set):
- **Outbound initial INVITE:** in `sendRequest` when sending an
  out-of-dialog INVITE (the `!inDialog` INVITE branch, before
  Call-ID/CSeq reuse :1079-1090).
- **Inbound initial INVITE:** in the OnInvite handler's initial-INVITE
  case — `originDialog.CurrentPhase() == PhaseInit` →
  `EventInviteReceived` (:682-691). The re-INVITE cases
  (`PhaseAnswered`/`PhaseHeld`) do NOT reset.

Re-INVITE on an ESTABLISHED dialog does NOT reset: same-tag responses
keep routing to the parent, and `fireOnReceived(..., wasInDialog=true)`
(:1407) already separates re-INVITE FSM behavior.

**Scope invariant (codex v6).** The `!inDialog` / `PhaseInit` hooks
correctly cover every fresh initial INVITE in sipmaid's CURRENT dialog
model, because that model already does NOT support reusing a parent
dialog name for a second independent call: the State is reused
(`manager.go:19`), the initial-vs-re-INVITE decision is purely
phase-based on that reused pointer, and a fresh INVITE on an
`Established`/terminal State is not a supported pattern today
(predates forking). This cluster inherits that boundary: **a parent
dialog name is not reused after its call reaches a terminal phase; a
second independent call uses a fresh `@dialog` name** (which has no
prior fork-group state, so the hooks are correct and complete for it).
Enforce defensively: `ResetForkGroup` is idempotent and a no-op when no
group exists, so the `!inDialog`/`PhaseInit` hooks are safe even if a
name is reused; the group simply would not be reset in that unsupported
case. If sipmaid later adds cross-call dialog-name reuse, the reset must
move to that reuse point — called out here so it is not missed.

One fork group per parent name at a time; sequential-consult/transfer
multi-fork is out of scope (REFER cluster).

### P2 — The branch State IS the captured FSM/routing pointer

FSM events fire on captured `*dialog.State` pointers, not via the name:
- `transitionOn(pt.dialog, EventAnswerSent)` in sendResponse (:1633)
- `fireOnReceived(originDialog, ...)` in the response goroutine (:1246)
- `OnAck` fires `EventAckReceived` on the `inviteAckRouting` value and
  gates on `ackDialog.CurrentPhase() == PhaseAnswering` (:842)

If a branch's messages are processed against a different State than the
branch State, the branch never gets Answering/Answered and OnAck's gate
fails. **Rule:** for any branch message, the captured pointer
(`pt.dialog`, `originDialog`, the `inviteAckRouting` value) MUST be the
branch State, resolved by TAG at the moment the message is handled.
Concretely:
- Emit side: when sendResponse builds a branch's first response it mints
  tag X and `EnsureBranch(parent, X)`; that branch State becomes
  `pt.dialog` for the FSM events and the `inviteAckRouting` value
  (`waitForPendingTx` returns a value copy :1761, so sendResponse can
  swap its local `pt.dialog` to the branch State before EventAnswerSent
  :1633 and ack publish :1624 — codex v2 confirmed feasible).
- Receive side (closes codex v2 BLOCKER): the response goroutine
  (:1231) resolves the branch State at ARRIVAL from the response's
  To-tag — `EnsureBranch(parent, toTag)` — and fires
  `captureDialogState` / `fireOnReceived` against THAT branch State, not
  the single pre-fork `originDialog`. Because routing is by To-tag
  (present on every tagged response), the goroutine never needs the
  author's label. Tagless/100-Trying and the first-tag responses route
  to the parent State (single-dialog preserved per P1). The out-of-order
  case (`200`-Y2 before the `180`-Y2 step) is handled: the goroutine
  lands the 2xx side effects on `parent#Y2` at arrival; the later
  `@branch` step binds its label to Y2 and claims the retained message.

`Promote(parent, tag)` then ONLY rebinds the name→State map entry
(`dialogs[parent] = branchState`) so the runner's per-step `Set(parent)`
/ `Active()` resolve to the answered branch. It does NOT move any
captured pointer, because those already point at the branch State. This
resolves the stale-pointer risk (codex v1 MEDIUM) for ALL captured
surfaces — `pendingInvites`, `pendingTransaction.dialog`, `originDialog`,
`inviteAckRouting` — uniformly: they are branch States from creation, and
promotion never reseats them.

## Implementation Order

Phase A is pure schema/foundation: every change is additive and leaves
the existing single-dialog path behaviorally identical (a non-forked
dialog is a fork-group-of-one with empty `BranchTag`). A4 adds a struct
field that stays ZERO-VALUED and UNUSED until B6 (see A4). Phase B wires
the behavior. Phase C is tests + verification.

### Phase A — Schema + foundation (no behavior change)

1. **A1. `types.Step.Branch` + parser.** Add `Branch string` to
   `types.Step` (`pkg/types/types.go`). Add `case "branch": step.Branch
   = a.value` to `applyStepAttrs` (`pkg/parser/parser.go:557`). Route
   `@branch` through the post-step attach path alongside `@cseq`
   (`parser.go:124-131`), NOT the carry-forward `@dialog` path. Parser
   unit test: `@branch A` sets `Steps[i].Branch`, does not inherit to
   the next step.

2. **A2. `dialog.State` branch fields.** Add to `State`
   (`pkg/dialog/state.go`):
   - `ForkParent string` — parent dialog name; empty for non-forked.
   - `BranchTag string` — the SIP tag that keys this branch (minted
     local-tag on emit, observed peer To-tag on receive). Empty for the
     parent State.
   The `@branch` label is NOT stored on State; it is an alias in the
   Manager (A3). Branch fields are set at branch creation and not mutated
   concurrently; set-once before the branch's first wire message.

3. **A3. `dialog.Manager` fork-group methods + alias + leak fix.**
   - `EnsureBranch(parent, tag string) *State` — uses the `primaryTag`
     rule from P1 (NOT remote-tag): `tag==""` → parent; `primaryTag[parent]`
     unset → set it to `tag`, return parent; `tag==primaryTag[parent]` →
     parent; else find/create `parent + "#" + tag` inheriting Call-ID +
     CSeq from the parent, setting `BranchTag` + `ForkParent`. (Keying on
     `primaryTag`, set at first tagged response, is what prevents the
     early-18x collapse — see P1.)
   - `BindBranchLabel(parent, label, tag string)` / `BranchTagForLabel
     (parent, label string) (string, bool)` — the per-parent
     `labelToTag map[string]map[string]string` alias (P1). Bind on first
     author reference; resolve thereafter.
   - `Branches(parent string) []*State` — branch States under parent in
     creation order (`branchOrder map[string][]string`).
   - `Promote(parent, tag string)` — rebind `dialogs[parent]` to the
     `parent#tag` branch State (P2). Sibling branches stay under their
     `parent#tag` keys.
   - `ResetForkGroup(parent string)` — clear `primaryTag[parent]`,
     `labelToTag[parent]`, `branchOrder[parent]`, and drop any
     `parent#tag` sibling States. Called on a fresh initial INVITE
     (lifecycle below). No-op for parents with no fork group.
   - **Names() / Transitions() EXCLUDE branch States** (codex v1 HIGH):
     both iterate all `dialogs` keys (manager.go:41,52); filter out
     States with non-empty `ForkParent` so the fork surfaces as ONE name
     in `result.Dialogs` (run.go:366) and reports (report/functional.go).
     `Get`/`Resolve`/`ActiveName` are NOT filtered — they rely on the
     parent-name rebind (codex v2), and implementation never sets
     `active` to a `parent#tag` key.
   Unit tests: fork-group-of-one invariance; EnsureBranch parent-adopt
   vs distinct-tag-branch; label bind/resolve; Promote rebind survives
   `Set(parent)`; Names()/Transitions() omit `parent#tag` branches.

4. **A4. `inviteAckKey.localTag` — DEFERRED TO B6 (not a dead field).**
   Originally A4 was to add `localTag` as a zero-valued dead field in
   Phase A. `golangci-lint`'s `unused` linter (run in the repo Stop
   hook) forbids a truly-dead struct field, so the field is introduced
   in B6 WITH its publish+lookup wiring, atomically (which codex v1 HIGH
   required anyway: populate and rekey together or the map key
   mismatches). Phase A leaves `inviteAckKey` unchanged.

### Phase B — Matcher + send/receive integration

5. **B1. Generalize retention buffer.** Rename `cseqStash` → `pendingMsgs`
   and `cseqStashLimit` → `pendingMsgsLimit` (keep 100). Broaden the
   `matchMsg` "retain" (stash) signal: retain whenever a well-formed
   response/request did not match THIS step for ANY reason (CSeq mismatch,
   branch mismatch, or out-of-order status), not only CSeq mismatch.
   `claimFromStash` (now `claimFromPending`) is unchanged in shape — it
   re-runs `matchMsg` for the next step.

6. **B2. Response-path branch discrimination.** In `matchMsg`
   (`diago.go:1859`), after the Call-ID check (`callIDMatchesStepDialog`
   :1995), add: if `step.Branch != ""`, compare the response's To-tag
   (UAC side) against the branch dialog's bound peer-tag. Mismatch →
   `return false, retain=true`. First observation of a label binds
   label→To-tag (B4).

7. **B3. Request-path branch discrimination.** In the `matchMsg` request
   path (`diago.go:1929`), add the same branch check for ACK/BYE/re-INVITE:
   match the request's To-tag (emit side: our branch local-tag) /
   From-tag (peer tag). Method-but-not-branch → retain.

8. **B4. Receive-side arrival routing + branch binding + promotion.**
   Two distinct steps (codex v2 BLOCKER):
   - **Arrival (response goroutine :1231), by tag:** for each inbound
     response, resolve `EnsureBranch(parent, toTag)` and fire
     `captureDialogState` / `fireOnReceived` against THAT branch State.
     Tagless/100 and first-tag responses route to the parent. This makes
     the branch State the captured FSM pointer "from creation" even for
     out-of-order finals — no label needed at arrival (P2).
   - **Claim (matchMsg), by label:** when a `@branch L` step matches a
     response, bind `L`→response's To-tag if unbound (first-by-arrival),
     else require equality. On a 2xx, `Promote(parent, toTag)`.
   Subsequent in-dialog steps build from the promoted parent (no change
   in `sendRequest`; `dialogs.Active()` resolves to the answered branch).

9. **B5. Emit-side fork generation.** In `sendResponse` (`diago.go:1531`):
   - If `step.Branch` (label L) is unbound, mint `sip.GenerateTagN(16)`
     = tag X, `BindBranchLabel(parent, L, X)`, `EnsureBranch(parent, X)`,
     and OVERRIDE the To-tag on the response built by
     `sip.NewResponseFromRequest` (:~1560) with X.
   - If L is already bound, resolve `BranchTagForLabel(parent, L)` and
     reuse that tag (180-A and 200-A share a To-tag).
   - Branch dialogs share parent Call-ID + the inbound INVITE From-tag as
     remote-tag.
   - The branch State (`EnsureBranch` result for X) becomes `pt.dialog`
     for this response's FSM events (P2) — `EventAnswerSent` fires on it.
   - On the answered branch's 2xx, publish the ACK routing entry keyed
     `{callID, cseqNum, X}` pointing at the branch State, and
     `Promote(parent, X)`.

10. **B6. ACK routing by To-tag.** `OnAck` (`diago.go:819`): extract the
    To-tag from the inbound ACK, look up `{callID, cseqNum, ackToTag}`,
    pop, fire ACK FSM events on the branch State (which is the promoted
    parent). Non-forked: the single-tag entry matches as before.

### Phase C — Tests + verification

11. **C1. Parser tests.** `@branch` post-step attach; no inheritance;
    coexists with `@cseq`/`@assert` on the same step.

12. **C2. Dialog tests.** EnsureBranch/Branches/Promote; fork-group-of-one
    behavioral invariance; Promote-survives-Set under `-race`.

13. **C3. Matcher tests.** To-tag discrimination (response + request);
    retention of non-matching branch messages; first-by-arrival binding;
    label-reuse tag-equality enforcement. Table-driven.

14. **C4. Integration tests (`-tags=integration`, loopback).**
    - Emit-side fork: UAC sends INVITE, UAS emits 180-A, 180-B, 200-B,
      UAC ACKs B; assert UAS received ACK on branch B, branch A abandoned,
      promoted dialog carries B's tags.
    - Receive-side fork: UAS (acting as forking proxy) emits multiple
      early dialogs; UAC tracks branches, matches per-branch steps,
      promotes on 2xx, sends in-dialog BYE on the promoted branch.
    - Out-of-order: 200-B arrives before the test's 180-B step; assert
      retention + correct claim order.
    - Single-dialog regression: existing non-forked integration tests
      still pass unchanged.

15. **C5. Visible-semantics + verification gate.** Explicit checks
    (codex v1 MEDIUM):
    - parent-name variable resolution (`dialog.<parent>.remote_tag`)
      returns the ANSWERED branch's tag after promotion;
    - `result.Dialogs` and the rendered markdown report list ONLY the
      parent name, never `parent#tag`;
    - full-repo non-regression: `go test -race -count=1 ./...` (NOT just
      `./pkg/endpoint/...`) since runner/report coupling is repo-wide.
    Gate: `go build ./...`, `go vet ./...`, `golangci-lint run`,
    `go test -race -count=1 ./...`,
    `go test -race -count=1 -tags=integration ./pkg/endpoint/...`.
    Then codex review of the diff.

16. **C6. Cert scenarios (pee repo, follow-up).** After sipmaid ships a
    tagged release with forking, bump `pee/e2e/sip` and write `cert-11310`
    etc. NOT part of this cluster's sipmaid PR; tracked as the next step.

## Concrete File-Change Map

| File | Change | Phase |
|---|---|---|
| `pkg/types/types.go` | `Step.Branch string` | A1 |
| `pkg/parser/parser.go` | `case "branch"` in applyStepAttrs; post-step routing | A1 |
| `pkg/dialog/state.go` | `ForkParent`, `BranchTag` fields | A2 |
| `pkg/dialog/manager.go` | `EnsureBranch` (tag-keyed, primaryTag parent-adopt), `BindBranchLabel`/`BranchTagForLabel` (label alias), `Branches`, `Promote`, `ResetForkGroup`, `primaryTag`/`branchOrder`/`labelToTag` maps; **Names()/Transitions() exclude `ForkParent != ""`** | A3 |
| `pkg/endpoint/diago.go` | `ResetForkGroup(parent)` calls: outbound !inDialog INVITE (sendRequest); inbound PhaseInit INVITE (OnInvite :682) | B4/B5 |
| `pkg/endpoint/diago.go` | response goroutine routes by To-tag to branch State (B4 arrival) | B4 |
| `pkg/endpoint/diago.go` | `inviteAckKey.localTag` (dead field) | A4 |
| `pkg/endpoint/diago.go` | rename `cseqStash`→`pendingMsgs`, broaden retain | B1 |
| `pkg/endpoint/diago.go` | `matchMsg` response + request branch checks | B2/B3 |
| `pkg/endpoint/diago.go` | branch binding + promotion on 2xx (receive); branch State = originDialog (P2) | B4 |
| `pkg/endpoint/diago.go` | `sendResponse` per-branch tag + branch State = pt.dialog + ACK-routing publish | B5 |
| `pkg/endpoint/diago.go` | `OnAck` To-tag lookup + populate `localTag` (atomic w/ publish) | B6 |
| `pkg/runner/runner.go`, `run.go`, `pkg/report/functional.go` | VERIFY (no code change expected) branch States do not leak into `result.Dialogs` / reports once Names()/Transitions() filter; covered by A3 + C tests | A3/C |
| `pkg/parser/parser_test.go` | C1 | C |
| `pkg/dialog/dialog_test.go` | C2 | C |
| `pkg/endpoint/*_test.go` | C3 + C4 | C |

## Estimated Diff

~500-700 LOC production + ~600-800 LOC tests. Comparable to cluster 2.
Most production weight is in `diago.go` (matcher + emit + ACK routing);
`pkg/dialog` and `pkg/parser` changes are small and additive.

## Backwards Compatibility

Every existing scenario has `step.Branch == ""` and forms one
fork-group-of-one. The retention buffer rename is internal. ACK routing
with a single To-tag matches as before. The single-dialog integration
suite is the regression gate (C4 last item).

## What This Plan Does NOT Do

- True concurrent Expect (E4) — deferred per design.
- Proxy-role forking (relay to N real downstream endpoints) — design
  simulates forks from one endpoint.
- Abandoned-branch terminal phase/events — deferred (resolved Q4).
- Cert scenario authoring in pee — follow-up after a tagged release (C6).

## Open Questions

1. **Ordered branch tracking in Manager.** Resolved: `branchOrder
   map[string][]string` (parent → ordered branch keys) in Manager;
   `Branches` reads it. Low risk (determinism/reporting only).
2. **Stale captured `*dialog.State` pointers (codex v1 MEDIUM, broadened
   from pendingInvites).** Captured-pointer surfaces:
   `pendingInvites` (:80), `pendingTransaction.dialog` (:178),
   `originDialog` in the response goroutine (:1218+), and
   `inviteAckRouting` values (:136). Resolved by P2: each branch's
   captured pointer IS the branch State from creation, and `Promote`
   only rebinds the name→State map (never reseats a captured pointer).
   The B4/B5 implementation MUST verify every capture site uses the
   branch State for branch messages; this is the single highest-risk
   area and gets dedicated integration coverage (C4).
3. **Promotion vs cluster-1 originating-dialog routing.** Cluster 1
   switches the active dialog between request send and response receipt
   and routes FSM events to the captured `originDialog`. Under P2 the
   branch State is that `originDialog`, so promotion (name rebind) does
   not interfere. Confirm during B4 that the response goroutine for a
   forked INVITE captures the BRANCH State as `originDialog` per branch,
   not a single shared State.
