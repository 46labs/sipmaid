# Cluster 2: PRACK + UPDATE + Arbitrary-Method Path

**Date:** 2026-05-23 (updated 2026-05-29 for cluster-3 reconciliation)
**Status:** Implemented in `02b1a60` (v0.1.20). v9: additive merge with cluster 3 capability headers; otherwise unchanged from v8

## Decision Record

<<<<<<< v1
v1 scoped PRACK + UPDATE + arbitrary-method path. Assumed sendRequest
could reuse the in-dialog request builder for PRACK/UPDATE; assumed
SDP body generation already worked across methods; assumed phase
alone could enforce RFC 3311 §5.1 early-dialog gates; assumed all
three target certifications had symmetric PRACK requirements.
||||||| codex review v1
v1 BLOCKER #1: Diago.sendRequest only attaches dialog identifiers
when ds.Established=true; current code captures dialog state only on
2xx-to-INVITE. PRACK/UPDATE in early-dialog need state captured from
PROVISIONAL responses (RFC 3261 §12.2 — early dialog identifiers
form on the first 1xx with tags).
v1 BLOCKER #2: PhaseRinging on UAS means "INVITE received, awaiting
answer" — BEFORE first 1xx sent. Phase alone can't gate "UPDATE
only after first 1xx" (RFC 3311 §5.1). Need explicit
firstProvisional state.
v1 BLOCKER #3: SDP body generation hardcoded for INVITE/200; PRACK,
reliable 18x, and UPDATE can all carry SDP. Need generic SDP body
application.
v1 HIGH #4: New events have no observable storage. State.PhaseHistory
only records phases; PRACK doesn't change phase. Need event log.
v1 HIGH #5: Allow/Supported only added to outbound UPDATE in v1.
Teams + Zoom both expect these on initial INVITE and 200 OK.
v1 MEDIUM #6: Webex Local Gateway recommends rel1xx disable — PRACK
is NOT a Webex requirement. v1 conflated all three certs.
v1 LOC estimate was 400; realistic ~800.
=======
v2 split into Phase A (foundation) + Phase B (PRACK/UPDATE) +
Phase C (tests).
||||||| codex review v2
v2 BLOCKER: methodCarriesSDP is too narrow. Reliable 18x can
carry an OFFER if INVITE was offerless; PRACK can carry offer
or answer; UPDATE legality depends on outstanding offer state.
Right model is offer/answer state machine, not static table.
v2 HIGH: Phase A not self-contained — F4 depends on Participant
fields introduced in Phase B. F2 firstProvisional bit needs the
hooks that set it to also be in Phase A.
v2 MEDIUM: Teams=Reliable100rel:true not as well grounded in
public docs as Zoom/Webex. Should be flagged as empirical.
v2 MEDIUM: Webex profile should suppress both advertisement AND
reliable-1xx initiation, not just send.
v2 LOW: AdvertiseMethods default should be implemented-only.
=======
v3 replaces methodCarriesSDP with an offer/answer state machine
driven by SDPRole(req, outstandingOffer, dialogState) → {offer,
answer, none, invalid}. Moves all Participant schema additions
into Phase A. firstProvisional hooks explicitly scoped in F2.
Webex profile suppresses Supported: 100rel advertisement. Teams
default flagged as empirical with override path. AdvertiseMethods
default tied to actually-implemented end-to-end methods at each
cluster boundary.
||||||| codex review v3
v3 BLOCKER: plan internally split — Phase A summary names
SDPRoleFor but Wire-Construction + Implementation Order still
described methodCarriesSDP. Worse, SDPRoleFor(method, status,
offerState) lacks message direction: INVITE 200, reliable 18x,
PRACK 200, UPDATE 200 all have different roles on send vs
receive and the table can't distinguish them.
v3 HIGH: Implementation Order still landed F0 schema in Phase B
while Phase A F4 already depended on those fields — same
dependency leak v2 raised, just moved lower.
v3 also recommended: OfferState belongs in pkg/dialog (not
pkg/endpoint) since it's dialog state; keep SDP role separate
from transaction legality (no-body UPDATE may be legal even
when SDPRoleFor returns None — that is not Invalid).
=======
v4 unifies the SDP text: Wire-Construction + Implementation
Order both reference the SDPRoleFor state machine; the old
methodCarriesSDP F3 subsection is collapsed to a back-reference.
SDPRoleFor gains a Direction parameter (Outbound/Inbound) so
send-side vs receive-side resolves unambiguously; the decision
table is rewritten as direction-by-offer-state cells. OfferState
moves to pkg/dialog (exported enum + constants) — endpoint
imports dialog, no cycle. Role vs legality separated explicitly:
SDPRoleInvalid means "SDP attempt here is illegal," not "the
message is illegal." Implementation Order rebuilt so F0 schema
lands first in Phase A, dependencies satisfied before F4/F5.
||||||| codex review v4
v4 BLOCKER: decision table still symmetric where it must be
asymmetric. INVITE 200 / Reliable 18x in offer=Remote should
have out=Answer (UAS answers received offer) not None/None.
ACK in offer=Local should have in=Answer (delayed-offer 200
recv). PRACK 200 in offer=Local should have in=Answer (we
offered in PRACK); in offer=Remote should have out=Answer.
v4 HIGH: test-design constraint is response-centric; race in
matchMsg covers SDP-bearing REQUESTS too (inbound UPDATE-with-
SDP, inbound PRACK-with-SDP). Rule must broaden.
v4 also confirmed: Implementation Order dependency leak closed.
=======
v5 rewrites the SDPRoleFor decision table with direction-by-
offer-state cells. Most rows are now asymmetric: outbound
Answer happens when WE owe the answer (offer=Remote); inbound
Answer happens when PEER owes us (offer=Local). N/A cells
flag "this combination cannot legitimately occur" and are
treated as None. Adds the asymmetry rationale paragraph.
Test design rule broadened: any inbound SDP-bearing message —
request OR response — must use WaitForPhase/EventHistory
instead of Expect under -race. Safe-Expect list narrowed to
messages with NO SDP body at all.
||||||| codex review v5
v5 MEDIUM: N/A as "cannot legitimately occur" but treated as
None silently accepts impossible SDP-bearing combinations.
Inbound None means "ignore body," so a peer that sends SDP in
an N/A state is silently absorbed instead of flagged.
=======
v6 collapses N/A into Invalid. Invalid already had the
semantics "SDP attempt here is illegal." Runner enforcement
made explicit for BOTH directions: outbound Invalid → step
fails before send; inbound Invalid → step fails as protocol
violation. Bodyless inbound Invalid (peer misbehavior we can
only observe) surfaces as a warning event in EventHistory.
||||||| codex review v6
v6 HIGH: Wire-Construction "ignore body if None or Invalid"
contradicts the v6 runner rule. Implementer could silently
absorb the exact SDP-bearing cases v5 flagged.
v6 MEDIUM: Bodyless-Invalid warning event unnamed; exact-name
@assert.events.contains needs a concrete event name.
=======
v7 rewrites matchMsg / fireOnReceived handling to match the
v6 runner rule (Invalid + body → no apply + EventSdpRoleViolation
+ scenario fail; Invalid + no body → EventSdpRoleWarning). Adds
EventSdpRoleViolation and EventSdpRoleWarning to the FSM Impact
event list with their string forms. Cross-reference inbound-
Invalid paragraph uses the named events.
||||||| codex review v7
v7 HIGH: outbound Invalid + no body internally contradictory.
Role-vs-legality section says bodyless send is legal in Invalid;
new Wire-Construction text says outbound Invalid + no body also
errors. Whether bodyless UPDATE/PRACK in Invalid state is legal
runner behavior is load-bearing for cluster 2.
=======
v8 resolves the contradiction by scoping SDPRoleFor to SDP-role
ONLY: bodyless messages are always wire-legal (subject to other
gates outside SDPRoleFor — RFC 3311 §5.1, firstProvisional,
dialog state). Runner enforcement table updated:
- Outbound Invalid + body → step fails (illegal SDP attempt).
- Outbound Invalid + no body → send normally.
- Inbound Invalid + body → EventSdpRoleViolation + step fails.
- Inbound Invalid + no body → process normally; bodyless
  anomalies (peer sending UPDATE while offer outstanding etc.)
  are handled by other gates, not by SDP-role enforcement.
EventSdpRoleWarning dropped from the event list.
||||||| 2026-05-29 cluster-3 reconciliation
Cluster 3 (REFER + NOTIFY + REPLACES) shipped ahead of cluster 2
per the 2026-05-29 reorder. Cluster 3 added Participant.AdvertiseMethods
with default `[INVITE, ACK, BYE, CANCEL, OPTIONS, REFER, NOTIFY]`
and Participant.SupportedOptionTags (empty default; opt-in
"replaces" for transfer scenarios). Cluster 2's v8 plan would
overwrite the AdvertiseMethods default with the PRACK/UPDATE
list — that would regress REFER/NOTIFY advertisement on every
participant.
=======
v9 makes cluster 2's F4 capability-header default ADDITIVE with
respect to cluster 3:
- Post-cluster-2 `AdvertiseMethods` default extends to
  `[INVITE, ACK, BYE, CANCEL, OPTIONS, REFER, NOTIFY, PRACK, UPDATE]`
  (cluster 3's REFER + NOTIFY preserved; PRACK + UPDATE appended).
- `SupportedOptionTags` (cluster 3 schema, empty default for
  cluster-3-only scenarios) gains `100rel` only on participants
  with `Reliable100rel=true`, layered on top of any existing
  cluster-3 tags (notably "replaces" on transfer participants).
No other v8 mechanics change. Cluster 2 still ships per its v8
design; this v9 update is exclusively about capability-header
merge semantics with the now-shipped cluster 3.
>>>>>>> v9
**Parent:** `docs/plans/2026-05-22-v2-roadmap.md` (cluster 2)

## Goal

Add the SIP signaling primitives the MS Teams / Webex / Zoom Phone
certification flows actually use and clean up the executor so future
methods land without per-method ceremony:

- **PRACK + 100rel** (RFC 3262) — reliable provisional responses,
  required by some carriers for early-media confirmation.
- **UPDATE** (RFC 3311) — in-dialog SDP refresh without re-INVITE,
  including the early-dialog case (pre-2xx).
- **Arbitrary-method execution path** — generic per-method
  wire-construction + dispatch so REFER (cluster 3) and any future
  method don't need fresh hardcoded branches.

## Current State Inventory

What sipmaid has today:

- `Diago.sendRequest` builds requests by `sip.RequestMethod(step.Method)`
  — already generic, accepts any method string.
- `Diago.matchMsg` matches incoming requests by method equality
  — already generic for the receive side.
- sipgo server handlers registered: INVITE, ACK, BYE, CANCEL,
  OPTIONS, REGISTER, INFO, MESSAGE, NOTIFY, REFER, SUBSCRIBE,
  UPDATE. Each routes through `blockingHandler`.
- **MISSING:** PRACK handler registration (no `d.server.OnPrack`).
- **MISSING:** 100rel negotiation — no `Supported: 100rel`,
  `Require: 100rel`, `RSeq:` on reliable provisional, `RAck:` on
  PRACK.
- **MISSING:** UPDATE-specific dialog semantics. Today UPDATE
  routes through the generic blockingHandler but the FSM has no
  events for it; an UPDATE in early-dialog phase would not advance
  the FSM or trigger SDP renegotiation.
- **MISSING:** Per-method hooks for FSM transitions on
  PRACK/UPDATE send & receive.

## Scope of Cluster 2

Foundation work (pre-PRACK/UPDATE) — Phase A is self-contained;
all Participant + State schema additions land here so F4 has
the fields it needs:

- **F1. Early-dialog state capture** — Diago captures To-tag,
  remote target, and Record-Route from any provisional carrying
  tags (RFC 3261 §12.2). Sets `dialog.State.earlyDialog = true`.
  Hooks: extend `captureDialogState` callers in
  `sendRequest`/`fireOnReceived` to fire on 1xx-with-tag too.
- **F2. firstProvisional bit on dialog.State** — explicit flag
  set by the FSM when the first 1xx is observed/sent. Hooks
  scoped INTO Phase A: in `sendResponse` for outbound 1xx; in
  `fireOnReceived` for inbound 1xx. Without these hook updates,
  the field alone does nothing (codex v2 HIGH).
- **F3. Offer/answer state machine** — `pkg/endpoint/diago_sdp.go`
  with `SDPRoleFor(dir Direction, method, statusCode, OfferState) → SDPRole`
  (direction is `DirectionOutbound`/`DirectionInbound` so 200/18x
  send vs receive resolve unambiguously per codex v3 BLOCKER).
  `OfferState` enum + dialog field live in `pkg/dialog` (codex
  v3: belongs with dialog state, avoids import cycle). SDP role
  is independent of transaction legality — a no-body UPDATE in
  OfferLocal state is legal SIP; `SDPRoleInvalid` only forbids
  attaching SDP. See full design in the Wire-Construction
  section. Replaces hardcoded INVITE/200 SDP attach.
- **F4. Capability headers** — `Allow:` and `Supported: 100rel`
  on outbound INVITE + 200 OK. Driven by Participant fields
  (added in F0 below). Default `AdvertiseMethods` reflects
  ONLY end-to-end-implemented methods at each cluster
  boundary (codex v2 LOW). **ADDITIVE merge with cluster 3
  (2026-05-29):** cluster 3 ships first and defaults
  `AdvertiseMethods` to `[INVITE, ACK, BYE, CANCEL, OPTIONS,
  REFER, NOTIFY]`. Cluster 2 must EXTEND this list with
  PRACK + UPDATE, NOT overwrite it. Post-cluster-2 default:
  `[INVITE, ACK, BYE, CANCEL, OPTIONS, REFER, NOTIFY, PRACK,
  UPDATE]`. Likewise `SupportedOptionTags` (introduced by
  cluster 3 for `replaces`) extends additively with
  `100rel` on participants opting into reliable provisional
  responses.
- **F5. Event log on dialog.State** — append-only `[]Event`
  bounded to `EventLogCap = 256` (drop-oldest on overflow).
  Surfaces via `State.EventHistory()` under phaseMu. Used by
  the new `@assert.events.contains <name>` annotation.
- **F0. Participant + Step schema additions** — moved INTO
  Phase A (codex v2 HIGH) so F4 has what it needs:
  `Step.Reliable`, `Participant.Reliable100rel`,
  `Participant.AdvertiseMethods`, `Participant.CarrierProfile`.

Main work:
- **M1. 100rel** — Supported/Require option tag, RSeq on outbound
  reliable 1xx, RAck on outbound PRACK, validation of inbound
  RAck against outstanding RSeq.
- **M2. PRACK** — send + receive paths through the executor.
  `OnPrack` handler registered. FSM events fired on the
  originDialog (using the Round 8 capture pattern).
- **M3. UPDATE** — send + receive in early-dialog (gated on
  firstProvisional) AND established states. SDP renegotiation
  via the generic body application from F3.
- **M4. Scenario language** — `@reliable` (mark a 1xx as reliable),
  `@support 100rel` (participant-scope). Existing `@cseq` /
  arbitrary-method support already covers PRACK/UPDATE as
  step methods.
- **M5. Carrier profile awareness** — `Participant.CarrierProfile`
  string with values `"teams" | "zoom" | "webex" | ""`. Sets
  sensible defaults (Webex: Reliable100rel=false; Teams/Zoom:
  Reliable100rel=true). Authors can still override per-step.

Out (deferred):
- 200rel retransmission policy — sipgo handles the timer; we
  expose events only.
- Session timers (RFC 4028) — postponed per roadmap.
- REFER + REPLACES — cluster 3.
- Mandatory `Require: 100rel` mode (UAS forces all 1xx
  reliable) — opt-in only in v2.
- Authentication challenges on PRACK/UPDATE — auth postponed
  per roadmap.

## RFC Reference Map

| Feature | RFC | Key sections |
|---|---|---|
| PRACK | RFC 3262 | §3 (UAS), §4 (UAC), §7.1 (RSeq), §7.2 (RAck) |
| UPDATE | RFC 3311 | §5 (sending UPDATE), §5.1 (early-dialog), §5.2 (established dialog) |
| Allow header | RFC 3261 §20.5 | Methods this UA accepts |
| Supported/Require | RFC 3261 §20.37/§20.32 | Negotiation of option tags |

## FSM Impact

New events on `pkg/dialog/State`:

```go
// PRACK (RFC 3262) — UAC ACKs a reliable 1xx via PRACK.
EventReliableProvisional Event = "reliable_provisional" // RSeq observed on 1xx, queued PRACK
EventPrackSent           Event = "prack_sent"           // UAC sent PRACK
EventPrackReceived       Event = "prack_received"       // UAS got PRACK
EventPrackAcked          Event = "prack_acked"          // 200 OK to PRACK

// UPDATE (RFC 3311) — in-dialog refresh.
EventUpdateSent     Event = "update_sent"
EventUpdateReceived Event = "update_received"
EventUpdateAccepted Event = "update_accepted"  // 2xx to UPDATE
EventUpdateRejected Event = "update_rejected"  // 4xx-6xx to UPDATE

// SDP role enforcement (peer-misbehavior observability).
EventSdpRoleViolation Event = "sdp_role_violation" // inbound Invalid + body — scenario fails
```

**Phase choice for UPDATE:**
- Add no new phases. UPDATE in early-dialog keeps the dialog in
  whatever provisional phase it was in
  (Trying/Ringing/Early/Dialing).
- UPDATE in PhaseAnswered/PhaseHeld transitions through
  PhaseUpdating (reuse re-INVITE machinery + updatingDirection
  glare-gate from cluster 1).

**Early-dialog enforcement (codex v1 BLOCKER #2):** add a
`firstProvisional bool` field on `dialog.State` set by the FSM:
- UAS side: set to true when sending the first 1xx (any 1xx).
- UAC side: set to true when receiving the first 1xx.

Gate UPDATE acceptance/sending on `firstProvisional == true ||
phase >= PhaseAnswered`. Without firstProvisional, an UPDATE
attempt in PhaseInit/PhaseDialing/PhaseRinging (UAS, pre-1xx)
returns a 481 / scenario error.

**PRACK is observability-only (no phase change).** The new
event log (F5) is where PRACK/UPDATE lifecycle moments live.
Scenarios assert on the event log via a new
`@assert.events.contains <event-name>` annotation.

## Wire-Construction Impact

**Early-dialog state capture (F1).** Today `captureDialogState` is
called on the 2xx-to-INVITE path in `sendRequest` /
`fireOnReceived`. Cluster 2 extends this to capture from ANY
response carrying tags + Record-Route:
- UAC observes 1xx with To-tag set → capture RemoteTag,
  RemoteURI (from Contact), RouteSet (from Record-Route).
- Subsequent in-dialog requests (PRACK, UPDATE) build their
  Route header and R-URI from this captured state.
- The dialog stays `Established = false` until 2xx + ACK; the
  early-dialog capture is a separate `earlyDialog = true` bit
  so callers can distinguish.

**Generic SDP body application (F3) — superseded by the
offer/answer state machine below.** See the next subsection.

**Offer/answer state machine (F3).** SDP role is not a static
per-method property. The same (method, statusCode) pair carries
an offer or an answer depending on (a) message direction (send
vs receive) AND (b) whether an offer is currently outstanding
on the dialog.

```go
// SDPRole is the offer/answer role of an SDP body in flight.
type SDPRole int
const (
    SDPRoleNone    SDPRole = iota // no body required or expected
    SDPRoleOffer                  // body is a fresh offer
    SDPRoleAnswer                 // body answers the outstanding offer
    SDPRoleInvalid                // SDP attempt here is illegal
)

// Direction is the message direction relative to this endpoint.
type Direction int
const (
    DirectionOutbound Direction = iota // we are sending it
    DirectionInbound                    // we are receiving it
)

// OfferState tracks the outstanding offer (if any). Defined in
// pkg/dialog (it is dialog state, not endpoint policy). Updated
// by sendRequest / sendResponse / matchMsg as messages flow.
type OfferState int
const (
    OfferNone   OfferState = iota // nothing outstanding
    OfferLocal                    // we offered; awaiting peer answer
    OfferRemote                   // peer offered; we owe an answer
)

// SDPRoleFor decides the SDP role for a message based on
// direction, method, response status (0 for requests), and the
// current offer state on the dialog. Pure function; lives in
// pkg/endpoint/diago_sdp.go.
func SDPRoleFor(dir Direction, method string, statusCode int, offer OfferState) SDPRole
```

**Decision table.** Rows are wire shape; cells are role per
(direction, offer state). `out/in` is `outbound / inbound` —
direction matters because most rows are asymmetric.

| Wire shape | offer=None (out / in) | offer=Local (out / in) | offer=Remote (out / in) |
|---|---|---|---|
| INVITE request | Offer / Offer | Invalid / Invalid | Invalid / Invalid |
| INVITE 200 | Offer / Offer (delayed-offer 200) | Invalid / Answer | Answer / Invalid |
| Reliable 18x | Offer / Offer (delayed-offer 18x) | Invalid / Answer | Answer / Invalid |
| ACK to 2xx-INVITE | None / None | None / Answer (UAS recv delayed-offer 200 ack) | Answer (UAC ack of delayed-offer 200) / None |
| PRACK request | Offer / Offer (rare; PRACK opens own o/a) | None / Answer (PRACK answers our 18x-offer) | Answer (PRACK answers peer 18x-offer) / None |
| PRACK 200 | None / None | None / Answer (we offered in PRACK, peer answers) | Answer (peer offered in PRACK, we answer) / None |
| UPDATE request | Offer / Offer | Invalid / Invalid | Invalid / Invalid |
| UPDATE 200 | None / None | None / Answer (we offered in UPDATE, peer answers) | Answer (peer offered in UPDATE, we answer) / None |
| BYE / CANCEL / OPTIONS / other | None / None | None / None | None / None |

**Invalid is load-bearing.** Combinations that cannot legitimately
occur in a well-behaved peer (e.g. inbound INVITE 200 in
offer=Remote — there is no INVITE outstanding for us to receive a
200 on) are explicitly `Invalid`, NOT `None`. The runner enforces:
- **Outbound Invalid + body:** caller asked to attach SDP in a
  state that forbids it. Step fails with an error before any wire
  write. (No event fires; the message never left.)
- **Outbound Invalid + no body:** the SDP-role table doesn't
  apply — the message itself is wire-legal subject to other
  gates (RFC 3311 §5.1 firstProvisional, dialog state, etc.).
  Send normally; SDPRoleFor returns Invalid but the runner
  ignores it for bodyless sends.
- **Inbound Invalid + body:** peer sent SDP in a state that
  forbids it. Body is NOT applied to the media session.
  `EventSdpRoleViolation` fires on the dialog; the current
  scenario step fails with an error naming the (direction,
  method, status, OfferState) combination. Assertable via
  `@assert.events.contains sdp_role_violation`.
- **Inbound Invalid + no body:** the bodyless message is
  wire-legal even though the SDP-role table forbids a body here.
  Process normally. RFC 3311 §5.1 / dialog-state gates are
  enforced elsewhere; they are NOT SDP-role enforcement and live
  outside SDPRoleFor.

**Why most rows are asymmetric.** The offer state is observed
from THIS endpoint's perspective: `offer=Local` means "we have an
outstanding offer," and `offer=Remote` means "peer has an
outstanding offer we owe." A response or follow-up message that
answers an offer therefore goes outbound when WE owe the answer
(offer=Remote) and arrives inbound when THE PEER owes us an answer
(offer=Local). The mirror is rarely valid: if we have offer=Local,
we don't typically send the answer to it — the peer does.

**Role vs legality are separate.** `SDPRoleInvalid` means
"attaching an SDP body to this message is forbidden by RFC
offer/answer rules." It does NOT mean the message itself is
illegal. A no-body UPDATE while `OfferLocal` is still a legal
SIP request — it just cannot carry SDP. The runner enforces:
- Step has SDP, role is Invalid → fail the step.
- Step has no SDP, role is None or Invalid → send bodyless.
- Step has SDP, role is Offer or Answer → attach + transition.

**OfferState transitions** (under `phaseMu`, on send-success
or receive-accept):
- Outbound Offer or inbound Offer → `OfferLocal` / `OfferRemote`.
- Outbound Answer or inbound Answer → `OfferNone`.
- 4xx–6xx final on a transaction that carried an offer
  restores the pre-transaction OfferState (offer was rejected).

**Where SDPRoleFor is called.** SDPRoleFor describes the role of
an SDP body in this (direction, method, status, OfferState) cell.
Bodyless messages are always wire-legal subject to other gates
(RFC 3311 §5.1 firstProvisional, dialog state, etc.); SDPRoleFor
does NOT gate the message itself.

- `sendRequest` / `sendResponse`: compute role with
  `dir=DirectionOutbound`.
  - **Step has SDP, role is Offer/Answer:** attach body,
    transition OfferState on send success.
  - **Step has SDP, role is None:** log warning (caller provided
    an irrelevant body), send without body.
  - **Step has SDP, role is Invalid:** return error before wire
    write; the SDP attempt is illegal in this state.
  - **Step has no SDP, any role:** send bodyless. Invalid here is
    NOT an error — it only forbids the SDP attempt, not the
    message itself.
- `matchMsg` / `fireOnReceived`: compute role with
  `dir=DirectionInbound`.
  - **Offer/Answer + body:** consume body, transition OfferState.
  - **None + body:** log + ignore body (lenient: peer added an
    irrelevant SDP body; not load-bearing).
  - **None + no body:** normal path, no action.
  - **Invalid + body:** protocol violation. Do NOT apply body to
    media session. Fire `EventSdpRoleViolation`; current scenario
    step fails with an error naming the (direction, method,
    status, OfferState) cell.
  - **Invalid + no body:** the bodyless message itself is wire-legal
    even though the role table forbids a body here. Process the
    message normally (BYE/CANCEL/dialog state updates still
    apply). No event fires (no anomaly to report).

The function is unit-tested as a pure decision table in
`pkg/endpoint/diago_sdp_test.go`.

**Capability headers (F4).** Outbound INVITE and 200-OK-to-INVITE
add:
- `Allow: INVITE, ACK, BYE, CANCEL, OPTIONS, PRACK, UPDATE`
  (configurable via Participant.AdvertiseMethods; defaults to
  this list)
- `Supported: 100rel` when `Participant.Reliable100rel == true`

For 18x responses sent reliably, the headers are also added.

**Outbound 100rel:**
- INVITE includes `Supported: 100rel` header automatically when
  the new `Participant.Reliable100rel = true` is set.
- UAS path: when sending a 1xx that should be reliable (180/183
  with media), the runner needs scenario-level control. Add
  `@reliable` annotation on the response step. On reliable 1xx
  the sender:
  - increments a per-dialog RSeq counter (initialized to a
    random 31-bit value per RFC 3262 §7.1)
  - adds `RSeq: <value>` header
  - adds `Require: 100rel` header

**Inbound PRACK handling:**
- `d.server.OnPrack(blockingHandler)` registered alongside the
  others. Parses RAck. Fires `EventPrackReceived` on the
  originating dialog (use the same captured-dialog routing as
  ACK from Round 8).
- The UAS code should also validate that the RAck matches the
  RSeq of an outstanding reliable 1xx; mismatch → 481 per RFC
  3262 §3.

**Outbound PRACK:**
- When UAC receives a reliable 1xx (Require: 100rel and RSeq
  present), the runner fires `EventReliableProvisional`. The
  scenario must include an explicit `PRACK` step (we do NOT
  auto-send — leaves the test author in control to exercise
  delayed/missing-PRACK scenarios).
- `sendRequest` for method=PRACK adds the `RAck: <rseq> <cseq>
  <method>` header derived from the last received reliable 1xx.

**Outbound UPDATE:**
- `sendRequest` for method=UPDATE: same wire-build path as
  in-dialog request; adds `Allow: ... UPDATE ...` if not already
  there. SDP body optional (offer/answer or no-body).

**Inbound UPDATE:**
- Routes through `blockingHandler` like UPDATE today. NEW: fires
  `EventUpdateReceived` on the originating dialog. matchMsg
  treats it like any other request.

## Scenario Language Additions

1. **`%% @reliable`** on a 1xx response step — tags the 1xx as
   reliable. Example:

   ```
   UAS->>UAC: 180 Ringing
   %% @reliable
   UAC->>UAS: PRACK
   UAS->>UAC: 200 OK
   %% @cseq PRACK
   ```

2. **`%% @support 100rel`** at participant scope — sets
   `Participant.Reliable100rel = true`. Default false for Webex
   profile, true for Teams/Zoom.

3. **`%% @profile teams|zoom|webex`** at participant scope —
   carrier-aware defaults (codex MEDIUM #6 carve-out). Sets
   Reliable100rel and AdvertiseMethods to match cert
   expectations.

4. **`%% @assert.events.contains <event-name>`** — scenario
   asserts that a given non-phase event fired in the dialog's
   event log. e.g.:
   ```
   %% @assert.events.contains prack_received
   ```

`UPDATE` and `PRACK` are just regular methods in the script —
no new syntax needed because the executor handles any method.

## Schema Changes

**`pkg/types/Participant`:**
```go
type Participant struct {
    // ... existing ...

    // Reliable100rel enables the 100rel option tag (RFC 3262):
    // outbound INVITEs carry Supported: 100rel; the UAS may
    // upgrade specific 18x to reliable via @reliable annotations.
    Reliable100rel bool

    // AdvertiseMethods is the value of the Allow header on
    // outbound INVITE / 200 OK. Default if empty:
    // [INVITE, ACK, BYE, CANCEL, OPTIONS, PRACK, UPDATE].
    AdvertiseMethods []string

    // CarrierProfile applies carrier-aware defaults to other
    // Participant fields when set. Valid values:
    //   "zoom"   → Reliable100rel=true, advertises Supported: 100rel.
    //              Zoom BYOC/BYOP docs explicitly require PRACK +
    //              100rel for early-media confirmation.
    //   "webex"  → Reliable100rel=false, does NOT advertise
    //              Supported: 100rel. Cisco Webex Local Gateway
    //              guidance says "rel1xx disable" — we suppress both
    //              advertisement and send-side reliable 1xx
    //              initiation, matching the documented trunk policy.
    //              (codex v2 MEDIUM Webex carve-out)
    //   "teams"  → Reliable100rel=true (empirical from cert traces,
    //              not a publicly documented Microsoft requirement;
    //              override via Reliable100rel=false if your trunk
    //              configuration differs).
    //   "generic" or "" → no carrier defaults; all fields use
    //                      their normal zero values.
    CarrierProfile string
}
```

**`pkg/types/Step`:**
```go
type Step struct {
    // ... existing ...

    // Reliable marks a 1xx response step as reliable (RFC 3262).
    // The sender adds RSeq and Require: 100rel; the receiver
    // queues a PRACK confirmation.
    Reliable bool
}
```

**`pkg/dialog/State`:**
```go
type State struct {
    // ... existing ...

    // firstProvisional is set true when the FSM observes/sends
    // the first 1xx response. Used to enforce RFC 3311 §5.1
    // UPDATE-after-first-1xx rule.
    firstProvisional bool

    // earlyDialog is true after early-dialog identifiers are
    // captured from a tagged provisional, even before 2xx + ACK
    // establishes the dialog. PRACK/UPDATE in early-dialog use
    // the captured To-tag / RouteSet / RemoteURI.
    earlyDialog bool

    // offer tracks the outstanding SDP offer/answer state on
    // this dialog. Updated by sendRequest/sendResponse/
    // matchMsg via SDPRoleFor.
    offer OfferState

    // RSeq counters for 100rel (RFC 3262 §7.1). Per-direction
    // monotonic 31-bit. UAS uses outboundRSeq when sending a
    // reliable 1xx; UAC tracks lastReceivedRSeq to validate
    // ordering and to fill the RAck on PRACK.
    outboundRSeq      uint32
    lastReceivedRSeq  uint32
    // lastReceivedRSeqCSeq + lastReceivedRSeqMethod are the
    // CSeq number + method of the request the last reliable 1xx
    // was responding to — needed for the RAck header per RFC
    // 3262 §7.2 (RAck format: rseq cseq method).
    lastReceivedRSeqCSeq   uint32
    lastReceivedRSeqMethod string

    // eventHistory records every Transition + every non-phase
    // event (PRACK/UPDATE lifecycle). Append-only with
    // drop-oldest at EventLogCap. Surfaces via EventHistory()
    // under phaseMu.
    eventHistory []Event
}
```

All new fields guarded by the existing `phaseMu`.
EventLogCap as a package const (default 256). `OfferState`
type (exported) and constants `OfferNone | OfferLocal |
OfferRemote` are defined in `pkg/dialog` alongside the
`State` field that holds them — codex v3 confirmed this is
the right ownership (dialog state, not endpoint policy) and
avoids an import cycle from `pkg/endpoint` importing
`pkg/dialog`. `pkg/endpoint/diago_sdp.go` consumes the
exported enum.

## Implementation Order

**Phase A — Foundation (F0–F5):** every dependency F4/F5 needs
must land here. Codex v3 HIGH: schema cannot be deferred into
Phase B when Phase A items consume it.

1. **F0 schema (production + parser).** `Step.Reliable`,
   `Participant.Reliable100rel`, `Participant.AdvertiseMethods`,
   `Participant.CarrierProfile`. Parser additions for
   `@reliable`, `@support 100rel`, `@profile`,
   `@assert.events.contains`. (Lands first so F4 + F5 can
   consume the fields.)
2. **F1 dialog schema.** `firstProvisional`, `earlyDialog`,
   `offer OfferState`, RSeq fields, `eventHistory` +
   `EventLogCap`. `OfferState` enum exported from `pkg/dialog`.
3. **F5 event log accessor.** `EventHistory()`; `Transition`
   appends to log; non-phase events append too.
4. **F1/F2 hooks.** Early-dialog state capture extension in
   `captureDialogState` callers (`sendRequest`/`fireOnReceived`)
   for 1xx-with-tag; `firstProvisional` set on first-1xx
   send/receive. These are the hook updates that make the
   state fields actually mean something (codex v2 HIGH).
5. **F3 offer/answer state machine.** `pkg/endpoint/diago_sdp.go`
   with `SDPRoleFor(dir, method, statusCode, OfferState)` and
   the SDP-attach/extract helpers refactored to consult it on
   send and receive paths. Unit-tested as a pure table.
6. **F4 capability headers.** `Allow:` + `Supported: 100rel`
   on outbound INVITE + 200 OK; driven by Participant fields
   landed in step 1. Carrier-profile defaults applied at
   participant-construction time.

**Phase B — Main work (M1–M3):**
7. Diago.Start: register OnPrack handler.
8. Diago.sendRequest: PRACK builds RAck from State; UPDATE in
   early-dialog uses earlyDialog flag.
9. Diago.sendResponse: reliable 18x adds RSeq + Require; gates on
   Reliable100rel.
10. Diago.matchMsg / fireOnReceived: inbound reliable 1xx fires
    EventReliableProvisional + captures RSeq; PRACK fires
    EventPrackReceived; UPDATE fires EventUpdateReceived.
11. FSM events for PRACK + UPDATE wired in sendRequest /
    sendResponse / matchMsg.
12. Assertion evaluator: @assert.events.contains reads EventHistory.

**Phase C — Tests + verification:**
13. Parser tests: each new annotation.
14. Dialog tests: new transitions, EventHistory, firstProvisional,
    SDPRoleFor table (pure function).
15. Integration tests: full 100rel handshake, early-dialog UPDATE,
    established UPDATE, glare UPDATE/re-INVITE, Webex profile
    (Reliable100rel=false), missing-PRACK timeout case.
16. Verification gate + codex review.

Estimated diff: ~800 LOC production + ~800 LOC tests across
8-12 files.

## Test Design Constraints

Upstream diago has a documented race in
`matchMsg → RemoteSDP → SetRemoteAddr` against concurrent reads of
`Raddr`/`rtcpRaddr` (RTCP monitor, log helpers). The local fork
(`fix/mediasession-runtime-sync`) closes it but **will not be merged
upstream** — cluster 2 must NOT depend on the patch. Tests run
against stock diago under `-race`.

Cluster 1 worked around the race for re-INVITE by polling phase
instead of `Expect`-ing the message that triggers renegotiation.
Cluster 2 has the same exposure on every SDP-bearing message that
flows through `matchMsg` — **both requests AND responses**:
- **UPDATE request with SDP** (inbound) — UAS receives, matchMsg
  parses, RemoteSDP → SetRemoteAddr.
- **UPDATE 200 with SDP** (inbound) — UAC receives the answer.
- **Reliable 18x with SDP** (inbound) — UAC delayed-offer 18x
  receive triggers SetRemoteAddr.
- **PRACK request with SDP** (inbound, rare) — same path.
- **PRACK 200 with SDP** (inbound, rare).
- **INVITE 200 with SDP** (inbound) — already covered by cluster 1.
- **ACK with SDP** (inbound, delayed-offer 2xx) — same path.

**Rule for cluster 2 integration tests:** any inbound SDP-bearing
message — request OR response — must NOT be the subject of an
`Expect` call while running under `-race`. The assertion side
instead uses `WaitForPhase(ctx, want)` or
`@assert.events.contains <name>` (F5 EventHistory). The
phase/event transitions are sequenced through `phaseMu` and stay
race-clean; the matchMsg → RemoteSDP path inside diago is what
races.

`Expect` remains safe for messages that carry **no SDP body at all**:
PRACK without body, UPDATE 200 with no media change, BYE / BYE 200,
CANCEL / CANCEL 200, OPTIONS, non-reliable 18x without SDP, etc.
Whether the SDP is offer or answer is irrelevant — RemoteSDP runs
on any inbound c=-carrying message.

This constraint applies to TEST construction only. Production
runner / endpoint code is unconstrained — `Expect` works fine in
production paths because they are not what observes the race.

## Edge Cases

| Case | Handling |
|---|---|
| UAC sends INVITE without `Supported: 100rel`; UAS tries to send reliable 1xx | UAS should NOT send reliable; degrade to non-reliable 1xx. Test scenario can force this and assert. |
| UAC sends PRACK with wrong RAck | UAS sends 481. The runner should mark this as a test failure unless the scenario explicitly expects it. |
| UAS sends multiple reliable 1xx (180 then 183, both reliable) | Each needs its own RSeq. UAC must PRACK each in order. Tested via scenario shape. |
| UPDATE arrives in PhaseInit (before INVITE accepted) | Invalid per RFC 3311 §5.1 — UPDATE only allowed after first 1xx response. UAS sends 481. |
| Crossing UPDATE / re-INVITE | RFC 3311 §5.2 glare handling — same 491 logic as re-INVITE glare; reuse updatingDirection field. |
| UPDATE with no SDP body | Allowed (refreshes dialog state without media renegotiation). Treated as a no-op for media; FSM still fires Update events. |
| PRACK during early-dialog UPDATE | Both can coexist; PRACK acknowledges the 1xx that came before the UPDATE. Tested separately. |

## What This Plan Explicitly Does NOT Do

- Session timers (RFC 4028) — postponed per roadmap.
- 100rel retransmission policy (the sipgo transaction layer handles
  this — we just fire the FSM events when the framework retransmits).
- REFER/REPLACES — cluster 3.
- SUBSCRIBE/NOTIFY — postponed per roadmap.
- Mandatory `Require: 100rel` mode where the UAS forces all 1xx
  reliable — deferred; current scope is opt-in per-step.
- Authentication challenges on PRACK/UPDATE — auth is postponed
  per roadmap.

## Open Questions

1. **EventLogCap default.** v3 picks 256. Reasonable bound?

2. **AdvertiseMethods default policy.** v3 ties this to
   actually-implemented methods at each cluster boundary
   (codex v2 LOW). Cluster 2 implements PRACK + UPDATE, so the
   default after this cluster is `[INVITE, ACK, BYE, CANCEL,
   OPTIONS, PRACK, UPDATE]`. Confirm this matches the desired
   policy.

3. **`OfferState` type placement.** Resolved in v4: defined in
   pkg/dialog (codex v3 confirmation). pkg/endpoint imports the
   exported enum. No import cycle.

4. **`@assert.events.contains` operator.** Exact-name membership
   per codex v2 LOW. No substring or ordering matchers in v3.

5. **Teams empirical default.** v3 documents Teams=Reliable100rel:
   true as empirical-from-traces (codex v2 MEDIUM). If your
   actual Teams cert traces show no Supported: 100rel, flip the
   default to false before implementation.

---

## Implementation Status (2026-06-02)

### Shipped on `feat/cluster-2-prack-update`

11 commits between `4597369` and `754c315`. Pushed to origin; PR not
yet opened. All four gates clean: `go vet ./...`, `golangci-lint`,
`go test ./... -race`, `go test -tags integration ./... -race`.

| Phase | Commit | Scope |
|---|---|---|
| Foundation | `4597369` | Schema, early-dialog capture, firstProvisional, carrier profiles, additive Allow+Supported |
| F3 SDP FSM | `5398ccc` | `SDPRoleFor` decision table, `OfferState` enum (RFC 3264) |
| Wire path | `77cce1c` | PRACK/UPDATE send + receive, RSeq/RAck/Require:100rel, parser annotations, 4 integration tests |
| BLOCKER 4 | `6f4a08e` | `inDialog = id.Established \|\| ds.IsEarlyDialog()` + replace sleep with Eventually |
| Codex v1 | `242aea1` | UPDATE gate, reliable-1xx negotiation, RAck validation, ExpectedCSeqMethod routing, carrier-profile tri-state |
| Codex v2-v8 | `88e9cbb` | 3 BLOCKERs + 2 HIGHs + 2 MEDIUMs + 1 LOW; transactional `OfferState` snapshot/rollback; `bodyForbidden` detector; race-safe `RemoteSDP` scope; `AutoAttachLocalSDP` decoupled from role table |
| Codex v9 | `741f01e` | 100 Trying + degraded-reliable 1xx must be bodyless (effective-reliable gate) |
| Codex v10 | `f4f77b2` | `effectivelyReliable` gates on `pt.req.Method == INVITE` |
| Docs | `4f73756` | AGENTS.md spec paths refresh |
| Sleep sweep | `0605718` | 17 `time.Sleep` calls replaced with `require.Eventually` / `WaitForPhase` |
| Edge tests | `754c315` | `TestMultipleReliable1xxMonotonicRSeq`, `TestUpdateReInviteGlare`, race-safe inbound-INVITE `RemoteSDP` |

### Codex Review Cycles

Ten codex rounds (v1 in `242aea1`, v2-v10 in subsequent commits). Each
round read the cumulative working tree, identified RFC violations,
and the fix landed BEFORE the next cycle ran. Convergence at v10
(only 1 HIGH, no BLOCKER). Findings table in conversation log; key
takeaways:

- The SDP role state machine has two orthogonal axes — **role-of-body-if-present** (the table) and **whether to auto-attach** (`AutoAttachLocalSDP`). Conflating them was the root cause of three BLOCKERs (v3, v4, v8).
- `inviteOACompleted` flag latches when the early O/A cycle closes; reset at every new INVITE transaction. Drives bodyless-final-200 (RFC 3261 §13.2.1).
- `bodyForbidden(method, status, offer, oaClosed)` distinguishes "no body expected" (None) from "body-present-when-forbidden" (Invalid) — the receiver fires `EventSdpRoleViolation`, the wire-path warn-and-allows for negative-test authoring.
- The diago-media v0.28.0 dep has an internal race in `MonitorBackground` reading `Raddr` concurrently with `SetRemoteAddr`. Race-safe scope is `d.rtpSess == nil` (pre-ACK only) — applied at all three `RemoteSDP` call sites in matchMsg.

### Follow-ups (deferred — acceptable for v0.1.20 ship)

Codex accepted each of these as defer for the Teams / Webex / Zoom
certification target set. They are real gaps with future work
implications but no cert-blocking impact.

1. **ACK-with-answer (delayed-offer 2xx)**. RFC 3261 §13.2.1 supports
   bodyless-INVITE → 2xx-with-offer → ACK-with-answer. None of the
   three cert targets accept delayed-offer INVITEs (Teams Direct
   Routing rejects, Zoom BYOC requires early-offer, Webex Local
   Gateway forces early-offer). When a carrier needs it, the work
   is:
   - `sendRequest`: extend the SDP-attach block to include `ACK` for
     `OfferRemote` outbound (the UAC's answer side).
   - `OnAck` handler (pkg/endpoint/diago.go line ~1014): call
     `applyInboundSDPRole(originDialog, DirectionInbound, "ACK", 0,
     body)` and apply `RemoteSDP` (race-safe — initRTP fires on ACK
     receipt, so the rtpSess gate is fine).
   - `matchMsg` request branch: gate `RemoteSDP` for ACK method
     similarly.
   - Test: `TestDelayedOfferINVITE` exercising the full
     bodyless-INVITE → 200-with-SDP → ACK-with-SDP flow.

2. **`AllowIllegal` scope expansion** (codex v2 LOW). The
   `types.Step.AllowIllegal` field currently affects ONLY the
   outbound UPDATE pre-1xx gate. The field name implies broader
   scope. Options when needed:
   - Rename to `AllowIllegalUpdate` (narrow, accurate name).
   - Extend semantics to cover other gates (PRACK pre-RAck-receipt,
     INVITE pre-init for "re-INVITE before establish" cases, etc.) —
     each new gate adds its own opt-out branch.

3. **Header-aware `bodyForbidden`** (codex v6 LOW). The helper at
   `pkg/endpoint/diago_sdp.go` treats any non-empty body as a
   violation. Strictly per RFC 3261 §13.2.1, only session bodies
   (`Content-Disposition: session`, defaults to `application/sdp`)
   are subject to offer/answer constraints. Other body types
   (sipfrag, isup, multipart with non-session disposition) bypass
   the rule. Work when needed:
   - Parse `Content-Type` + `Content-Disposition` headers from the
     message.
   - `bodyForbidden` returns true only for session-disposition SDP.
   - Tests covering `message/sipfrag` ACK bodies in the
     ACK-with-answer follow-up.

### Where to Pick Up

Branch is shippable. Recommended next steps in order:

1. Open PR via `gh pr create` from `feat/cluster-2-prack-update`.
2. After merge: `git fetch && git tag v0.1.20 && git push --tags`
   (per `feedback_git_discipline`).
3. Update `project_v2_roadmap` memory: cluster 2 done, cluster 5
   (media) next per the v2 roadmap.
4. Pee SBC repo can consume v0.1.20 for cluster-2 cert tests.
5. When a delayed-offer-using carrier surfaces, file the follow-up
   ticket — start from the ACK-with-answer notes above.
