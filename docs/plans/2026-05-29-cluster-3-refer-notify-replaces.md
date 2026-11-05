# Cluster 3: REFER + NOTIFY + REPLACES

**Date:** 2026-05-29
**Status:** Implemented in `fcb87ce` (v0.1.19). v4: codex v3 review folded (stale LastNotifyStatus text scrubbed, Supported:replaces opt-in, Referred-By coverage, probation reopen dropped, concurrent-NOTIFY race test added)
**Parent:** `2026-05-22-v2-roadmap.md` (cluster 3, reordered ahead of cluster 2)
**Prerequisite:** `2026-05-29-callee-initiated-in-dialog-fix.md` (`v0.1.18`)
**Target version:** `v0.1.19` (`v0.1.17` consumed by echo-mode-fix #5)

## Decision Record

<<<<<<< v1
v1 scopes REFER + NOTIFY + REPLACES with first-class subscription
modeling. NOTIFY is in (not deferred per the original roadmap entry —
RFC 5589 §7 requires NOTIFY-sipfrag for the transferor to know whether
the transfer succeeded; without it, audit can't distinguish "REFER
accepted but transfer failed at the target" from "transfer succeeded").

REFER is independent of PRACK + UPDATE. The arbitrary-method execution
path that cluster 2 was going to land first is already mostly in place
(`sendRequest` builds requests via `sip.RequestMethod(step.Method)`,
`matchMsg` matches by method equality). What's missing is per-method
FSM hooks for REFER/NOTIFY, which we add directly.

Pulled forward from cluster 2 foundation (small slice only):
- F4 capability headers — `Allow:` adds REFER + NOTIFY when cluster 3
  lands. No other cluster-2 F-items pulled.
- F5 event log — needed for subscription lifecycle events that don't
  drive phase transitions.

Deferred (cluster 2 reactivates after cluster 3 ships):
- F1 early-dialog state capture — REFER is in-dialog only, doesn't
  need the early-dialog bit.
- F2 firstProvisional — UPDATE-specific.
- F3 SDP role state machine — REFER doesn't carry SDP; the
  Replaces-bearing INVITE follows existing INVITE SDP rules.
- M1-M3 PRACK + UPDATE main work.
- M4 carrier profile + capability defaults — picked up in cluster 2.

The roadmap reordering (cluster 3 ahead of cluster 2) is recorded in
`2026-05-22-v2-roadmap.md` and is driven by the Microsoft Teams DR SBC
certification §11.7 transfer block being the next active cert push.
||||||| codex review v1
v1 BLOCKER: subscription state machine is internally contradictory
and not RFC-grounded. M8 (line 225) says `Pending → Active` on first
NOTIFY, but the Wire-Construction section (lines 323-330) flips to
`Pending → Active` on 2xx-to-REFER. RFC 3515 §2.4.4-2.4.7 says an
accepted REFER creates a subscription and "always results in an
immediate NOTIFY"; the referrer must be ready to receive that NOTIFY
before the REFER transaction completes. The initial NOTIFY body
SHOULD be `SIP/2.0 100 ...` for pending and CAN even be a terminating
NOTIFY immediately. RFC 6665 §4.1.2.4 / §4.1.3 says the subscriber
learns subscription state from the `Subscription-State` header in
NOTIFY; until the first NOTIFY arrives the resource is effectively
neutral. v1's choice to activate on 2xx-to-REFER invents RFC state
from the 2xx alone. State transitions must be driven by the first
matching NOTIFY's `Subscription-State`, with the initial NOTIFY
allowed to be `active` or `terminated`.
v1 HIGH: NOTIFY correlation mechanism and attended-transfer wire
shapes mix up several RFC mechanisms.
  - M7 (line 217) keys routing on "Subscription-State id-param".
    RFC 3515 §2.4.6 puts the REFER correlation token in the `Event`
    header as `Event: refer;id=<refer-cseq>` — mandatory on the
    second and later REFERs in the same dialog. The id-param is on
    `Event:`, not `Subscription-State:`.
  - The cite to RFC 6665 §4.4.1 is wrong section. §4.4.1 is the
    new-dialog subscription matching case; subscriptions created
    inside an existing dialog match on same-dialog + matching
    `Event` headers per §4.1.3.
  - Replaces advertisement story is wrong. RFC 5589 §6, §7 examples
    show `Supported: replaces` (and commonly `Require=replaces` on
    the Refer-To URI or resulting INVITE), not "Replaces in Allow".
    Allow is for methods.
v1 HIGH: M6 forks the existing schema. `Step.DialogName` (lines
521-530) duplicates the already-existing `Step.Dialog` at
`pkg/types/types.go:122`. The parser already handles `%% @dialog
<name>` and carries the value forward into `Step.Dialog`
(`pkg/parser/parser.go:75-135`); the runner (`pkg/runner/runner.go:130-133`)
and `matchMsg` (`pkg/endpoint/diago.go:2248-2270`) already rely on
`step.Dialog` for dialog scoping. Adding `DialogName` creates a
second primitive for the same concept and will collide with
existing parser behavior and with cluster-2 reactivation.
v1 HIGH: M9 cleanup doesn't actually solve transfer cleanup. The
current cleanup loop (`pkg/runner/runner.go:855-895`) iterates
endpoints, calls `dm.Active()` once per endpoint, and sends at
most one BYE per endpoint. In consultative transfer, a single
endpoint owns multiple independent established dialogs. A fixed
2-second wait on whichever dialog happens to be active leaves
non-active legs ungated and uncleared. Cleanup must change shape
from "active dialog per endpoint" to "iterate all relevant dialogs
per endpoint, gate each by its own subscription state."
v1 MEDIUM (cross-plan): prereq plan is directionally right but its
acceptance scope is narrow. Cluster 3 needs callee-initiated REFER
on the same primitive plus UAS-originated NOTIFY. The prereq's v1
proves only UAS-initiated BYE. Either the prereq adds non-BYE
arbitrary-method coverage OR cluster-3 absorbs that verification.
v1 also confirmed: pulling forward `eventHistory` + `AdvertiseMethods`
is forward-compatible with cluster-2 reactivation; the test-design
constraint preserves the cluster-2 SDP race rule for Replaces-bearing
INVITEs.
=======
v2 rewrites the subscription state machine to be NOTIFY-driven per
RFC 3515 + RFC 6665. REFER send/accept creates a local correlation
record (`Subscription{Event, ReferCSeq, State: Pending}`) but does
NOT transition state; state transitions are driven by the first
matching NOTIFY's `Subscription-State` header, which can be
`pending` / `active` / `terminated`. The first NOTIFY is expected
immediately after 2xx-to-REFER per RFC 3515 §2.4.4-2.4.7 and may
terminate the subscription on its own.
v2 fixes NOTIFY correlation: route on `Event: refer;id=<refer-cseq>`
per RFC 3515 §2.4.6 (not `Subscription-State id-param`). Cite
RFC 6665 §4.1.3 for in-dialog subscription matching, not §4.4.1
(which is the new-dialog case). Replaces support is advertised via
`Supported: replaces` (and `Require=replaces` on the Refer-To URI
or the resulting INVITE) per RFC 5589 §6, §7. Allow stays scoped to
methods only.
v2 drops `Step.DialogName`. Uses the already-existing `Step.Dialog`
field (`pkg/types/types.go:122`) and the already-existing
`%% @dialog` parser support (`pkg/parser/parser.go:116`,
`pkg/runner/runner.go:130-133`). For multi-dialog scenarios the
parser already carries `step.Dialog` forward; `sendRequest` consults
`step.Dialog` for dialog selection where set, falling back to
`d.dialogs.Active()` otherwise (existing pattern). No new AST slot.
v2 rewrites M9 cleanup. Loop changes from "iterate endpoints, take
`dm.Active()`" to "iterate endpoints, iterate all dialogs known to
the endpoint's `DialogManager`, gate each dialog by its own
subscription state, send per-dialog BYE." Each dialog cleanup waits
briefly for its own subscription termination before forcing BYE.
v2 cross-references the prereq plan v2: the prereq acceptance now
includes a non-BYE UAS in-dialog request (re-INVITE / arbitrary
method) covering the same primitive cluster 3 needs for
callee-initiated REFER + NOTIFY. Cluster 3 itself adds REFER- and
NOTIFY-specific integration tests but does not re-test the
underlying in-dialog request primitive.
||||||| codex review v2
v2 BLOCKER (implementation drift): the plan body has stale v1
mechanics in the lower half. Schema Changes section at lines
~700-720 still defines the old `Subscription` struct without
`SubscriptionAwaitingFirstNotify` (uses bare `Pending → Active →
Terminated`). Implementation Order section at lines ~793-810 still
references `Step.DialogName` (M6), routing on
"Subscription-State id-param" (M7), and "create Subscription with
Pending; On 2xx-to-REFER, transition to Active" (M8). An
implementer could build the wrong thing from the implementation
phases even with the corrected M-section prose above.
v2 HIGH (request-side dialog discrimination): multi-dialog section
overstates what `matchMsg` already does. `matchMsg` scopes
RESPONSES by `step.Dialog` / Call-ID at `pkg/endpoint/diago.go:2251`
(`callIDMatchesStepDialog`); inbound REQUESTS are matched by
method (plus optional fork branch tag) at
`pkg/endpoint/diago.go:2298+`. Cluster 3's load-bearing
messages — REFER, NOTIFY, INVITE-with-Replaces — are all
REQUESTS. Without request-side dialog discrimination, concurrent
consult/transfer legs on one endpoint will misclaim each other's
inbound traffic.
v2 HIGH (LastNotifyStatus semantic muddle): the Subscription
struct comment defines `LastNotifyStatus` as "last sipfrag status
observed in a NOTIFY"; the NOTIFY-response section says it's
updated on receipt of the 200 OK to NOTIFY. Different signals.
Overwriting sipfrag 503 with transport-level 200 would make
`@assert.refer.succeeded` and cleanup decisions wrong.
v2 HIGH (resolver syntax drift): plan uses hyphenated dialog
references `{dialog.d2.call-id}` / `{dialog.d2.local-tag}`. The
existing resolver at `pkg/dialog/manager.go:447-460` uses
underscore-based field names: `call_id`, `local_tag`,
`remote_tag`, `remote_uri`, `established`. v2 also claims
`%% @dialog <name>` binds "participant or step scope"; the
parser at `pkg/parser/parser.go:115` treats it only as a
carry-forward annotation. Avoidable schema churn.
v2 HIGH (cluster-2 cross-plan conflict): cluster-2 v8 plan at
`docs/plans/2026-05-23-cluster-2-prack-update.md:213-220` says
the post-cluster-2 Allow default becomes
`[INVITE, ACK, BYE, CANCEL, OPTIONS, PRACK, UPDATE]` — NO
REFER/NOTIFY. If cluster 3 lands first and cluster 2 is applied
literally later, cluster 2 regresses transfer capability
advertisement. Cluster 2 F0 schema also does not include
`SupportedOptionTags` that cluster 3 v2 introduces. The Allow
default merge and SupportedOptionTags schema addition need
recording in both plans.
v2 MEDIUM (Teams DR header-size coverage): per Microsoft Learn
"Teams Phone System Direct Routing: SIP protocol", Teams uses
large Teams-shaped `Refer-To` / `Referred-By` values with
encoded transfer context; the doc notes the Refer-To header can
be up to ~400 characters. No test in the cluster-3 plan exercises
this case. Coverage gap for the cert target.
v2 MEDIUM (cleanup wait latency): a flat 2-second per-dialog
wait is not RFC-driven and adds several seconds of tail latency
to normal tests when 2-3 live dialogs need gating. Use
event-driven polling (block on a subscription-terminated channel)
with a smaller per-dialog ceiling, or a global cleanup budget.
v2 MEDIUM (test-design race exposure): test design section
correctly exempts REFER/NOTIFY from the SDP race rule but misses
the separate multi-dialog request-routing race — concurrent
inbound NOTIFY / REFER / INVITE-with-Replaces on one endpoint
still need explicit dialog discrimination.
v2 LOW (upstream diago): upstream `diago` at
`~/go/pkg/mod/github.com/emiago/diago@v0.28.0/dialog_session.go:171`
has a TODO for `Event refer;id=...` support. Cluster 3 cannot
rely on upstream to solve multi-REFER correlation.
v2 confirms: `EventReferProgress` does not need 100/180/183
subtypes; `Referred-By` should stay pass-through (do not
auto-generate); `dialog.Manager` should stay map-based (already
correct backbone) — what's missing is iteration + request-side
match scoping.
=======
v3 deletes the stale duplicate Subscription struct from Schema
Changes (was at ~700) and replaces it with a reference to the
authoritative M1 definition. Rewrites Implementation Order
phases B + D entirely to match the corrected M-section: no
`Step.DialogName`, NOTIFY-driven subscription state, `Event:
refer;id=<cseq>` correlation.

Adds new work item M10: request-side dialog discrimination.
`matchMsg`'s request path (`pkg/endpoint/diago.go:2298+`) gains
a Call-ID / dialog-scoping check parallel to
`callIDMatchesStepDialog` for responses, so concurrent inbound
REFER / NOTIFY / Replaces-INVITE on one endpoint route to the
correct dialog. Promoted from a "follow-up risk" into cluster 3
proper because it's load-bearing for consultative transfer.

Clarifies `Subscription.LastNotifyStatus`: it is the sipfrag
status from the NOTIFY body, NOT the transport-level 200 OK to
NOTIFY. Adds a separate `Subscription.LastNotifyTransportStatus`
field if observability of NOTIFY transport responses is needed
(probably not for cluster 3; defer).

Fixes resolver syntax to match existing
`pkg/dialog/manager.go:447-460`: `{dialog.d2.call_id}`,
`{dialog.d2.local_tag}`, `{dialog.d2.remote_tag}`. New cluster-3
fields added to the same Resolve switch: `replaces` (pre-formatted
tuple), `replaces_uri_escaped` (URI-encoded form). Drops the
"participant or step scope" claim on `@dialog` — it's
carry-forward only per `pkg/parser/parser.go:115`.

Cross-plan resolution: cluster-3 v3 records the Allow-default
contract that cluster 2 reactivation must honor. Cluster 2 v8 to
be updated separately (small edit) to merge REFER + NOTIFY into
its post-cluster-2 Allow default and to add SupportedOptionTags
to its F0 schema. Both edits queued under the cluster-3 release.

Adds Teams DR Refer-To header-size coverage as a dedicated
integration test: outbound REFER with a Refer-To header value of
≥400 characters carrying encoded Teams transfer context. Asserts
the SBC neither truncates nor rejects the header.

Reshapes M9 cleanup wait from flat 2-second per-dialog to
event-driven: subscription termination fires a channel close on
`Subscription`, cleanup blocks on the channel with a per-dialog
ceiling (default 500ms) plus a global cleanup budget
(default 3 seconds, matching the existing `cleanupDialogs`
context timeout at `pkg/runner/runner.go:858`). Multi-dialog
cleanup latency is bounded by the global budget, not the sum of
per-dialog waits.

Adds multi-dialog request-routing race to Test Design Constraints
as a first-class concern alongside the cluster-2 SDP race.

Notes upstream diago's TODO at
`~/go/pkg/mod/github.com/emiago/diago@v0.28.0/dialog_session.go:171`;
cluster 3 implements `Event: refer;id=...` correlation locally
without upstream dependency.
||||||| codex review v3
v3 HIGH: stale text in the NOTIFY-response section still says
transport-level 200 receipt updates `LastNotifyStatus`. The
schema section correctly says it's sipfrag-derived. An
implementer could still wire the wrong signal into audit and
cleanup.
v3 HIGH: `Supported: replaces` is modeled as a global default-on.
This would change every INVITE / 200 OK in non-transfer scenarios.
Make it opt-in per participant (or scenario/cluster-gated), not
the repo-wide empty-default.
v3 MEDIUM: Teams cert coverage still narrow. Microsoft's current
DR SIP doc describes transfer context being carried in
`Referred-By` and related parameters, not only `Refer-To`. Add
an integrity/pass-through assertion for `Referred-By`.
v3 MEDIUM: drop the edge-case "late `active` after `terminated`
for `probation`" rule. RFC 6665 destroys the subscription on the
terminating NOTIFY transaction; post-terminated NOTIFY on the
same subscription should be treated as stale/invalid, not as a
reopen path. The probation use case applies to event packages
that explicitly support resubscription (per RFC 6665 §4.1.3
NOTE), not to refer-event subscriptions.
v3 (clarifications): cluster-2 v9 should ship in the SAME release
train as cluster 3, not as a precondition — so the later draft
cannot regress `Allow` / `Supported` semantics. cluster 2's
schema must gain `SupportedOptionTags` as an ADDITION, not an
overwrite of the cluster-3 participant model. Allow must be
additive (cluster-2 cannot drop REFER/NOTIFY when extending with
PRACK/UPDATE).
v3 (additional test request): add one explicit integration test
with concurrent NOTIFYs on two live dialogs sharing method and
endpoint, so M10 request-side dialog discrimination is proven
under contention.
v3 (Allow / SUBSCRIBE note): Microsoft's example transfer-capable
ALLOW includes SUBSCRIBE even though RFC-wise the implicit REFER
subscription does not require first-class SUBSCRIBE support.
Document why SUBSCRIBE is omitted from the cluster-3 Allow
default (cluster 3 implements no SUBSCRIBE method handling).
=======
v4 scrubs the stale text in the NOTIFY-response section. Updates
the wire-construction NOTIFY-response paragraph to explicitly
state `LastNotifyStatus` is updated only from the sipfrag body's
status-line on the inbound NOTIFY request, never from the 2xx
acknowledging NOTIFY receipt.

v4 changes `Supported: replaces` from a repo-wide default-on to
**opt-in per participant**. Participants explicitly mark themselves
as Replaces-capable via `SupportedOptionTags = ["replaces"]`
in their definition; cluster-3 cert scenarios add this flag where
needed. The default empty value means existing non-transfer cert
scenarios continue to emit INVITE/200 without `Supported:
replaces`, preserving wire-shape parity with v0.1.16. Closes
codex v3 HIGH and resolves the v3 open question on the default.

v4 adds **`Referred-By` integrity coverage**: cluster 3's Teams DR
cert scenarios assert `Referred-By` round-trips unchanged through
the SBC alongside `Refer-To`. Added as a sub-assertion in the
existing `cert-117xx-teams-refer-large-header.md` scenario and as
a dedicated assertion helper `@assert.header.preserved
Referred-By`.

v4 drops the probation reopen rule from the edge-case table. The
edge-case row "Multiple NOTIFYs in flight (proxy reorders)" is
rewritten: post-terminated NOTIFYs on the same subscription are
treated as stale; the subscription stays terminated. RFC 6665
destroys the subscription on the terminating NOTIFY transaction;
no reopen path for refer-event.

v4 adds a **concurrent-NOTIFY race integration test**
(`TestConcurrentNotifyOnTwoDialogs`) that drives two live dialogs
on a single endpoint, each with an open REFER subscription, then
fires inbound NOTIFYs on both within ~1ms. M10 request-side
discrimination must route each NOTIFY to the correct
Subscription. Catches the same-method `pendingTx` overwrite
hazard (`pkg/endpoint/diago.go:74-78`,
`pkg/endpoint/diago.go:777`) if M10 isn't strict enough.

v4 documents the Allow / SUBSCRIBE omission: cluster 3 advertises
`Allow: ..., REFER, NOTIFY` (no SUBSCRIBE). The implicit
refer-event subscription per RFC 3515 §2 does not require
first-class SUBSCRIBE method handling; cluster 3 ships no
SUBSCRIBE wire path. Microsoft's example ALLOW list includes
SUBSCRIBE for transfer-capable SBCs, but Microsoft's DR SIP doc
does not require it for inbound REFER handling — cluster 3
revisits SUBSCRIBE-in-Allow if a cert trace shows Microsoft
rejecting the SBC for omitting it.

v4 clarifies cross-plan release sequencing in the Phase G item:
cluster-2 v9 ships in the same release train as cluster 3 (not
as a precondition). Cluster 2's later reactivation must treat
`Allow` and `SupportedOptionTags` as additive — REFER, NOTIFY,
and `replaces` must NOT be dropped when cluster-2 extends those
fields with PRACK, UPDATE, 100rel.
>>>>>>> v4

## Goal

Add first-class SIP primitives for call transfer scenarios that the
MS Teams Direct Routing SBC certification §11.7 block exercises:

- **REFER (RFC 3515)** — in-dialog refer-to request, blind and
  consultative transfer.
- **NOTIFY with `message/sipfrag` (RFC 5589, RFC 3515)** — transfer
  progress, terminating on success or failure.
- **Implicit refer-event subscription (RFC 3515 §2)** — created by
  REFER, terminated by `Subscription-State: terminated`.
- **Replaces header (RFC 3891)** — INVITE-with-Replaces for
  consultative transfer; the Refer-To URI's embedded `Replaces=`
  parameter resolves against a tracked dialog at the harness.

## Current State Inventory

What sipmaid has today:

- `Diago.sendRequest` constructs requests for arbitrary method strings
  via `sip.NewRequest(method, recipientURI)` at `diago.go:1151`.
  REFER and NOTIFY *messages* will build with no code changes.
- `Diago.matchMsg` matches incoming requests by method equality.
  Inbound REFER/NOTIFY will be received with no code changes.
- sipgo server handlers registered for REFER and NOTIFY (per
  cluster-2 inventory). They route through `blockingHandler` with no
  per-method handling.
- Dialog FSM (`pkg/dialog/state.go`) models INVITE/ACK/BYE/CANCEL
  lifecycle. No REFER, no NOTIFY, no subscription concept.
- `dialog.Manager` (`pkg/dialog/manager.go`) tracks dialogs by name +
  fork branches under a parent. Multi-dialog (independent dialogs
  from the same endpoint) is not exercised.
- Header passthrough via `%% @header` annotation supports arbitrary
  header names and values, but URI-escaping for embedded `Replaces=`
  parameters has not been tested.
- Body annotations support raw text via `%% @body.text` + content type
  via `%% @body.type`. No specific helper for sipfrag.

What's missing:

- **No subscription concept.** REFER creates an implicit Event: refer
  subscription per RFC 3515 §2; we have no place to track it.
- **No FSM events for REFER/NOTIFY.** Inbound REFER won't transition
  anything; inbound NOTIFY won't transition anything; outbound likewise.
- **No `Replaces` resolver.** Test authors can't construct
  `Replaces: <call-id>;to-tag=...;from-tag=...` against a previously
  established dialog by name. The dialog tuple isn't surfaced as a
  scenario variable.
- **No multi-dialog scenario support.** A scenario establishing two
  independent dialogs from the same endpoint (A↔B, then A↔C for
  consultative transfer) cannot disambiguate `Active()` between them.
- **No sipfrag body builder.** NOTIFY's body needs to be
  `Content-Type: message/sipfrag` with a status-line body like
  `SIP/2.0 100 Trying`. No helper exists.
- **Cleanup logic doesn't know about REFER/NOTIFY.** `cleanupEligible`
  could fire a stray BYE while a transfer is mid-flight if phase
  reads as Answered/Held and the subscription state isn't consulted.

## Scope of Cluster 3

### F-foundation (pulled forward from cluster 2, REFER-scoped only)

- **F4-r. Capability advertisement for REFER + NOTIFY.** Outbound
  INVITE and 200-OK-to-INVITE include `Allow: INVITE, ACK, BYE,
  CANCEL, OPTIONS, REFER, NOTIFY`. Driven by
  `Participant.AdvertiseMethods` from cluster 2's F0 schema
  (which we land partially: `AdvertiseMethods` field only, no
  `Reliable100rel` or `CarrierProfile`).
- **F5. Event log on `dialog.State`.** Append-only `[]Event` bounded
  to `EventLogCap = 256` (drop-oldest on overflow). Surfaces via
  `State.EventHistory()` under `phaseMu`. Used by both the new
  subscription events here and (later) cluster 2's PRACK/UPDATE
  events.

### M-main work

- **M1. First-class Subscription type.** New file
  `pkg/dialog/subscription.go`. The subscription tracks a REFER's
  refer-event subscription per RFC 3515 + RFC 6665.

  **State machine** (codex v1 BLOCKER — NOTIFY-driven, not 2xx-driven):

  Per RFC 3515 §2.4.4-2.4.7, an accepted REFER creates a
  subscription and "always results in an immediate NOTIFY"; the
  initial NOTIFY MAY carry `Subscription-State: pending` (with
  sipfrag `100 Trying`), `active` (in-progress), or `terminated`
  (transfer completed or rejected immediately). Per RFC 6665
  §4.1.2.4 / §4.1.3, the subscriber learns subscription state from
  the `Subscription-State` header in NOTIFY, NOT from the 2xx to
  REFER. v1's "activate on 2xx-to-REFER" invented RFC state.

  ```go
  type Subscription struct {
      // Event package: "refer" for cluster 3.
      Event       string
      // CSeq of the REFER that created the subscription. Used as
      // the id parameter in subsequent REFERs on the same dialog
      // (RFC 3515 §2.4.6) and to correlate inbound NOTIFYs to
      // this subscription.
      ReferCSeq   uint32
      // State per RFC 6665 §4.1.3. Untriggered until first NOTIFY
      // arrives. Initial Pending is a LOCAL marker meaning "REFER
      // accepted, awaiting first NOTIFY"; it is NOT the RFC
      // "pending" state — the RFC state is whatever the first
      // NOTIFY's Subscription-State header says.
      State       SubscriptionState
      // Last sipfrag status observed in a NOTIFY on this
      // subscription. Used by audit and by cleanup gating.
      LastNotifyStatus int
      // Terminated reason (RFC 6665 §4.1.3): noresource, timeout,
      // probation, deactivated, giveup, rejected, invariant, etc.
      // Empty until terminated.
      TerminatedReason string
  }
  type SubscriptionState int
  const (
      // SubscriptionAwaitingFirstNotify is a LOCAL marker: REFER
      // 2xx received, no NOTIFY yet. Codex v1 BLOCKER: this is
      // NOT RFC "Pending" — we cannot know the RFC state until the
      // first NOTIFY arrives.
      SubscriptionAwaitingFirstNotify SubscriptionState = iota
      // SubscriptionPending is RFC "pending" from a NOTIFY with
      // Subscription-State: pending.
      SubscriptionPending
      SubscriptionActive
      SubscriptionTerminated
  )
  ```

  Tracked per dialog: `State.subscriptions []*Subscription`,
  protected by `phaseMu`. Lookup by `(Event, ReferCSeq)`. Multiple
  subscriptions per dialog supported (a peer could chain refers).

- **M2. REFER FSM events.**
  ```go
  EventReferSent      Event = "refer_sent"       // outbound REFER
  EventReferReceived  Event = "refer_received"   // inbound REFER
  EventReferAccepted  Event = "refer_accepted"   // 2xx to REFER
  EventReferRejected  Event = "refer_rejected"   // 4xx/5xx/6xx to REFER
  EventReferTimeout   Event = "refer_timeout"    // transaction timeout
  ```
  No new phase. REFER lives inside `PhaseAnswered` /
  `PhaseHeld`. The subscription tracks transfer lifecycle; phase
  doesn't.

- **M3. NOTIFY FSM events.**
  ```go
  EventNotifySent       Event = "notify_sent"
  EventNotifyReceived   Event = "notify_received"
  // Sipfrag status helpers — derived from the NOTIFY body.
  EventReferProgress    Event = "refer_progress"     // sipfrag 1xx
  EventReferSucceeded   Event = "refer_succeeded"    // sipfrag 2xx
  EventReferFailed      Event = "refer_failed"       // sipfrag 3xx-6xx
  EventSubscriptionTerminated Event = "subscription_terminated"
  ```

- **M4. Sipfrag body builder.** New scenario annotation
  `%% @body.sipfrag <status-line>` produces a body of:
  ```
  Content-Type: message/sipfrag;version=2.0

  SIP/2.0 <status-line>
  ```
  Validated at parse time: status-line must match `\d{3} .+`.

- **M5. Replaces header resolver + dialog-tuple substitution**
  (codex v2 HIGH — corrected to match existing resolver syntax).
  `%% @dialog <name>` is the EXISTING carry-forward annotation
  (parser.go:115); cluster 3 doesn't change its scope. The
  existing variable resolver at `pkg/dialog/manager.go:447-460`
  exposes `call_id`, `local_tag`, `remote_tag`, `remote_uri`,
  `established` (underscore-named). Cluster 3 adds two
  Replaces-shaped fields to the same Resolve switch:
  - `{dialog.<name>.replaces}` — pre-formatted RFC 3891 tuple
    `<call_id>;to-tag=<remote_tag>;from-tag=<local_tag>`.
  - `{dialog.<name>.replaces_uri_escaped}` — URI-encoded form
    (`;` → `%3B`, `=` → `%3D`) for embedding inside the
    Refer-To URI's `?Replaces=` parameter.

  Used in scenarios:
  ```
  %% @header Refer-To: <sip:+15551234567@example.com?Replaces={dialog.d2.replaces_uri_escaped}>
  ```
  Or for a Replaces header directly on an INVITE:
  ```
  %% @header Replaces: {dialog.d2.replaces}
  ```

- **M6. Multi-dialog scenario support** (codex v1 HIGH — reused
  existing primitives, no new schema). Today `dialog.Manager`
  tracks fork branches under one parent and the parser already
  supports `%% @dialog <name>` as a carry-forward annotation that
  flows into `Step.Dialog` (`pkg/parser/parser.go:116`,
  `pkg/types/types.go:122`). The runner already calls
  `r.dm.Set(step.Dialog)` and `ep.SetDialog(step.Dialog)` when
  `step.Dialog != ""` (`pkg/runner/runner.go:130-133`), and
  `matchMsg` already scopes inbound matching against
  `step.Dialog` (`pkg/endpoint/diago.go:2248-2270`).

  What's missing for multi-dialog (consultative transfer A→B then
  A→C from the same UAC) is **dialog.Manager support for multiple
  independent dialogs per endpoint**, not a new AST slot. v1's
  `Step.DialogName` proposal is dropped — `Step.Dialog` is the
  single primitive.

  Cluster 3 adds to `dialog.Manager`:
  - Multiple independent named dialogs coexisting (today's manager
    treats fresh `Set(name)` as switching the alias; consultative
    transfer needs both dialogs LIVE simultaneously, not
    aliased-to-one-at-a-time). Verify whether existing behavior
    already supports this (codex audit: "single carry-forward
    `Step.Dialog`" suggests one-at-a-time today); extend if
    needed.
  - Iteration over all live dialogs known to an endpoint (used by
    M9 cleanup gating).

  Scenario authoring uses the EXISTING annotation:
  ```
  %% @dialog d1
  UAC->>DUT: INVITE
  ...
  %% @dialog d2
  UAC->>DUT: INVITE  (Refer-To target, consultative)
  ```

- **M7. NOTIFY subscription routing** (codex v1 HIGH — corrected).
  Inbound NOTIFY routes to a Subscription on the dialog. Match key
  per RFC 6665 §4.1.3 (in-dialog subscription matching, NOT §4.4.1
  which is the new-dialog case): same Call-ID + From-tag + To-tag +
  matching `Event` header value. The REFER correlation token is
  `Event: refer;id=<refer-cseq>` per RFC 3515 §2.4.6, mandatory on
  the second and later REFERs in the same dialog (the id-param is
  on `Event:`, NOT on `Subscription-State:`). `matchMsg` extracts
  the Event header (including `;id=...` if present) and dispatches
  the NOTIFY to the matching Subscription. Mismatched NOTIFY → 481.

- **M8. REFER subscription creation** (codex v1 BLOCKER — corrected).
  When REFER is sent (UAC side) or received and 2xx-accepted (UAS
  side), a Subscription is created on the originating dialog with
  state `SubscriptionAwaitingFirstNotify`. **The 2xx-to-REFER does
  not change subscription state** — RFC 3515 §2.4.4-2.4.7 makes
  the first NOTIFY the carrier of subscription state.

  Subscription transitions are driven entirely by inbound NOTIFY
  carrying a `Subscription-State` header value:
  - `pending` → `SubscriptionPending`
  - `active` → `SubscriptionActive`
  - `terminated[;reason=...]` → `SubscriptionTerminated` (and
    record `TerminatedReason`)

  The first NOTIFY is expected immediately after 2xx-to-REFER per
  RFC 3515 §2.4.4 ("the referrer MUST be ready to receive NOTIFY
  before the REFER transaction completes"). A first NOTIFY with
  `Subscription-State: terminated` is RFC-legal and completes the
  subscription in a single NOTIFY (RFC 3515 §2.4.5).

- **M9. Per-dialog cleanup gating** (codex v1 HIGH — reshaped from
  endpoint-scoped to dialog-scoped). Today `r.cleanupDialogs`
  (`pkg/runner/runner.go:855-895`) iterates endpoints, calls
  `dm.Active()` once per endpoint, and sends at most one BYE per
  endpoint. In consultative transfer, a single endpoint owns
  multiple independent established dialogs simultaneously. The
  current shape leaves non-active dialogs ungated and unbYed.

  Cluster 3 rewrites the cleanup loop:
  ```
  for endpoint in r.endpoints:
      dm = endpoint.DialogManager()
      if dm is nil: continue
      for ds in dm.AllDialogs():           # NEW — iterate, not Active()
          if not cleanupEligible(ds): continue
          if ds.HasOpenSubscription("refer"):
              wait_for_subscription_termination(ds, timeout)
          peer = ds.Identity().PeerName
          if peer == "": continue
          endpoint.Send(ctx, BYE step with step.Dialog = ds.Name)
  ```

  The per-dialog wait is short (codex v1 open question:
  proposed 2s; revisit). If the subscription does not terminate in
  the wait window, BYE fires anyway with a warning. Cleanup uses
  `step.Dialog = ds.Name` so the existing `matchMsg`
  dialog-scoping (`pkg/endpoint/diago.go:2248-2270`) routes
  responses correctly per dialog.

### Assertion library additions

- **`%% @assert.events.contains <event-name>`** (pulled forward
  from cluster 2 F5 — same semantics). Asserts the named event
  fired in the dialog's event log.
- **`%% @assert.subscription.terminated event=<event-name>`** —
  asserts a subscription of the given event package terminated
  cleanly. Defaults to `event=refer`.
- **`%% @assert.refer.succeeded`** — convenience: asserts at
  least one REFER subscription reached `EventReferSucceeded`
  (sipfrag 2xx) before terminating. Used in success-path cert
  scenarios where the actual transfer outcome is the audit point.
- **`%% @assert.replaces.resolved dialog=<name>`** — asserts
  an inbound INVITE carried a Replaces header that matched a
  tracked dialog by the given name. Used in consultative-transfer
  audit on the receiving side.

### Out of scope (cluster 3 does NOT do)

- Out-of-dialog REFER (REFER as a dialog-creating request). Not on
  any cert path.
- SUBSCRIBE method or non-refer event packages (dialog, presence,
  message-summary, etc.). The Subscription type is designed to
  extend; the events list does not.
- Authentication challenges on REFER. Auth is roadmap-deferred.
- Norefersub (RFC 4488) — REFER without an implicit subscription.
  Some carriers may want this; defer until evidence on the cert
  path.
- Multiple-Recipient REFER (RFC 5368). Not on cert path.

## RFC Reference Map

| Feature | RFC | Key sections |
|---|---|---|
| REFER | RFC 3515 | §2 (subscription model), §2.4.4 (refer-id), §2.4.5 (NOTIFY body) |
| Replaces | RFC 3891 | §3 (semantics), §6.1 (UAS behavior) |
| Subscriptions | RFC 6665 | §4.1.3 (Subscription-State), §4.4.1 (Subscription identifier) |
| Sipfrag body | RFC 3420 | §2 (message/sipfrag format) |
| Transfer flows | RFC 5589 | §6 (blind transfer), §7 (attended transfer), §8 (call flows) |

## FSM Impact

**No new phases.** REFER is in-dialog, lives in PhaseAnswered /
PhaseHeld. The Subscription object on `dialog.State` carries the
transfer-specific lifecycle; phase stays where it was.

**Subscription as a sub-state.** Each in-flight REFER subscription is
tracked separately from dialog phase. Audit reads both:
- "dialog in PhaseAnswered AND has an Active subscription on
  refer-event" = transfer in progress.
- "dialog in PhaseAnswered AND has a Terminated subscription with
  LastNotifyStatus=200" = transfer succeeded; expect transferor BYE
  soon.

**New events** (listed in M2/M3 above) are non-phase events. They
append to the event log (F5) without changing `State.Phase`. Audit
reads them via `@assert.events.contains` or the higher-level
`@assert.refer.*` helpers.

**Cleanup interaction.** `cleanupEligible` (M9) consults
`State.HasOpenSubscription(event="refer")` and defers BYE while one
is open. Avoids the failure mode where the harness BYE-s the
transferor leg before the NOTIFY sipfrag 200 arrives, racing the
transfer outcome.

## Wire-Construction Impact

### REFER request

- In-dialog request: build via existing `sendRequest` in-dialog path.
  R-URI from `id.RemoteURI`, From/To with dialog tags, Route set.
- Mandatory headers per RFC 3515 §2.4:
  - `Refer-To: <uri>` — required. Built from
    `%% @header Refer-To: <...>`.
  - `Referred-By: <uri>` — optional but recommended (RFC 3892).
    Built from `%% @header Referred-By: <...>` when present.
- **`Event: refer;id=<cseq>`** on the second and later REFERs in
  the same dialog per RFC 3515 §2.4.6 (codex v1 HIGH). The
  id-param value is the REFER's CSeq number. Optional on the
  first REFER but recommended for explicit correlation with
  inbound NOTIFYs.
- For attended-transfer consultative INVITE (the Replaces-bearing
  INVITE that follows REFER): **`Supported: replaces`** advertised
  on the original INVITE / 200 OK per RFC 5589 §6, §7. The
  Replaces-bearing INVITE itself MAY carry `Require: replaces` if
  the test scenario asserts strict enforcement. **Allow** advertises
  methods only (REFER, NOTIFY); it does NOT advertise `replaces`
  (codex v1 HIGH — Allow vs Supported confusion in v1).
- On send success: create `Subscription{Event: "refer",
  ReferCSeq: <cseq>, State: SubscriptionAwaitingFirstNotify}` on
  `dialog.State`. Fire `EventReferSent`.

### REFER response (2xx)

- 202 Accepted is the canonical response (RFC 3515 §2.4.5).
- Built via existing `sendResponse` machinery.
- **2xx-to-REFER does NOT transition the subscription's RFC state.**
  The subscription stays in `SubscriptionAwaitingFirstNotify` until
  the first NOTIFY arrives carrying a `Subscription-State` header
  (codex v1 BLOCKER — v1 incorrectly activated on 2xx).
- Fire `EventReferAccepted` for observability.

### NOTIFY request

- In-dialog request on the refer-subscription dialog. Built via
  existing `sendRequest` in-dialog path with the cluster-3 sipfrag
  body builder (M4).
- Mandatory headers (codex v1 HIGH — corrected cites):
  - **`Event: refer`** (with `;id=<refer-cseq>` per RFC 3515 §2.4.6
    when correlating against a specific REFER on a dialog with
    multiple REFERs in flight).
  - **`Subscription-State`**: per RFC 6665 §4.1.3, one of:
    - `pending` (subscription accepted, not yet processing)
    - `active[;expires=...]` (in-progress; RFC 5589 transfer
      progress NOTIFY)
    - `terminated;reason=<reason>` (final NOTIFY; reason from
      RFC 6665 §4.2.2: `deactivated`, `probation`, `rejected`,
      `timeout`, `giveup`, `noresource`, `invariant`)
- Body: `Content-Type: message/sipfrag;version=2.0` plus
  `SIP/2.0 <status>` status-line (e.g., `SIP/2.0 100 Trying`,
  `SIP/2.0 200 OK`).
- **In-dialog NOTIFY subscription matching** uses same-dialog +
  matching `Event` header per RFC 6665 §4.1.3 (codex v1 HIGH:
  v1's cite to §4.4.1 was wrong section; that section covers
  new-dialog subscription matching).
- On send: append `EventNotifySent` plus the sipfrag-derived
  helper event (EventReferProgress / EventReferSucceeded /
  EventReferFailed) to the event log.

### NOTIFY response (inbound 200)

- Standard in-dialog response. No new wire shape.
- **The 200 OK to a NOTIFY request is transport-level acknowledgement
  only.** It does NOT update `Subscription.LastNotifyStatus` (codex
  v3 HIGH — v3 text incorrectly said it did). `LastNotifyStatus`
  is updated only when an inbound NOTIFY *request* arrives, parsed
  from the sipfrag body's status-line. Subscription state likewise
  transitions only on inbound NOTIFY requests' `Subscription-State`
  header, never on the 2xx to NOTIFY.
- The 2xx response is observed only for failure detection: if the
  peer returns 4xx/5xx/6xx to a NOTIFY we sent, log + fire
  `EventNotifyFailed`. No subscription state change.

### INVITE with Replaces (consultative)

- Standard out-of-dialog INVITE, plus:
- `Replaces: <call-id>;to-tag=<remote-tag>;from-tag=<local-tag>`
  header per RFC 3891 §3. Built via
  `%% @header Replaces: {dialog.<name>.replaces}` scenario
  substitution (M5).
- For scenarios asserting strict Replaces enforcement, the
  Replaces-bearing INVITE MAY carry **`Require: replaces`** per
  RFC 5589 §7. Built via `%% @header Require: replaces` when
  needed.
- The original (to-be-replaced) dialog's INVITE / 200 OK MUST
  have advertised **`Supported: replaces`** for the SBC / B-party
  to honor the Replaces-bearing INVITE per RFC 5589 §6. This is a
  participant-level setting; cluster 3 adds participant default
  `Supported: replaces` advertising on outbound INVITE + 200 OK
  for participants that opt in (codex v1 HIGH).
- No special wire-side handling for Replaces parsing — the SBC is
  what acts on it. The harness emits and audits.
- Audit: inbound INVITE with Replaces matches against tracked
  dialogs by tuple; `@assert.replaces.resolved dialog=<name>`
  validates the match.

### Embedded Replaces in Refer-To URI

- For consultative transfer, the REFER's Refer-To URI typically
  embeds the Replaces as a header parameter:
  ```
  Refer-To: <sip:c@example.com?Replaces=callid%3Bto-tag%3Dxxx%3Bfrom-tag%3Dyyy>
  ```
  Note the URL-escaping (`;` becomes `%3B`, `=` becomes `%3D`).
- `M5` resolver provides `{dialog.<name>.replaces_uri_escaped}` for
  this case to spare scenario authors from manual encoding.

## Scenario Language Additions

1. **`%% @dialog <name>`** is the EXISTING carry-forward annotation
   that flows into `Step.Dialog` (`pkg/parser/parser.go:116`).
   Cluster 3 does not change its syntax; consultative-transfer
   scenarios use distinct names per dialog. The dialog.Manager
   extension to support multiple live dialogs per endpoint is
   covered under M6.

2. **`%% @body.sipfrag <status-line>`** (NEW) on a NOTIFY step —
   the step's body is a `message/sipfrag` body with the given
   status line. Parser validates `\d{3} .+`.

3. **Variable substitution for dialog tuples** in any header
   value, extending the existing resolver at
   `pkg/dialog/manager.go:447-460` (underscore-named, matching
   existing convention):
   - `{dialog.<name>.call_id}` (existing)
   - `{dialog.<name>.local_tag}` (existing)
   - `{dialog.<name>.remote_tag}` (existing)
   - `{dialog.<name>.remote_uri}` (existing)
   - `{dialog.<name>.established}` (existing, returns "true"/"false")
   - `{dialog.<name>.replaces}` — NEW: pre-formatted RFC 3891 tuple
   - `{dialog.<name>.replaces_uri_escaped}` — NEW: URI-encoded form

4. **`%% @assert.events.contains <event-name>`** — same as
   cluster 2 F5 (pulled forward).

5. **`%% @assert.subscription.terminated [event=<name>]`** —
   asserts a subscription terminated. Defaults to `event=refer`.

6. **`%% @assert.refer.succeeded`** — asserts at least one REFER
   subscription reached `EventReferSucceeded`.

7. **`%% @assert.replaces.resolved dialog=<name>`** — asserts an
   inbound INVITE's Replaces header resolved to the named tracked
   dialog (for consultative-transfer receiver-side audit).

REFER and NOTIFY are regular methods in step lines — no new arrow
syntax. Examples:

**Blind transfer (one dialog, REFER + NOTIFYs):**
```mermaid
sequenceDiagram
  participant UAC
  participant DUT
  participant UAS

  UAC->>DUT: INVITE
  DUT->>UAS: INVITE
  UAS-->>DUT: 200 OK
  DUT-->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @header Refer-To: <sip:+18005551234@example.com>
  UAS->>DUT: REFER
  DUT->>UAC: REFER
  UAC-->>DUT: 202 Accepted
  DUT-->>UAS: 202 Accepted

  %% @body.sipfrag 100 Trying
  UAC->>DUT: NOTIFY
  DUT->>UAS: NOTIFY
  UAS-->>DUT: 200 OK
  DUT-->>UAC: 200 OK

  %% @body.sipfrag 200 OK
  UAC->>DUT: NOTIFY
  DUT->>UAS: NOTIFY
  UAS-->>DUT: 200 OK
  DUT-->>UAC: 200 OK

  UAS->>DUT: BYE
  DUT->>UAC: BYE
  UAC-->>DUT: 200 OK
  DUT-->>UAS: 200 OK

  %% @assert.refer.succeeded
```

**Consultative transfer (two dialogs, REFER w/ Replaces):**
The first dialog `d1` is the original A↔B call. The second dialog
`d2` is the consultation A↔C established mid-scenario. The REFER
on `d1` carries Refer-To with embedded Replaces pointing to `d2`,
allowing the SBC (or B) to splice the legs.

(Full example deferred to first-test PR; the wire shape is in RFC
5589 §7.)

## Schema Changes

**`pkg/dialog/State`:**
```go
type State struct {
    // ... existing ...

    // subscriptions tracks active refer-event (and future)
    // subscriptions created on this dialog. Append-only during
    // dialog lifetime; entries transition through their own
    // SubscriptionState. Guarded by phaseMu.
    subscriptions []*Subscription

    // eventHistory records every Transition + non-phase events
    // (REFER/NOTIFY/subscription lifecycle for cluster 3;
    // PRACK/UPDATE later for cluster 2). Append-only,
    // drop-oldest at EventLogCap. Guarded by phaseMu.
    eventHistory []Event
}
```

**`pkg/dialog/Subscription`** (new file): definition lives in
the **M1 section above** (`SubscriptionAwaitingFirstNotify`,
`SubscriptionPending`, `SubscriptionActive`, `SubscriptionTerminated`,
NOTIFY-driven state transitions). The v2 draft duplicated the
type definition here with the old state machine; v3 removes the
duplicate to avoid two contradicting sources of truth in one
plan (codex v2 BLOCKER).

**`LastNotifyStatus` semantics clarified** (codex v2 HIGH): the
field stores the sipfrag status from the NOTIFY body
(e.g. 100, 180, 200, 503), NOT the transport-level 200 OK that
acknowledges receipt of the NOTIFY. The audit annotations
(`@assert.refer.succeeded`) read this field; overwriting a
sipfrag 503 with a transport 200 would break the audit. The
sendRequest / matchMsg paths must be careful to update this
field only when parsing the NOTIFY body's status-line, never
when handling NOTIFY responses.

**`pkg/types/Participant`:**
```go
type Participant struct {
    // ... existing ...

    // AdvertiseMethods is the value of the Allow header on
    // outbound INVITE / 200 OK. Default if empty:
    // [INVITE, ACK, BYE, CANCEL, OPTIONS, REFER, NOTIFY].
    // Cluster 2 will extend the default with PRACK + UPDATE.
    AdvertiseMethods []string

    // SupportedOptionTags is the value of the Supported header on
    // outbound INVITE / 200 OK. Empty by default (codex v3 HIGH:
    // do NOT default-on "replaces"; non-transfer scenarios should
    // not advertise Replaces capability). Transfer scenarios mark
    // their participant explicitly:
    //     SupportedOptionTags = ["replaces"]
    // Cluster 2 will extend with "100rel" per-participant for those
    // opting into reliable provisional responses.
    // Codex v1 HIGH: replaces is an option tag advertised in
    // Supported, NOT a method advertised in Allow.
    SupportedOptionTags []string
}
```

**`pkg/types/Step`:**

`Step.DialogName` is NOT added — codex v1 HIGH confirmed the
already-existing `Step.Dialog` field at `pkg/types/types.go:122`
plus the `%% @dialog` parser support
(`pkg/parser/parser.go:75-135`) and runner integration
(`pkg/runner/runner.go:130-133`) cover the multi-dialog scenario
need. Cluster 3 reuses these primitives.

```go
type Step struct {
    // ... existing fields including Dialog string ...

    // BodySipfrag, when non-empty, produces a message/sipfrag
    // body with this status line (e.g. "100 Trying", "200 OK").
    // Mutually exclusive with BodyText.
    BodySipfrag string
}
```

`EventLogCap` is a package const in `pkg/dialog` (default 256).

## Implementation Order

**Phase A — Foundation (F-items):**

1. **F5 event log.** Add `eventHistory` to `dialog.State`,
   `EventHistory()` accessor under `phaseMu`, `EventLogCap` const.
   `Transition` appends to log. Add a `LogEvent(event Event)`
   method for non-phase events. Unit-tested.
2. **F4-r capability headers.** `AdvertiseMethods` on
   `Participant`. Default tail `[INVITE, ACK, BYE, CANCEL,
   OPTIONS, REFER, NOTIFY]`. `Allow:` header set on outbound
   INVITE + 200 OK via `sendRequest` / `sendResponse`.

**Phase B — Subscription primitives:**

3. **M1 Subscription type.** New `pkg/dialog/subscription.go`.
   `Subscription`, `SubscriptionState`, accessor methods. Unit-tested.
4. **dialog.State subscription management.** Add `subscriptions`
   field, `CreateSubscription(event, cseq)`,
   `FindSubscription(event, cseq) *Subscription`,
   `HasOpenSubscription(event) bool`, `TerminateSubscription(...)`.
   All guarded by `phaseMu`. Unit-tested.

**Phase C — Wire + FSM hooks:**

5. **M2 REFER FSM events** and **M3 NOTIFY FSM events.** Define
   the event constants. Hook into `sendRequest` (REFER/NOTIFY
   send), `matchMsg`/`fireOnReceived` (REFER/NOTIFY receive),
   response handlers. Each hook appends to event log and updates
   subscription state.
6. **M4 sipfrag body builder.** New scenario annotation
   `%% @body.sipfrag`. Parser support. `sendRequest` /
   `sendResponse` consult `step.BodySipfrag` and emit the
   appropriate Content-Type + body bytes.
7. **M7 NOTIFY subscription routing** (codex v2 HIGH — corrected).
   `matchMsg` extracts the `Event` header value (including
   `;id=<refer-cseq>` per RFC 3515 §2.4.6 when present) from
   inbound NOTIFY and matches on same-dialog + matching Event
   header per RFC 6665 §4.1.3. Updates the matched
   Subscription's state from the `Subscription-State` header
   (pending / active / terminated; never from 2xx-to-NOTIFY).
   Updates `LastNotifyStatus` from the sipfrag body's status-line
   (never from the 2xx-to-NOTIFY transport status). Mismatched
   NOTIFY → 481.
8. **M8 REFER subscription creation** (codex v2 BLOCKER —
   NOTIFY-driven state machine). On REFER send (UAC-side) or
   REFER receive + 2xx send (UAS-side), create
   `Subscription{State: SubscriptionAwaitingFirstNotify}`. 2xx
   to REFER fires `EventReferAccepted` (observability only) but
   does NOT change subscription state. RFC state is read from
   the first NOTIFY's `Subscription-State` header.
9. **M10 request-side dialog discrimination** (codex v2 HIGH —
   NEW for v3). `matchMsg`'s request-handling branch
   (`pkg/endpoint/diago.go:2298+`) gains a Call-ID / dialog-scoping
   check parallel to `callIDMatchesStepDialog` for responses
   (`pkg/endpoint/diago.go:2251`). When a step carries a
   `step.Dialog` annotation, inbound REFER / NOTIFY /
   INVITE-with-Replaces requests must match that dialog's Call-ID
   to claim the step. Without this, concurrent consultative-transfer
   legs on one endpoint misclaim each other's inbound traffic.

**Phase D — Replaces + multi-dialog:**

10. **M6 multi-dialog support** (codex v1+v2 HIGH — no new AST
    slot). Reuse existing `Step.Dialog` field at
    `pkg/types/types.go:122` and the `%% @dialog` carry-forward
    annotation at `pkg/parser/parser.go:115`. `dialog.Manager`
    is already map-keyed (codex v2 confirmation); cluster 3 adds:
    - `AllDialogs() []*State` iteration accessor (used by M9
      cleanup loop and by audit).
    - Multiple live dialogs per endpoint coexisting (verify
      current `Set(name)` semantics don't alias-switch live
      dialogs; extend if they do).
    - Request-side `step.Dialog` consultation in `sendRequest`
      for which dialog state to read in-dialog identity from
      (falls back to `Active()` for unannotated single-dialog
      scenarios).
11. **M5 Replaces resolver** (codex v2 HIGH — corrected syntax).
    Variable substitution `{dialog.<name>.<field>}` extends the
    existing resolver at `pkg/dialog/manager.go:447-460`. New
    underscore-named fields (matching existing convention):
    - `{dialog.<name>.replaces}` — pre-formatted RFC 3891 tuple
      `<call_id>;to-tag=<remote_tag>;from-tag=<local_tag>`.
    - `{dialog.<name>.replaces_uri_escaped}` — URI-encoded form
      for embedding in Refer-To URI query (`;` → `%3B`,
      `=` → `%3D`).
    Existing fields (`call_id`, `local_tag`, `remote_tag`,
    `remote_uri`, `established`) unchanged.

**Phase E — Cleanup + audit:**

12. **M9 cleanup gating** (codex v2 MEDIUM — event-driven,
    bounded). Cluster 3 rewrites `r.cleanupDialogs` from
    "iterate endpoints, take `dm.Active()`" to "iterate
    endpoints, iterate `dm.AllDialogs()`, per-dialog gate."
    Each dialog with `HasOpenSubscription("refer")` blocks on
    a subscription-terminated channel (closed by
    `TerminateSubscription`) with a per-dialog ceiling
    (default 500ms). The whole cleanup pass is bounded by the
    existing global context timeout
    (`pkg/runner/runner.go:858`, 3s). Multi-dialog cleanup
    latency is bounded by the global budget, not the sum of
    per-dialog waits. On per-dialog timeout, BYE fires anyway
    with a warning log entry.
13. **Assertion helpers.** `@assert.events.contains`,
    `@assert.subscription.terminated`,
    `@assert.refer.succeeded`, `@assert.replaces.resolved`.
    Parser + evaluator additions.

**Phase G — Cross-plan reconciliation:**

14. **Update cluster-2 v8 plan** (`docs/plans/2026-05-23-cluster-2-prack-update.md`)
    to merge REFER + NOTIFY into the post-cluster-2 Allow
    default (currently
    `[INVITE, ACK, BYE, CANCEL, OPTIONS, PRACK, UPDATE]` at
    line 220 — codex v2 HIGH cross-plan conflict) and to add
    `SupportedOptionTags` to its F0 schema list. Bump cluster-2
    plan to v9 with a brief decision-record note. Done as a
    cluster-3 release task, not a precondition.

**Phase F — Tests + verification:**

13. Parser tests: each new annotation.
14. Dialog unit tests: Subscription transitions, event log
    accessor, dialog-name lookup.
15. Integration tests:
    - Blind transfer (one dialog, REFER + NOTIFY 100 + NOTIFY 200)
    - Blind transfer that fails (REFER + NOTIFY 100 + NOTIFY 503)
    - Consultative transfer (two dialogs, REFER w/ Replaces)
    - REFER with malformed Refer-To → scenario error
    - NOTIFY with wrong subscription identifier → 481
    - Cleanup gating: in-flight transfer when scenario completes
    - Cleanup gating: final NOTIFY never arrives (per-dialog
      timeout fires, BYE issued with warning log) — codex v3
    - **`TestConcurrentNotifyOnTwoDialogs`**: two live dialogs on
      one endpoint each with an open REFER subscription; inbound
      NOTIFYs on both within ~1ms. M10 must route each to the
      correct Subscription. Catches the same-method
      `pendingTx[method]` overwrite hazard (codex v3 MEDIUM).
    - **Teams DR `Referred-By` preservation**: outbound REFER with
      a Microsoft-shaped `Referred-By` value carrying transfer
      context; assert the SBC round-trips the value byte-for-byte
      on the other leg, via `@assert.header.preserved Referred-By`
      (codex v3 MEDIUM).
16. Verification gate (`golangci-lint`, `go vet`, `-race`,
    integration -race).
17. Codex review of v1, iterate to vN, tag `v0.1.19`.

## Test Design Constraints

**SDP race (carried forward from cluster 2 v8):** REFER and NOTIFY
do not carry SDP (sipfrag is not SDP). They are exempt from
cluster 2's "no Expect on SDP-bearing inbound messages under -race"
rule. `Expect` is safe for REFER and NOTIFY.

The exception is **INVITE with Replaces** for consultative transfer:
the second INVITE carries SDP as any INVITE does, so the existing
cluster-2 rule applies (use `WaitForPhase` or assertion-event-based
sync rather than `Expect` under -race).

**Multi-dialog request-routing race (NEW per codex v2 MEDIUM):**
With M10 request-side dialog discrimination, scenarios that expect
inbound REFER / NOTIFY / INVITE-with-Replaces on a specific dialog
MUST stamp `%% @dialog <name>` on the receive step so `matchMsg`
can scope by Call-ID. Without the annotation, concurrent dialogs
on one endpoint race over which inbound request claims which
pending Expect — the Active() fallback is not deterministic across
overlapping in-dialog requests.

`@assert.events.contains` and `@assert.subscription.*` annotations
are race-clean by construction — they read the event log and
subscription list under `phaseMu`.

**Teams DR header coverage (codex v2 MEDIUM + v3 MEDIUM):** Per
Microsoft Learn ["Teams Phone System Direct Routing: SIP
protocol"](https://learn.microsoft.com/en-gb/microsoftteams/direct-routing-protocols-sip),
Teams transmits both Refer-To AND Referred-By values up to
~400 characters each carrying encoded transfer context. Cluster 3
covers both:
- `cert-117xx-teams-refer-large-header.md` — outbound REFER with
  a Refer-To value ≥ 400 chars (encoded transfer context format
  matching Teams). Asserts the SBC neither truncates nor rejects
  the header, and the resulting INVITE on the other leg carries
  the value intact.
- Same scenario adds a Referred-By value also ≥ 400 chars with
  encoded context (codex v3 MEDIUM). Both headers must
  round-trip byte-for-byte via `@assert.header.preserved
  Refer-To` and `@assert.header.preserved Referred-By`.

**SUBSCRIBE in Allow:** Cluster 3 advertises
`Allow: ..., REFER, NOTIFY` and deliberately omits SUBSCRIBE. The
implicit refer-event subscription per RFC 3515 §2 does not
require first-class SUBSCRIBE method handling, and cluster 3
ships no SUBSCRIBE wire path. Microsoft's example transfer-capable
ALLOW list includes SUBSCRIBE (codex v3 note), but Microsoft's
DR SIP doc does not require it for inbound REFER handling. If a
cert trace surfaces Microsoft rejecting the SBC for omitting
SUBSCRIBE in Allow, this is revisited; until then, advertising
methods we don't implement would invite REGISTER-of-subscription
traffic we cannot service.

## Edge Cases

| Case | Handling |
|---|---|
| REFER pre-answer (no 2xx-to-INVITE yet) | Protocol violation per RFC 5589. Runner rejects the step with an error before send. Inbound REFER pre-answer responded with 481. |
| NOTIFY for unknown subscription | Respond 481 Call/Transaction Does Not Exist. Log + fire `EventNotifyReceived` with subscription field empty. |
| Subscription expires without final NOTIFY | After scenario ends, cleanup gating's short wait expires; cleanup BYE fires; subscription marked terminated with reason `timeout`. |
| Multiple NOTIFYs in flight (proxy reorders) | Subscription state machine treats any NOTIFY arriving after `Terminated` as STALE — log + drop, no state change (codex v3 MEDIUM — RFC 6665 destroys the subscription on the terminating NOTIFY transaction; refer-event has no reopen path). The probation reason applies to event packages that explicitly support resubscription, which refer-event does not. |
| Refer-To with embedded Replaces, dialog not found | Scenario authoring error. Variable resolver fails with explicit error naming the unresolved `{dialog.<name>}`. |
| Inbound INVITE with Replaces, no matching dialog | Audit-side: `@assert.replaces.resolved` fails. Wire-side: harness still answers normally (the SBC is the one that should have rejected; we audit its decision). |
| Glare: REFER vs. inbound BYE | BYE wins (RFC 3261 §15.1 — established dialog terminated by either party). Subscription transitions to `Terminated` with reason `deactivated`. Outstanding REFER 2xx never arrives; `EventReferTimeout` fires after transaction timeout. |
| Two dialogs from same endpoint (consultative) | M6 multi-dialog support. Without it, scenarios cannot proceed. Tested explicitly. |
| Refer-To URI scheme not sip/sips | Allowed by RFC 3515 (could be tel:, http:, etc.) but the SBC may reject. Harness passes through; audit reflects SBC decision. |

## What This Plan Explicitly Does NOT Do

- PRACK / UPDATE / 100rel — cluster 2 (deferred after cluster 3).
- Out-of-dialog REFER.
- SUBSCRIBE method (only the implicit refer-event subscription is
  in scope).
- Other event packages (dialog, presence, message-summary, etc.).
- Refer-id parameter validation enforcement (RFC 3515 §2.4.4); we
  read it if present, don't fail on its absence.
- Norefersub (RFC 4488).
- Multiple-Recipient REFER (RFC 5368).
- Authentication challenges.
- Carrier profile defaults (cluster 2 M4 work).

## Open Questions

**Resolved in v2 (closed by codex v1):**

- ~~Activate subscription on 2xx-to-REFER or first NOTIFY?~~
  NOTIFY-driven per RFC 6665 §4.1.3.
- ~~Subscription identifier — id vs refer-cseq?~~ REFER CSeq per
  RFC 3515 §2.4.6, carried in `Event: refer;id=<cseq>`.
- ~~`Allow: ..., REFER, NOTIFY` premature advertisement?~~
  Feature-gate on cluster 3 fully landed.

**Resolved in v3 (closed by codex v2):**

- ~~`EventReferProgress` granularity?~~ Generic 1xx progress is
  sufficient; no 100/180/183 subtypes (codex v2 confirmation).
- ~~`Referred-By` enforcement?~~ Stay pass-through; do not
  auto-generate by default (codex v2 confirmation).
- ~~dialog.Manager extension shape?~~ Stay map-based (codex v2
  confirms current backbone is correct); add iteration accessor +
  request-side match scoping. No primary/secondary slots.
- ~~Resolver field naming?~~ Use existing underscore convention
  (`call_id`, `local_tag`, etc.); cluster 3 adds `replaces`,
  `replaces_uri_escaped` to the same Resolve switch.

**Resolved in v4 (closed by codex v3):**

- ~~`Supported: replaces` global default?~~ Resolved: opt-in per
  participant; empty default. Codex v3 confirmation.
- ~~Cross-plan cluster-2 v9 timing?~~ Resolved: same release
  train as cluster 3, not precondition. Codex v3 confirmation.

**Still open:**

1. **Per-dialog cleanup ceiling default.** v3 proposes 500ms
   per-dialog with a global 3s budget (matching existing
   `cleanupDialogs` context timeout). Codex v2 suggested
   "smaller per-dialog ceiling with global budget" — the 500ms
   number is a starting point. Validate with first scenarios.

2. **Teams DR header-size threshold for the cert-117xx test.** v3
   says ≥400 characters per Microsoft Learn. Should the test
   exercise exactly the Microsoft-documented max, or also probe
   beyond it to assert the SBC's robustness boundary? Defer to
   first test PR.

3. **SUBSCRIBE-in-Allow re-check.** v4 omits SUBSCRIBE from the
   Allow default. Microsoft's example transfer-capable ALLOW
   includes it. If first cert traces show rejection for omitting
   SUBSCRIBE, the omission becomes a defect — but cluster 3 has
   no SUBSCRIBE wire-path to advertise honestly. Document a
   minimum SUBSCRIBE responder (481 to any inbound SUBSCRIBE)
   only if cert traces actually require it.

## Codex Review Prompt (v4)

Prompt codex with:

> Review `docs/plans/2026-05-29-cluster-3-refer-notify-replaces.md`
> v4. The plan has been reshaped through three codex review cycles.
> v4 specifically addresses codex v3 findings: stale
> NOTIFY-response `LastNotifyStatus` text scrubbed (sipfrag-derived
> only, never from transport 2xx); `Supported: replaces` changed
> from global default to opt-in per participant; `Referred-By`
> Teams DR coverage added; probation reopen rule dropped (refer-event
> subscription has no reopen path per RFC 6665); concurrent-NOTIFY
> race integration test added to exercise M10 under contention;
> SUBSCRIBE-in-Allow omission documented with rationale.
>
> Assess independently:
>
> 1. Is the scope coherent? Anything load-bearing missing for
>    Microsoft Teams DR SBC certification §11.7 blind +
>    consultative transfer scenarios?
> 2. RFC correctness: REFER + Replaces + NOTIFY sipfrag wire
>    shape matches RFCs 3515, 3891, 5589, 6665, 3420?
> 3. The Subscription model: is `Pending → Active → Terminated`
>    the right state machine? Does the choice of activating on
>    2xx-to-REFER vs first NOTIFY have cert audit implications?
> 4. Multi-dialog support (M6): is `Step.DialogName` + fallback
>    to `Active()` the right shape, or should multi-dialog be a
>    first-class scenario primitive with a different mechanism?
> 5. Cleanup gating (M9): is a 2-second wait the right tradeoff?
>    Does this interact poorly with any existing scenario?
> 6. Test design constraints: are we missing race exposure that
>    the cluster-2 rules already documented?
> 7. Open questions section: any answers you can resolve directly
>    against RFC text or sipgo behavior?
> 8. Anything in the cluster-3 plan that contradicts the cluster-2
>    draft v8 plan we'll pick up later? Sequencing or schema
>    conflicts?
