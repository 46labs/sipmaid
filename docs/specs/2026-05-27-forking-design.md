# Forking + Multi-Early-Dialog Design

**Date:** 2026-05-27
**Status:** Implemented in `c37b72a` (v0.1.15). v3: promotion rebinds parent name (survives runner reset); inviteAckKey gains To-tag; AST/parser changes enumerated (codex v2)
**Parent:** `docs/plans/2026-05-22-v2-roadmap.md` (cluster 6: A6 + E4 + E5)
**Motivation:** Microsoft Teams Direct Routing SBC certification requires
forking for ~10 Section-11 tests. The roadmap downgraded forking on the
assumption that "certification flows are usually single-target"; the SBC
cert plan (`~/SBC_Certification_Test_Plan.md` §3.1, §12.4.1) disproves that.

## Decision Record

<<<<<<< context
The v2 roadmap (cluster 6) names three items without a design:
- A6: Forking — multiple final responses to one INVITE.
- E4: Concurrent Expect() safety on the same endpoint.
- E5: Out-of-order responses by status code silently discarded.
Direction given: "Redesign the incoming-message matcher around a
transaction/dialog-keyed synchronized queue."
=======
This spec turns that one-paragraph direction into a concrete design,
grounded in the current matcher (`pkg/endpoint/diago.go`) and dialog
model (`pkg/dialog`).
||||||| codex review v1
v1 BLOCKER: @branch not integrated into in-dialog send path; forked-200
ACK/BYE still read dialogs.Active(). Needs branch promotion.
v1 BLOCKER: matcher only covered responses; branch-scoped ACK/BYE on the
emit side needs request-side tag matching.
v1 HIGH: "serialized Expect sufficient" too strong without an explicit
first-by-arrival authoring rule.
v1 HIGH: visible dialog semantics (Resolve/reports/cleanup/transitions)
for parent#tag branches undefined.
v1 MEDIUM: bad citation (sendResponse To-tag :1025-1030 is actually
sendRequest From-tag); cseqStash is unkeyed slice, not "CSeq-keyed".
v1 MEDIUM: @branch composes with parser but is post-step, not @dialog-
style carry-forward — state it plainly.
v1 LOW: A6 says "multiple final responses"; design models "many early,
one answered" — narrow scope.
=======
v2 adds: branch promotion (answered branch becomes active dialog, drives
in-dialog ACK/BYE); request-side branch matching for emit-side ACK/BYE;
explicit first-by-arrival authoring rule + label-reuse for cross-branch
identity; visible-vs-internal branch semantics (fork group surfaces as
ONE dialog name, parent before answer / answered branch after); @branch
declared post-step; corrected inventory citations; scope narrowed to the
forking shape the cert needs (N early dialogs + per-branch finals, one
2xx answered, others non-2xx or abandoned).
||||||| codex review v2
v2 BLOCKER: promotion undefined against runner's per-step SetDialog
reset + plain Manager.Set; @dialog parent steps could alias back to the
pre-fork State.
v2 HIGH: emit-side ACK path (inviteAckRouting/OnAck keyed by Call-ID+CSeq
only) not rekeyed for branches; code already TODOs the To-tag addition.
v2 MEDIUM: parser AST change (types.Step.Branch + applyStepAttrs case)
implied but not enumerated.
v2: corrected citations verified accurate.
=======
v3 defines promotion as `Manager.Promote(parent, branchTag)` rebinding
the parent NAME to the answered branch's State, so the runner's per-step
Set(parent) reset resolves to the promoted branch (survives the reset;
no transient active-pointer reliance). Adds To-tag (`localTag`) to
`inviteAckKey`; sendResponse publishes per-branch ACK routing; OnAck
looks up by (Call-ID, CSeq, To-tag); ACK FSM events land on the branch
State which IS the promoted parent. Enumerates the AST/parser changes
(types.Step.Branch + applyStepAttrs `case "branch"` + post-step routing).
>>>>>>> v3

## Goal and scope

Let sipmaid drive and observe forked call flows so the Teams DR cert
forking tests are buildable. Scope is the forking shape those tests
need: **one INVITE → N early dialogs (distinct tags) → per-branch final
responses, of which at most one is 2xx; the rest are non-2xx or
abandoned (no final).** This is the concrete realization of roadmap item
A6 ("multiple final responses to one INVITE") for the cert path — A6's
general "any mix of finals" is covered because each branch carries its
own final; the design does not additionally model a single dialog
receiving multiple 2xx (RFC 3261 forbids that within one dialog).

Two directions:

- **Emit side:** a sipmaid UAS endpoint responds to one INVITE with
  multiple early dialogs (distinct To-tags), simulating a forking proxy
  (Teams side), then one branch answers `200`. The SBC under test must
  handle the multiple early dialogs and connect the answered branch.
- **Receive side:** a sipmaid UAC endpoint receiving an INVITE's forked
  responses (multiple `18x` with distinct To-tags, then a final response)
  tracks each branch as a distinct early dialog and matches per-branch
  steps without discarding out-of-order branch responses.

## Cert tests this unlocks

`11310` (inbound multi-endpoint), `11570` (fork to DnD + 480), `11620`
(simring + early media), `11812` (forward to delegates), `11821`–`11824`
(simring family), `11831`/`11832` (group pickup). ~10 tests.

## Current State Inventory

All file:line references are `pkg/endpoint/diago.go` unless noted.

| Mechanism | Current behavior | Why forking breaks it |
|---|---|---|
| `incoming chan incomingMsg` (cap 100), :527 | Single FIFO of all inbound messages; one consumer via `Expect`. | sipgo `tx.Responses()` :1231 already pumps all forked responses here, but they cannot be told apart downstream. |
| `Expect(step, timeout)` :1811 | Serialized per endpoint. Pulls from `incoming`, calls `matchMsg`, returns on match. | A single sequential consumer cannot wait on N branches; a non-matching branch response is either stashed (CSeq-keyed) or dropped. |
| `matchMsg` :1859 | Matches responses by status code → CSeq method → optional Call-ID (`callIDMatchesStepDialog` :1995). **Never by To-tag.** | Forked `180`s share status (180), CSeq (1 INVITE), and Call-ID. The only discriminator is the To-tag, which the matcher ignores. |
| `cseqStash []incomingMsg` (cap 100) :150 | An UNKEYED slice holding responses that matched status but were rejected by `matchMsg` (CSeq or dialog mismatch). `claimFromStash` :2026 re-runs `matchMsg` over it for the next step. | Retention exists but is incidental, not branch-aware. A forked branch's response that doesn't match the current step is retained ONLY if it reaches the stash path; out-of-order branch finals (E5) need this generalized. |
| `matchMsgLocked` :2048 | Documents: "NOT safe for concurrent Expect calls." | E4 — concurrent branch waits are explicitly unsupported today. |
| `dialog.Manager` (`pkg/dialog/manager.go`) | `active string` + `dialogs map[string]*State`; one active dialog. `Resolve` :89 exposes one State per name to `dialog.<name>.<field>` variables. | One INVITE produces N early dialogs. The manager models named dialogs, not a set of early dialogs under one Call-ID. |
| `dialog.State` (`pkg/dialog/state.go`) | Single `RemoteTag`, single `LocalTag`. | Receive side needs N remote-tags per INVITE; emit side needs N local-tags. |
| `sendRequest` From-tag :1023-1030 | In-dialog requests reuse `ds.LocalTag` from `dialogs.Active()`; ACK/BYE/re-INVITE pull To-tag/RouteSet/RemoteURI from the active dialog too (:983, :1007, :1054). | After a forked answer, the active dialog must be the ANSWERED branch, or in-dialog requests carry the wrong tags. |
| `sendResponse` :1531, builds `sip.NewResponseFromRequest(pt.req, ...)` :~1560 | The response copies the To header from the received INVITE; sipgo adds a To-tag. One To-tag per transaction today. | Emit side must override the To-tag with a distinct per-branch tag on each branch's responses. |
| `matchMsg` request path :1929 | Inbound request matching is method-only (`method == step.Method`). | Emit side receiving ACK/BYE on a specific branch cannot scope by tag; request-side branch matching is missing. |

**Grounding fact (important):** sipgo's transaction layer delivers all
forked responses for one client INVITE through the same `tx.Responses()`
channel (they share the Via branch). So the receive side already
*receives* forked responses — the gap is purely identification, routing,
and retention, not transport.

## The Forking Model

A dialog is identified by the RFC 3261 §12 tuple `(Call-ID, local-tag,
remote-tag)`. Within one INVITE transaction:

- **Receive side (UAC):** Call-ID fixed, local-tag fixed (our From-tag),
  remote-tag varies per fork → one early dialog per distinct To-tag in
  inbound responses.
- **Emit side (UAS):** Call-ID fixed, remote-tag fixed (peer From-tag),
  local-tag varies per branch → one early dialog per branch we generate.

```mermaid
sequenceDiagram
  participant SBC as SBC (UAC role)
  participant SM as sipmaid (forking proxy / UAS role)
  SBC->>SM: INVITE (Call-ID C, From-tag F)
  SM-->>SBC: 100 Trying
  SM-->>SBC: 180 Ringing (To-tag A)   %% branch A early dialog
  SM-->>SBC: 180 Ringing (To-tag B)   %% branch B early dialog
  SM-->>SBC: 200 OK (To-tag B)        %% branch B answers
  SBC->>SM: ACK (To-tag B)
  Note over SBC,SM: branch A is implicitly abandoned (no ACK; SBC stops the early dialog)
```

## Dialog Model Changes (`pkg/dialog`)

<<<<<<< option-A: per-branch State objects under a parent
Add a parent-INVITE aggregate that owns a set of branch `State`s, each
keyed by its peer-tag. The Manager gains a notion of "fork group."
||||||| evaluation
Heavier: introduces a new aggregate type and changes Manager's data model
broadly. Risk of churning the single-dialog happy path that all current
tests depend on.
=======
option-B (proposed): keep `State` as the dialog unit, but allow multiple
States to share a Call-ID, distinguished by branch tag. Add to State:

```go
// BranchTag is the tag that distinguishes this dialog from its siblings
// within the same INVITE fork group. On the UAC receive side it is the
// peer's To-tag; on the UAS emit side it is our own local-tag. Empty for
// non-forked dialogs.
BranchTag string

// ForkParent links a branch dialog to the logical INVITE it forked from.
// Empty for non-forked dialogs. Used to group early dialogs for cleanup
// and abandonment when one branch is answered.
ForkParent string
```

The Manager gains:
```go
// Branches returns all dialog States in the fork group named parent,
// in creation order. Empty for non-forked or unknown parents.
func (m *Manager) Branches(parent string) []*State

// EnsureBranch finds or creates a branch dialog under parent, keyed by
// branchTag. Inherits Call-ID/CSeq from the parent dialog.
func (m *Manager) EnsureBranch(parent, branchTag string) *State
```
>>>>>>> option-B

**Chosen: option-B.** It preserves the single-dialog code path (a
non-forked dialog is just a fork group of size 1 with empty BranchTag),
and reuses the existing `dialogs map[string]*State` storage by composing
the branch key as `parent + "#" + branchTag`.

### Visible vs internal branch semantics (codex v1 HIGH)

Branch dialogs are INTERNAL by default. Specifically:
- **`Manager.Resolve`** (`dialog.<name>.<field>` variables, manager.go:89)
  resolves the PARENT name to the PROMOTED (answered) branch once a
  branch is promoted, and to the parent's pre-fork State before that.
  The `parent#tag` keys are NOT directly addressable in scenario
  variables. Rationale: scenarios reference `dialog.call.remote_tag`;
  after the answer that should be the answered branch's tag, which is
  what promotion gives.
- **Reports / dialog transitions** record the parent dialog's phase
  history. Per-branch early dialogs do NOT each emit their own report
  row; the fork is one logical call. (Open question 4 covers whether
  abandoned branches need a visible terminal event.)
- **Runner `dialogParticipants` / cleanup** (runner.go:181, the
  cleanup BYE from the cluster-1 work) operate on the parent/promoted
  dialog only. A cleanup BYE uses the promoted branch's tags. Abandoned
  early branches are never BYE'd by cleanup (the SBC abandons them).
- **`@assert.events.contains`** (cluster-2 EventHistory, if landed)
  reads the parent dialog's event log; branch-specific events, if any,
  are namespaced there, not on separate visible dialogs.

Net: a fork group surfaces to the user as ONE dialog name whose
visible State is the parent before answer and the answered branch after.
The sibling branches exist only inside the Manager for matching and
abandonment.

## Matcher Redesign (`pkg/endpoint`)

Two changes: To-tag discrimination, and a dialog-keyed retention queue
that replaces the CSeq-only stash.

### To-tag discrimination

`matchMsg` gains a branch-tag check after the Call-ID check:

```
if step.Branch != "" {
    want := branch dialog's expected peer-tag (To-tag for UAC, From-tag for UAS)
    actual := tag from the response's To header (UAC) / From header (UAS)
    if want != "" && actual != want { return false, retain=true }
}
```

A response that matches status + CSeq + Call-ID but not the step's branch
is RETAINED (not dropped, not CSeq-stashed) so the step expecting that
branch can claim it.

### Dialog-keyed retention queue

<<<<<<< option-1: per-branch channels
Give each early dialog its own buffered channel; the message pump routes
each inbound response to the channel for its (Call-ID, tag). Expect on a
branch step reads that branch's channel.
||||||| evaluation
Cleanest for true concurrent Expect (E4), but requires the pump to know
dialog identity at routing time and to create channels dynamically as new
To-tags appear. More moving parts; harder to bound memory.
=======
option-2 (proposed): keep the single `incoming` channel + one retention
buffer, but make the buffer dialog-keyed instead of CSeq-keyed. Rename
`cseqStash` to `pendingMsgs` and generalize `matchMsg`'s "retain" signal:
a message is retained whenever it is a well-formed response that did not
match THIS step for ANY reason (CSeq mismatch OR branch mismatch OR
out-of-order status). `claimFromStash` already walks the buffer for the
next step; it keeps working unchanged because it re-runs `matchMsg`.
>>>>>>> option-2

**Chosen: option-2.** It is the minimal change that closes E5
(out-of-order branch finals are retained, not dropped) and keeps Expect
serialized. E4 (true concurrent Expect) is deferred — see "Does NOT do".
The runner executes steps sequentially; sequential per-branch matching
with a dialog-keyed retention buffer covers all ~10 cert forking tests
without concurrent consumers.

### Why serialized Expect is sufficient — with one authoring rule

The forking cert tests are scripted as an ordered sequence of branch
responses (e.g. `180`-A, `180`-B, `200`-B). The runner Expects each in
order. When `200`-B arrives before the test reaches its step, it is
retained in `pendingMsgs` and claimed when the step runs. No branch
response is dropped; ordering between branches in the script does not
have to match wire arrival order. This is the E5 fix.

**Authoring rule that makes this sound (codex v1 HIGH):** label binding
is first-by-arrival, so the FIRST step that names a branch label binds
that label to whatever matching response arrived first and is still
unclaimed. Two consequences the scenario author must respect:
- The first step naming label `A` claims the earliest-arrived unclaimed
  response of that status; the first naming `B` claims the next. The
  scenario therefore decides "which physical fork is A" by claim order,
  NOT by wire order. For the cert tests this is fine — they assert
  "one branch rings, one answers," not "fork #3 specifically answered."
- If a scenario genuinely needs to pin a label to a specific fork (e.g.
  assert that the SAME branch that sent `180` also sent `200`), it does
  so by reusing the label across steps: once `A` is bound to a To-tag,
  every later `@branch A` step requires that exact To-tag. Cross-branch
  identity is thus expressed by label reuse, not by wire order.

### Branch promotion and the in-dialog send path (codex v1 BLOCKER)

A forked `200` is not just a matcher event — the answered branch must
become the dialog that subsequent in-dialog requests (ACK to the 2xx,
BYE, re-INVITE) are built from. Today `sendRequest` reads
`dialogs.Active()` for LocalTag/RemoteTag/RouteSet/RemoteURI (:983,
:1007, :1023, :1054) and `captureDialogState` writes a single State
(:1236, :1466).

**Promotion contract (codex v2 BLOCKER).** The runner resets dialog
context before every step: `r.dm.Set(step.Dialog)` + `ep.SetDialog(...)`
(runner.go:126-131), and `Manager.Set` is a plain `active = name`
(manager.go:19). So promotion CANNOT be "set active = parent#tagB" on
the endpoint — the next step's `SetDialog("call")` would reset active to
the parent name and `sendRequest` would build from the pre-fork State.

Promotion is therefore defined as **rebinding the parent name to the
answered branch's State**:

```
// Promote replaces the State stored under `parent` with the answered
// branch's State (which already holds the branch To-tag, Record-Route,
// RemoteURI captured from the 2xx). Sibling branch States remain under
// their parent#tag keys, marked terminal. After Promote, Get(parent),
// Set(parent), and Active()==parent all return the answered branch.
func (m *Manager) Promote(parent, branchTag string)
```

Because the parent NAME now maps to the answered branch's State, the
runner's per-step `Set(parent)` reset resolves to the promoted branch,
and `sendRequest`'s `dialogs.Active()` reads (:983, :1007, :1023, :1054)
build ACK/BYE with the correct tags. This is the single aliasing rule
codex v2 asked for: promotion mutates the name→State binding, not a
transient `active` pointer.

- **Receive side (UAC):** `matchMsg` matches a 2xx on branch B →
  `captureDialogState` writes branch B's State → `Promote(parent, tagB)`.
- **Emit side (UAS):** the branch whose `200` we send is promoted; its
  local-tag is the To-tag the peer uses in ACK/BYE.

Promotion happens at match/answer time, NOT via `@branch` on the ACK
step. An `@branch B` annotation on a post-answer in-dialog step is a
redundant ASSERTION that the promoted dialog is branch B, not a switch
instruction; it must agree with the promoted branch or the step fails.

### Request-side branch matching (codex v1 BLOCKER)

`matchMsg`'s request path (:1929) gains the same branch-tag check as the
response path. For an inbound ACK/BYE/re-INVITE:
- If `step.Branch != ""`, the request must belong to the branch dialog
  bound to that label. Match by the dialog-identifying tag: for the emit
  side the request's To-tag equals our branch local-tag; the request's
  From-tag equals the peer's tag.
- A request that matches method but not branch is retained (same
  `pendingMsgs` path as responses) so a later branch step can claim it.

### ACK routing must be rekeyed by To-tag (codex v2 HIGH)

UAS-side 2xx-INVITE ACK does NOT flow through the `incoming` matcher; it
is routed separately. `sendResponse` publishes an `inviteAckRouting`
entry before `Respond` (:1609-1626), and `OnAck` consumes it (:819-830).
The key today is `inviteAckKey{callID, cseqNum}` — and the struct
already carries a TODO (:155): *"Once forking lands (cluster 6), the key
must also include the response To-tag to distinguish forked branches."*

Design (closing that TODO):
- `inviteAckKey` gains `localTag string` (the To-tag of the branch's
  2xx).
- `sendResponse` publishes one routing entry per branch it answers,
  keyed `{callID, cseqNum, branchLocalTag}`, pointing at the branch
  State.
- `OnAck` extracts the To-tag from the inbound ACK and looks up
  `{callID, cseqNum, ackToTag}`. The ACK FSM events
  (EventAckReceived → confirmed) fire on the BRANCH State, which is the
  same object now bound under the parent name after `Promote`. So ACK
  events land on the promoted parent — no divergence between branch and
  visible dialog.
- Non-forked calls set `localTag` to the single 2xx To-tag, so the
  existing single-dialog path is a fork-group-of-one with no behavior
  change.

This is required for emit-side tests where sipmaid (as the forking
proxy) receives the SBC's ACK/BYE on the answered branch.

## Scenario Language Additions (`pkg/parser`)

Reuse the existing `@dialog` Call-ID scoping machinery; add branch
scoping under a fork group.

<<<<<<< option-X: new @fork block syntax
A block annotation enclosing the forked responses, e.g.
`%% @fork.begin` / `%% @fork.end`, with per-line `%% @branch A`.
||||||| evaluation
New block grammar; parser must track begin/end state. More surface area.
=======
option-Y (proposed): per-step `%% @branch <label>` annotation, attaching
to the most recent step (same mechanism as `@assert.*` and `@cseq`,
`parser.go:105-131`). The first INVITE establishes the fork parent
implicitly (the active dialog). Each branch label maps to a distinct
peer-tag the emit side generates or the receive side observes.

```
UAC->>DUT: INVITE
DUT->>UAS: INVITE
UAS-->>DUT: 180 Ringing
%% @branch A
UAS-->>DUT: 180 Ringing
%% @branch B
UAS-->>DUT: 200 OK
%% @branch B
UAC->>DUT: ACK
%% @branch B
```
>>>>>>> option-Y

**Chosen: option-Y.** `@branch <label>` is a POST-STEP annotation: it
attaches to the most recent step (the `lastStepIndex` mechanism shared
by `@cseq` and `@assert.*`, parser.go:105-131), setting `step.Branch`.
It is NOT carry-forward state like `@dialog` — each branch-scoped step
must carry its own `@branch` line. This distinction matters: `@dialog`
inherits across subsequent steps; `@branch` does not.

**Required AST + parser wiring (codex v2 MEDIUM).** `types.Step` has no
`Branch` field today and `applyStepAttrs` (parser.go:557) has no
`branch` case. The implementation must:
- add `Branch string` to `types.Step` (`pkg/types/types.go`);
- add `case "branch": step.Branch = a.value` to `applyStepAttrs`;
- route `@branch` through the post-step attach path alongside `@cseq`
  (parser.go:124-131), NOT the carry-forward `@dialog` path.
On the emit side, the first response carrying a new branch label causes
`sendResponse` to mint a fresh local-tag for that branch and remember the
label→tag mapping. On the receive side, the first response observed for a
branch binds the label to the observed peer To-tag; subsequent steps with
the same label assert tag equality.

## Emit Side (UAS generates forks)

`sendResponse` changes:
- If `step.Branch != ""` and the branch is new, mint a fresh local-tag
  (`sip.GenerateTagN(16)`), create the branch dialog via
  `EnsureBranch(parent, branch)`, and use that tag in the To header.
- If the branch already exists, reuse its local-tag (so `180`-A, `200`-A
  carry the same To-tag).
- Branch dialogs share the parent's Call-ID and the inbound INVITE's
  From-tag as their remote-tag.

When one branch is answered (`200`), the other branches are abandoned:
no further responses are sent on them. The SBC drives cleanup by ACKing
only the answered branch and (per RFC 3261 §12-§15) discarding the others.

## Receive Side (UAC tracks forks)

The message pump (`diago.go:1231`) does not change — it keeps pumping all
`tx.Responses()` into `incoming`. `matchMsg` gains branch-tag matching.
The first response for a branch label binds label→To-tag in the dialog
model; subsequent same-label steps require that To-tag.

## RFC Reference Map

| Topic | RFC | Sections |
|---|---|---|
| Multiple early dialogs from forking | RFC 3261 | §12.1, §13.2.2.4, §16.7 |
| Forked INVITE response handling (UAC) | RFC 3261 | §12.1.2, §13.2.2 |
| Forking proxy response aggregation | RFC 3261 | §16.7 |
| Early dialog / To-tag identity | RFC 3261 | §12.1.1, §12.2 |
| CANCEL of unanswered branches | RFC 3261 | §9.1, §15 |

## What This Design Explicitly Does NOT Do

- **True concurrent Expect (E4).** Deferred. Expect stays serialized;
  the dialog-keyed retention buffer makes ordering between branches
  irrelevant, which is sufficient for the cert tests. If a future
  scenario needs two branches waited on by genuinely concurrent
  goroutines on one endpoint, that needs per-branch channels (option-1).
- **Proxy-role forking** (sipmaid forking one received INVITE to N real
  downstream sipmaid endpoints). The emit side simulates a fork by
  generating N early-dialog responses from a single endpoint; it does not
  relay to N separate UAS endpoints. Cert tests only need the simulated
  shape.
- **Glare across branches.** Out of scope; reuse cluster 1's single
  updatingDirection glare gate per branch if it ever arises.
- **Automatic CANCEL generation for abandoned branches.** The SBC under
  test owns abandonment; sipmaid only stops responding on a branch.

## Open Questions

1. **Branch label binding on receive side.** When two `180`s arrive
   before either branch step runs, both are retained. The first `@branch
   A` step claims the first-by-arrival `180`, binding A→that To-tag. Is
   first-by-arrival acceptable, or must the script pin a branch to a
   specific To-tag value? Proposed: first-by-arrival, since the cert
   tests do not care which physical fork is "A".
2. **pendingMsgs cap.** `cseqStashLimit` is 100. Keep, or lower for fork
   groups (a fork of N branches × few responses is well under 100)?
3. **Fork parent identity.** Proposed: the active dialog's name at INVITE
   time is the fork parent. Confirm this composes with `@dialog`-named
   flows (a named dialog that then forks).
4. **Emit-side abandoned-branch state.** Do abandoned branches need an
   explicit terminal phase (e.g. PhaseCancelled) for `@assert.events`
   visibility, or is "no further responses" enough?
