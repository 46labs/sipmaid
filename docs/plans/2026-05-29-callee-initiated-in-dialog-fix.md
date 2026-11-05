# Callee-Initiated In-Dialog Request Fix

**Date:** 2026-05-29
**Status:** Implemented in `8de5e36` (v0.1.19). v4: codex v3 review folded (forked-answer branch seeding, resolveTarget fallback test, actionable ownership diagnostic)
**Parent:** Cluster 3 prereq (`2026-05-29-cluster-3-refer-notify-replaces.md`)
**Target version:** `v0.1.18` (standalone before cluster 3; `v0.1.17` consumed by echo-mode-fix #5)

## Decision Record

<<<<<<< v1
v1 scopes a standalone fix for callee-initiated in-dialog request
transmission. Treats the issue as a single defect path covering BYE,
re-INVITE, and (after cluster 3) REFER from the UAS side. Investigation
listed as tasks because root cause is not yet confirmed in the code; the
defect is documented only in `e2e/sip/README.md` and the
`project_back_to_back_response_flake.md` memory note.
||||||| codex review v1
v1 BLOCKER: framed the problem as a `sendRequest` routing-choice
defect with five hypotheses around dialog selection, target
resolution, and tag orientation. Code inspection at
`pkg/endpoint/diago.go:1097-1211`, `pkg/endpoint/diago.go:1840-1881`,
and `pkg/dialog/state.go:272-291` shows the actual root cause is
broader and unlisted: the UAS never captures a complete established
dialog identity at all. `sendRequest`'s in-dialog path requires
`id.Established=true` + CallID + LocalTag + RemoteTag + RemoteURI
populated; `Established` is only set by `CaptureFromResponse`,
which runs solely on the UAC side after 2xx-to-INVITE. On the UAS
side, `sendResponse` mints/stores only the local To-tag — never
populates the inbound INVITE's Call-ID, remote From-tag, remote
Contact, or the `Established` flag. v1's hypothesis #3 was closest
but materially under-scoped; #1 should not lead.
v1 HIGH: investigation order is wrong. Diagnostic #1 ("does a BYE
show up at the peer") only proves a BYE-shaped request can be
emitted and received, not whether it carries correct dialog
identity. The inbound BYE handler at `pkg/endpoint/diago.go:766-827`
accepts any BYE-shaped request — so an out-of-dialog BYE with a
fresh tag and random Call-ID would superficially "work" while still
being wire-incorrect.
v1 HIGH: acceptance criteria misses a real failure mode. Even if
the UAS transmits a BYE and the peer responds, runner-scoped
response matching can still fail because `matchMsg` compares the
response's Call-ID against the local dialog state when
`step.Dialog` is set (`pkg/endpoint/diago.go:2402-2418`). New
dialogs start with a freshly-generated Call-ID
(`pkg/dialog/state.go:367-375`); UAS receive-side code never
replaces it with the inbound INVITE's Call-ID. "BYE appeared on
the UAC inbound channel" is not enough — acceptance needs a full
UAS-BYE / peer-200 round trip through the runner with assertions
on reused Call-ID, From/To tags, and remote target.
v1 MEDIUM: hypothesis #2 (`resolveTarget` before `RemoteURI`
fallback) is real and stays as the secondary defect. #4 looks
weak; #5 is shaped wrong — storage is partially populated on the
UAS side, not UAC-oriented. Reorder: missing UAS identity #1,
`resolveTarget` ordering #2, demote #4/#5.
v1 MEDIUM (cross-cutting from cluster-3 review): acceptance scope
is too narrow for cluster-3 dependencies. Cluster 3 needs
callee-initiated in-dialog REFER plus UAS-originated NOTIFY on the
same dialog. Prereq acceptance proves only UAS-initiated BYE and
a BYE-shaped runner path. Either add a non-BYE arbitrary-method
integration test here or document that cluster 3 absorbs the
verification.
=======
v2 reshapes the root-cause section around missing UAS
established-dialog identity capture as the lead hypothesis.
Reorders the investigation to verify dialog state first, then
built-header content, then peer receipt. Expands acceptance to a
full UAS-BYE / peer-200 round trip through the runner with
Call-ID + tag + remote-target assertions. Demotes the dialog-
selection hypothesis to a forked/multi-dialog follow-up risk.
Adds a non-BYE in-dialog send (re-INVITE for hold, or arbitrary
method) to acceptance so cluster 3's callee-initiated REFER /
NOTIFY needs are exercised on the same code path before the
prereq lands.
||||||| codex review v2
v2 HIGH: root-cause section omits `RouteSet` (Record-Route)
capture. `sendRequest` appends Route headers from `id.RouteSet`
for in-dialog requests at `pkg/endpoint/diago.go:1189-1197`. The
v2 root-cause text only names Call-ID, tags, RemoteURI; this is
accurate for direct loopback but incomplete for routed SBC/proxy
dialogs where a UAS-originated BYE/REFER must reuse the inbound
INVITE's Record-Route set.
v2 HIGH: "capture in inbound INVITE handler vs. in `sendResponse`"
framing is too binary. The code shape wants split responsibility,
not either/or. Request-derived identity (Call-ID, RemoteTag,
RemoteURI, RouteSet) belongs at request receipt on the
already-captured `originDialog` at `pkg/endpoint/diago.go:775`.
"This dialog is now established" (`Established=true`) should
only flip after successful 2xx send, in the same lifecycle area
as the existing UAS To-tag stabilization at
`pkg/endpoint/diago.go:1852`. Handler-only risks marking an
unanswered INVITE as sendable in-dialog too early; sendResponse-
only keeps state artificially incomplete and misses the natural
binding point.
v2 MEDIUM: investigation order is mostly right for the single-
dialog defect, but interleaved cases need an earlier "did this
inbound request bind to the right dialog/branch at all?" check
ahead of value assertions. Receive path binds inbound server
transactions to `d.dialogs.Active()` and stores them in
`pendingTx[method]` at `pkg/endpoint/diago.go:776` — keyed by
method only, not transaction. In multi-dialog/forked cases this
can populate a coherent identity on the wrong `dialog.State` or
overwrite a same-method pending transaction.
v2 MEDIUM: non-BYE arbitrary-method acceptance is necessary but
not sufficient for cluster 3 risk. Proves the generic UAS
in-dialog request build/send path. Cluster 3 needs explicit
REFER + NOTIFY verification on the same established dialog
(distinct OnRefer/OnNotify handlers at `pkg/endpoint/diago.go:976-979`;
response matching method-keyed at `pkg/endpoint/diago.go:2097`).
A single arbitrary-method test won't catch sequencing issues
around "REFER accepted → one or more NOTIFYs on the same dialog."
v2 nit: out-of-dialog path does NOT generate a fresh Call-ID at
send time. It reuses the dialog's preinitialized random Call-ID
from `NewState` at `pkg/dialog/state.go:363-376`. v2 wording
"generates fresh From + Call-ID" is imprecise; the Call-ID is
preinit, not generated at send.
=======
v3 adds `RouteSet` (Record-Route) to the missing identity fields
covered by the fix. Rewrites the fix scope as a split
responsibility: request-derived fields (Call-ID, RemoteTag,
RemoteURI, RouteSet) captured at inbound INVITE receipt on the
already-captured originDialog (`pkg/endpoint/diago.go:775`);
`Established=true` flipped only at successful 2xx send in the
same lifecycle area as the existing UAS To-tag stabilization
(`pkg/endpoint/diago.go:1852`). Adds a forked/multi-dialog
caveat to the investigation order: state-first assumes a
single active dialog with non-overlapping server transactions;
forked or multi-dialog interleavings need an earlier
"correct dialog/branch ownership" check before field assertions.
Tightens acceptance language to clarify the arbitrary-method
test is necessary for cluster 3 prerequisites but not sufficient;
cluster 3 itself owns explicit REFER+NOTIFY verification.
Corrects the Call-ID precision: out-of-dialog UAS BYE reuses the
preinit Call-ID from NewState, which mismatches the peer's view
of the dialog (still incorrect; the description is now precise).
||||||| codex review v3
v3 HIGH: split-capture scope is incomplete for forked UAS answer
branches. When a 200 answers on a sibling branch,
`ResolveOrCreateBranch` (`pkg/dialog/manager.go:225-275`) seeds the
new branch from `forkRootSeed` carrying Call-ID, CSeq,
LastInviteCSeq, Phase, PhaseHistory, Role, PeerName — but does NOT
inherit `RemoteTag`, `RemoteURI`, `RouteSet`, or `Established`. A
later UAS BYE/REFER originated from the promoted sibling branch
still builds from incomplete identity even with receipt-time
capture on the parent. Fix must also copy request-derived fields
onto `respDialog` after `Promote`, or extend the branch seed to
include them.
v3 MEDIUM: acceptance set does not yet force the `resolveTarget`
fallback. The proposed round-trip tests all use normal resolvers,
so they prove identity capture but not the secondary defect at
`pkg/endpoint/diago.go:1123-1144` where `resolveTarget(step.To)`
hard-fails before `id.RemoteURI` fallback consults captured
remote Contact. Add one acceptance case where `step.To` is
intentionally non-resolvable and success depends on the captured
remote Contact.
v3 MEDIUM: investigation caveat references `dm.AllDialogs()`
which does not exist in `dialog.Manager` (codex v3 confirms; the
Manager has `Names()`, `Get(name)`, `Active()`, `Branches(parent)`
— see `pkg/dialog/manager.go:91-345` for the method surface).
The real hazard is `pendingTx[method]` being a single-slot
method-keyed map (`pkg/endpoint/diago.go:74-78`,
`pkg/endpoint/diago.go:777`). Diagnostic must explicitly say
how to assert ownership on a concrete `State`/branch using
existing manager primitives.
=======
v4 adds **forked-answer branch seeding** to the fix scope:
either extend `forkRootSeed` to inherit the request-derived
identity fields (`RemoteTag`, `RemoteURI`, `RouteSet`,
`Established`), or copy those fields from the parent onto
`respDialog` immediately after `Promote` so the promoted branch
carries complete identity. Lands a forked-answer integration
test (`TestUASInitiatedBYEFromPromotedBranch`) covering the case
where a fork's 2xx-answering branch is the originator of the
in-dialog request.

v4 adds a **no-resolver-fallback acceptance test**
(`TestUASInitiatedBYENoResolver`) that runs with `step.To` set to
a participant name that `resolveTarget` cannot resolve, asserting
the request succeeds via `id.RemoteURI` fallback. Forces the
secondary defect to be exercised.

v4 rewrites the investigation caveat to use existing
`dialog.Manager` primitives (`Names()`, `Get(name)`,
`Branches(parent)`) and to name the actual hazard concretely:
`pendingTx[method]` is a single-slot method-keyed map at
`pkg/endpoint/diago.go:74-78` + `pkg/endpoint/diago.go:777`,
so concurrent same-method server transactions on one endpoint
overwrite. Diagnostic specifies "assert the inbound request's
Call-ID resolves to the expected `*dialog.State` via
`dm.Get(name)` before reading identity fields; if the resolved
state is the wrong branch, the hazard is fork-routing, not
identity capture."
>>>>>>> v4

## Problem

Per `e2e/sip/README.md`:

> In-dialog requests work caller-initiated. Callee-initiated in-dialog
> BYE (callee = the side that received the INVITE) does not currently
> transmit — keep the originator of any in-dialog request as the
> caller (the side that sent the initial INVITE).

This is a defect in `Diago.sendRequest`'s in-dialog routing when the
endpoint sending the request is the UAS. The README note has been the
load-bearing workaround in every cert scenario to date: every
in-dialog request (BYE, re-INVITE for hold) is scripted from the UAC
side regardless of who would issue it on real Teams DR wire.

`22d2611 fix: send routable BYE on dialog cleanup` addressed a related
but different code path (runner auto-cleanup BYE with empty step
fields). Test-author-scripted BYE from UAS still fails.

## Why now

Cluster 3 (REFER + NOTIFY + REPLACES) cannot ship without this. The
§11.7 transfer certifications (`11711`, `11713`, `11714`, several
consultative variants) require REFER originated by the Teams party
(= UAS in our PSTN-inbound topology). Hacking around it scenario-side
is not possible: the transferor MUST be the Teams user.

The fix is also valuable on its own. Every existing cert scenario
that scripts a "PSTN BYEs" because UAS-BYE doesn't work is technically
inverted from the wire shape the certifier expects to see; closing
this lets us write scenarios that match real call flow.

## Root cause (confirmed via code inspection in codex v1 review)

**Primary cause: missing UAS established-dialog identity capture.**

`Diago.sendRequest`'s in-dialog code path
(`pkg/endpoint/diago.go:1097-1211`) requires the dialog snapshot's
`Established=true` and uses `CallID`, `LocalTag`, `RemoteTag`,
`RemoteURI`, **`RouteSet`** (Record-Route, appended as Route headers
on outbound in-dialog requests at `pkg/endpoint/diago.go:1189-1197`)
to build the request. `Established` is only set by
`CaptureFromResponse` (`pkg/dialog/state.go:272-291`), which is
only called on the UAC response path after a 2xx-to-INVITE
(`pkg/endpoint/diago.go:1458-1466`).

On the UAS side, `sendResponse` (`pkg/endpoint/diago.go:1840-1881`)
mints and caches only the local To-tag. It does NOT populate the
inbound INVITE's Call-ID, the remote From-tag (peer's tag), the
remote Contact (RemoteURI), the Record-Route set, or set
`Established=true`. As a result, when the UAS attempts an in-dialog
request, the dialog snapshot takes the out-of-dialog code path: it
reuses the UAS dialog's preinitialized random Call-ID from `NewState`
(`pkg/dialog/state.go:367-376`) — which does not match the peer's
view of the call — generates a fresh From-tag, calls
`resolveTarget(step.To)` against a participant name the UAS
endpoint has no configured target for, and either fails outright
("cannot resolve target") or emits a malformed out-of-dialog BYE
with a stranger Call-ID that no peer can correlate. In routed /
SBC scenarios the missing RouteSet additionally means the BYE
bypasses required proxies even if the other fields were correct.

**Secondary cause: `resolveTarget` ordering vs. `RemoteURI` fallback.**

Even with `Established=true`, `resolveTarget(step.To)`
(`pkg/endpoint/diago.go:1123`) is called *before* the
`inDialog && id.RemoteURI` R-URI override
(`pkg/endpoint/diago.go:1147`). On UAS-side in-dialog requests where
`step.To` doesn't match any configured-target participant, the
resolution fails and the function exits early with
`"cannot resolve target"`. This needs the resolution path to
consult `id.RemoteURI` first for in-dialog requests.

**Demoted (lower-likelihood causes, kept for completeness):**

- *`d.dialogs.Active()` mis-selection in forked / multi-dialog cases.*
  Real risk but not the default-path failure; surfaces only when the
  alias has been promoted to a sibling branch.
- *Tag orientation in `dialog.State`.* Codex review confirmed
  storage is endpoint-local (not UAC-oriented); the UAS's
  `LocalTag` is correctly its own To-tag when it sends 2xx
  (`pkg/endpoint/diago.go:1846-1875`). Not a defect.
- *`fromUser`/`toUser` semantic inversion.* Cross-check confirmed
  these are correct for the UAS sending case.

## Investigation Order (state-first, then headers, then receipt)

Order matters: a transmitting BYE proves nothing if it's
out-of-dialog. Codex v1 HIGH: confirm dialog state contents
*before* observing peer receipt.

**Multi-dialog / forked caveat (codex v2 MEDIUM, v3 MEDIUM
sharpened):** This order assumes a single active dialog with
non-overlapping server transactions. The hazards in concurrent
flows:

1. **`pendingTx[method]` is single-slot, method-keyed**
   (`pkg/endpoint/diago.go:74-78` + `pkg/endpoint/diago.go:777`).
   Two concurrent inbound requests of the same method on one
   endpoint overwrite each other in the pending map. The second
   request's transaction is lost.

2. **Inbound server transactions bind to `d.dialogs.Active()`**
   (`pkg/endpoint/diago.go:776`). If a switch in active dialog
   happens between request receipt and response build, a
   coherent identity can land on the wrong `dialog.State`.

For forked or multi-dialog cases, prepend an ownership-check
diagnostic using existing `dialog.Manager` primitives
(`pkg/dialog/manager.go:91-345`): given an inbound request's
Call-ID and any fork-branch tag, walk `dm.Names()` plus
`dm.Branches(parent)` to find the `*dialog.State` that holds
that Call-ID. Assert the resolved state matches the dialog
the test expected to receive the request on, BEFORE asserting
identity-field contents on that state. If the resolved state is
the wrong branch, the hazard is fork-routing in the receive path,
not identity capture in the fix under investigation.

1. **State assertion — what does the UAS dialog actually contain?**
   New test in `pkg/endpoint/diago_in_dialog_test.go`:
   - Set up UAC + UAS pair.
   - Drive a normal INVITE → 200 → ACK flow to PhaseAnswered.
   - At PhaseAnswered, snapshot `Identity()` on the UAS-side
     dialog. Assert:
     - `id.Established == true`
     - `id.CallID == <inbound INVITE Call-ID>`
     - `id.LocalTag == <UAS-generated To-tag from 200>`
     - `id.RemoteTag == <UAC-supplied From-tag>`
     - `id.RemoteURI == <inbound INVITE Contact>`
   - Expectation: this test FAILS today on at least
     `Established`, `CallID`, `RemoteTag`, and `RemoteURI`. The
     failure surface is the diagnostic — root cause confirmed.

2. **Header assertion — what does the built BYE actually look like?**
   With the state-population fix in progress, intercept the BYE
   built by UAS-side `sendRequest` (use a logging hook or a
   test-only message inspector). Assert the BYE carries the
   inbound INVITE's Call-ID, swapped From/To with correct tags,
   and R-URI from `id.RemoteURI`. This isolates header-construction
   bugs from state-population bugs.

3. **Peer receipt — round-trip confirmation.**
   With state + headers verified, assert UAS-side BYE arrives at
   the UAC, the UAC sends 200, the 200 returns to the UAS, and
   `matchMsg`'s `step.Dialog`-scoped response matching accepts
   the 200 against the UAS dialog (verifying Call-ID + tag reuse
   end-to-end).

## Fix Scope

The change must:

- **Add UAS-side established-dialog identity capture in a SPLIT
  responsibility** (codex v2 HIGH — not handler-only, not
  sendResponse-only):
  - **At inbound INVITE receipt** (`pkg/endpoint/diago.go:775`,
    in `blockingHandler` against the already-captured
    `originDialog`): capture from the inbound request the
    Call-ID, the remote From-tag (peer's tag → `RemoteTag`),
    the remote Contact URI (`RemoteURI`), and the Record-Route
    set (`RouteSet`). These are request-derived identity fields;
    the natural binding point is at request receipt.
  - **At successful 2xx send** (`pkg/endpoint/diago.go:1852`,
    in the same lifecycle area as the existing UAS To-tag
    stabilization): set `Established=true`. Until 2xx is
    actually sent, the dialog is not established and in-dialog
    requests are not permitted; flipping the flag here matches
    RFC 3261 §12.1 dialog lifecycle.
- **Propagate identity to promoted fork branches** (codex v3
  HIGH — forked-answer case). `ResolveOrCreateBranch`
  (`pkg/dialog/manager.go:225-275`) seeds new branches from
  `forkRootSeed` carrying Call-ID, CSeq, LastInviteCSeq, Phase,
  PhaseHistory, Role, PeerName — but NOT `RemoteTag`, `RemoteURI`,
  `RouteSet`, or `Established`. When a sibling branch is the one
  that answers and gets promoted, a UAS-side BYE/REFER originated
  from the promoted branch still builds from incomplete identity
  even with receipt-time capture on the parent. The fix must
  either:
  - Extend `forkRootSeed` to carry the request-derived identity
    fields and seed every branch from it (cleanest), OR
  - At `Promote`, copy the request-derived identity fields from
    the parent State onto the promoted branch State.

  Both are acceptable code-architecturally; pick whichever races
  cleaner under `identityMu`.
- **Refactor `resolveTarget` ordering.** For in-dialog requests
  with `id.RemoteURI` set, consult `id.RemoteURI` as the target
  before falling back to participant-name lookup. Avoids the
  "cannot resolve target" hard-fail.
- **Keep all existing scenarios passing.** The UAC-initiated
  in-dialog path must remain unchanged behaviorally.
- **Cover BYE, re-INVITE, and non-BYE arbitrary methods** in
  the integration test surface (codex v1 MEDIUM from cluster-3
  review). This is **necessary but not sufficient** for cluster
  3 prereq (codex v2 MEDIUM): cluster 3 still adds explicit
  REFER/202/NOTIFY sequencing tests on the same established
  dialog. The non-BYE test here proves the generic primitive;
  cluster 3 owns REFER/NOTIFY-specific sequencing audit.

## What This Plan Explicitly Does NOT Do

- REFER / NOTIFY / REPLACES — cluster 3.
- PRACK / UPDATE — cluster 2 (deferred per cluster-3 reordering).
- New scenario annotations.
- Changes to the runner's auto-cleanup BYE (already fixed in
  `22d2611`).

## Acceptance Criteria

- **Dialog-state assertion test passes** — `TestUASEstablishedDialogIdentity`
  (or similar) verifies all six identity fields populated on UAS
  side after INVITE → 200 → ACK:
  - `id.Established == true` (set on 2xx send)
  - `id.CallID == <inbound INVITE Call-ID>` (captured on request receipt)
  - `id.LocalTag == <UAS-generated To-tag from 200>`
  - `id.RemoteTag == <UAC-supplied From-tag>` (captured on request receipt)
  - `id.RemoteURI == <inbound INVITE Contact>` (captured on request receipt)
  - `id.RouteSet == <inbound INVITE Record-Route>` (codex v2 HIGH — captured on request receipt)

  Runs under `-race`.
- **Full round-trip UAS-BYE test passes** — `TestUASInitiatedBYERoundTrip`
  (or similar) verifies:
  - UAS-side BYE built with the inbound INVITE's Call-ID, swapped
    From/To with correct tags, R-URI from captured `RemoteURI`,
    Route headers from captured `RouteSet` (codex v2 HIGH).
  - UAS-side BYE arrives at UAC's `matchMsg` channel.
  - UAC returns 200; 200 arrives back at UAS.
  - With `step.Dialog` set, `matchMsg`'s Call-ID-scoped response
    matching (`pkg/endpoint/diago.go:2402-2418`) correctly
    associates the 200 with the UAS dialog. (Codex v1 HIGH: this
    is the previously-missing acceptance leg — UAS responses can
    fail to match even after BYE transmission if Call-ID isn't
    reused.)

- **Routed UAS-BYE test passes** — `TestUASInitiatedBYEThroughProxy`
  (or similar) verifies the same round trip with a Record-Route
  set on the inbound INVITE so the BYE's Route headers can be
  asserted, both for presence AND order (codex v3 MEDIUM —
  Route header order is load-bearing for upstream routing).
  Catches the proxy/SBC failure mode that loopback tests miss
  (codex v2 HIGH).

- **No-resolver-fallback test passes**
  (`TestUASInitiatedBYENoResolver`) — `step.To` set to a name
  that `resolveTarget` cannot resolve. The request must succeed
  by consulting `id.RemoteURI` as the target. Without this case,
  the secondary `resolveTarget` ordering defect is not exercised
  by any other acceptance test (codex v3 MEDIUM).

- **Forked-answer test passes**
  (`TestUASInitiatedBYEFromPromotedBranch`) — fork pattern with
  multiple early branches, one sibling answers (200), gets
  promoted, then originates a UAS-side BYE. The promoted branch
  must carry full request-derived identity (codex v3 HIGH).
- **Non-BYE UAS in-dialog request covered** — at minimum
  `TestUASInitiatedReINVITE` (or `TestUASInitiatedArbitraryMethod`
  using a stand-in method) confirms the same primitive works for
  methods other than BYE. Cluster 3's REFER + NOTIFY ride this same
  surface.
- **Scripted scenarios** in `pkg/endpoint/testdata/uas-initiated-bye.md`
  and `pkg/endpoint/testdata/uas-initiated-reinvite.md` (or
  equivalents) exercise the fixes end-to-end through the runner
  using `%% @dialog`-named scenarios.
- `e2e/sip/README.md` note about callee-initiated in-dialog BYE
  removed (its workaround is no longer needed).
- All existing cert tests still pass.
- Tagged as `v0.1.18`.

## Codex Review Prompt (v4)

Prompt codex with:

> Review `docs/plans/2026-05-29-callee-initiated-in-dialog-fix.md`
> v4. The plan has been reshaped through three codex review cycles.
> v4 addresses codex v3: adds forked-answer branch seeding to the
> fix scope (via `forkRootSeed` extension or post-`Promote` copy);
> adds a no-resolver-fallback acceptance test that forces the
> `resolveTarget` ordering defect to be exercised; rewrites the
> forked/multi-dialog investigation caveat to use existing
> `dialog.Manager` primitives (`Names()`, `Get(name)`,
> `Branches(parent)`) instead of a non-existent
> `AllDialogs()`; names the actual `pendingTx[method]` single-slot
> hazard concretely; adds a forked-answer integration test to
> acceptance; asserts Route-header order in the routed test.
>
> Independently assess:
>
> 1. Is the v2 root-cause section accurate against the actual code
>    paths? Anything still misdiagnosed?
> 2. The investigation order (state → headers → receipt) — is it
>    the right shape, or are there interleaving cases (concurrent
>    requests, fork branches) where the order needs different
>    sequencing?
> 3. The fix scope: capture identity in the inbound-INVITE handler
>    vs. in `sendResponse` — which is the right code-architectural
>    choice given how `dialog.State` is shared between UAC and UAS
>    flows? Are there race conditions either choice introduces?
> 4. Acceptance criteria — does the round-trip test cover the failure
>    modes you'd worry about? Anything still uncovered?
> 5. Does the non-BYE arbitrary-method test sufficiently cover what
>    cluster 3 will need from the same code surface, or does cluster
>    3 still need additional verification on top?
