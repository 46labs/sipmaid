# Cluster 1: Dialog FSM Expansion

**Date:** 2026-05-23
**Status:** Implemented in `071fe09` (v0.1.12). v6: adds updatingDirection tracking for glare-safe re-INVITE reject gating
**Parent:** `docs/plans/2026-05-22-v2-roadmap.md` (cluster 1)

## Decision Record

<<<<<<< v1
Initial draft proposed Cancelled→Terminated as transient via
EventCancelAcked from Diago.OnAck; PhaseRinging dual-meaning UAC/UAS
disambiguated by "other state fields"; EventProvisional removed in
favor of FireProvisional bridge.
||||||| codex review v1
v1 BLOCKER: Cancelled→Terminated relies on EventCancelAcked from
OnAck, but non-2xx ACKs are observed via tx.Acks() not OnAck. Also
no timeout edge if 487 ACK never arrives.
v1 HIGH #1: PhaseRinging dual-meaning UAC/UAS — State has no role
field, so phase-only assertions are muddled.
v1 HIGH #2: Re-INVITE receive path half-specified; preUpdatePhase
only set on EventReInviteSent, so reject-revert on UAS-received
re-INVITE has no return path.
v1 HIGH #3: EventProvisional removal breaks direct
State.Transition callers in dialog_test.go.
v1 MEDIUM: Answering insertion breaks existing integration tests
that assert PhaseAnswered immediately post-2xx.
v1 MEDIUM: EventAckSent firing rule too loose.
v1 MEDIUM: Coverage too positive-only.
v1 LOW/NIT: EventTryingSent orphaned; description inconsistency.
=======
v2 — Cancelled is TERMINAL; add Role field to State; preUpdatePhase
on both Sent AND Received re-INVITE; EventProvisional kept.
||||||| codex review v2
v2 HIGH #1: PhaseCancelled is still entered too early. EventCancelled
(UAC sent CANCEL) transitions straight to Cancelled even though a
late 200 OK can establish the dialog (CANCEL/200 race). Terminal
Cancelled is fine only AFTER cancellation actually wins.
v2 HIGH #2: EventAckReceived on UAS OnAck has no originDialog
pointer — reintroduces Round 8's dialogs.Active() race.
v2 MEDIUM: diago_integration_test.go:819 also asserts immediate
PhaseAnswered post-2xx; needs to be in the test-update list.
v2 MEDIUM: Role must participate in phaseMu — otherwise race-prone.
=======
v3 — Adds PhaseCancelling; originDialog capture for UAS ACK
routing; #819 in test list; Role under phaseMu.
||||||| codex review v3
v3 HIGH: UAS re-INVITE acceptance underspecified. Generic
sendResponse 2xx fires EventAnswerSent (Ringing→Answering) and
OnAck fires EventAckReceived (Answering→Answered), but these
events only make sense for the INITIAL INVITE. From Updating (UAS
re-INVITE received), the 2xx/ACK have no FSM transitions defined,
so UAS gets stuck in Updating.
v3 doc: phase count says "14 total" but actual list shows 13.
v3 nit (codex): late provisional while in Cancelling — ignore.
v3 nit (codex): Role exported field is a future-discipline risk
but no present call-site reset.
v3 nit (codex): UAS ACK routing by Call-ID+CSeq is sufficient for
non-forking scope; forking adds To-tag.
=======
v4 — Gate EventAnswerSent/EventAckReceived on initial-INVITE
phase; SDP-driven re-INVITE completion; count corrected.
||||||| codex review v4
v4 HIGH #1: UAS re-INVITE REJECT path (4xx-6xx sent for inbound
re-INVITE from Updating) unwired. Generic sendResponse fires
EventErrorResponse which terminates — wrong; should fire
EventReInviteRejected to restore preUpdatePhase.
v4 HIGH #2: Offerless re-INVITE (RFC 3261 §14.2 allows it; 2xx
carries the offer, ACK carries the answer) — cannot decide
hold/resume at 2xx-send time.
v4 nit: hold detection wording is "sendonly/inactive" but the
existing helper treats "recvonly" as held too.
=======
v5 — UAS re-INVITE reject wiring; offerless re-INVITE out of
scope; hold detection includes recvonly.
||||||| codex review v5
v5 HIGH: The Phase==Updating reject gate is too coarse. RFC 3261
§14.2 glare: this endpoint is in Updating from its OWN outbound
re-INVITE (EventReInviteSent); a CROSSING inbound re-INVITE
arrives; this endpoint correctly replies 491 Request Pending.
Under v5, that 491 send fires EventReInviteRejected and restores
preUpdatePhase — wrong; the outbound re-INVITE is still in flight
so Phase should remain Updating.
=======
v6 — Add `updatingDirection Role` field to State. Set on entry to
Updating: EventReInviteSent → UAC, EventReInviteReceived → UAS.
The reject gate now fires EventReInviteRejected only when sending
4xx-6xx from Phase=Updating AND updatingDirection=UAS (this
endpoint is rejecting the inbound that put it into Updating).
Closes the glare/crossed-re-INVITE over-fire.
>>>>>>> v6

## Goal

Expand the dialog FSM in `pkg/dialog/state.go` to capture
certification-relevant states the current design collapses. Today,
seven distinct wire moments map to four phases — masking
observable behavior that MS Teams / Webex / Zoom Phone
certification scenarios need to assert on.

## User Scope Decisions

- **Full expansion** (not minimal). Add Trying / Answering /
  Cancelled / explicit Ending. Distinguish 180 (Ringing) from 183
  (Early). Plus the UAS-side re-INVITE-received transition (cluster
  1 item A7).
- **FSM first.** Port allocation and cleanupDialogs land after,
  independently.
- **No `@assert.dialog.phase` annotation yet.** Assertion surface
  is a follow-up; this iteration just makes the FSM richer.

## Current Phase Set (9)

```
PhaseInit         initial
PhaseDialing      UAC: INVITE sent, awaiting any response
PhaseRinging      UAS: INVITE received, awaiting local answer
PhaseEarly        UAC: any 1xx received (180+183 collapsed)
PhaseAnswered     2xx + ACK — fully established
PhaseHeld         re-INVITE-held
PhaseUpdating     re-INVITE in flight
PhaseTerminating  BYE in flight, awaiting 2xx
PhaseTerminated   final terminal state
```

## Proposed Phase Set (13)

```
PhaseInit         initial

# UAC-side progression (existed: Dialing, Early, Answered)
PhaseDialing      INVITE sent, awaiting any response
PhaseTrying       100 Trying received (UAC) [NEW]
PhaseRinging      180 Ringing received (UAC) — semantic shift; UAS
                  retains its meaning [REUSED, dual semantic]
PhaseEarly        183 Session Progress received (UAC), early media
                  may flow [SEMANTIC NARROWED]
PhaseAnswering    2xx received pre-ACK (UAC) [NEW]

# UAS-side progression
# PhaseRinging   already means "INVITE received, awaiting local answer"
PhaseAnswering    2xx sent pre-ACK (UAS) [NEW — also used for UAS]

# Established / renegotiation (existed)
PhaseAnswered     2xx + ACK exchanged, dialog established
PhaseHeld         held via re-INVITE with a=sendonly/inactive
PhaseUpdating     re-INVITE in flight (request side)

# Termination
PhaseCancelling   [NEW, TRANSIENT] CANCEL sent (UAC) or received
                  (UAS) but the resolution isn't known yet. RFC
                  3261 §15.1.2: CANCEL races with the final
                  response to INVITE. A late 200 OK can establish
                  the dialog even after CANCEL was sent. Stay in
                  Cancelling until we observe which side won:
                  - 487 received (UAC) / sent (UAS) → Cancelled
                  - 2xx received (UAC) / sent (UAS) → Answering
                    (cancel lost the race; dialog is established
                    and proceeds through ACK to Answered)
PhaseCancelled    [NEW, TERMINAL] dialog cancellation confirmed by
                  observed 487. Distinct from Terminated. The 487
                  ACK is wire-only cleanup tracked by tx.Acks(),
                  not an FSM event.
PhaseEnding       BYE in flight, awaiting 2xx [RENAMED from
                  PhaseTerminating]
PhaseTerminated   final terminal state for graceful BYE+2xx
                  closure, or 4xx-6xx final response that
                  terminated a not-yet-established dialog by
                  failure, or transport-failure abort.
```

13 total phases: 8 existing kept (Init, Dialing, Ringing, Early,
Answered, Held, Updating, Terminated), 1 renamed (Terminating →
Ending), 4 new (Trying, Answering, Cancelling, Cancelled).
Ringing semantic doubled by Role field. Phases enumerated:
Init, Dialing, Trying, Ringing, Early, Answering, Answered,
Held, Updating, Cancelling, Cancelled, Ending, Terminated.

## `Role` field on State (v2 addition, codex HIGH #1)

`pkg/dialog.State` gains a `Role` field set at dialog creation:

```go
type Role string
const (
    RoleUAC  Role = "uac"  // this endpoint initiated the dialog
    RoleUAS  Role = "uas"  // this endpoint accepted the dialog
    RoleNone Role = ""     // role not yet determined (default)
)
```

Role is set in the same call where Phase first leaves Init:
`EventInviteSent` → Role=UAC; `EventInviteReceived` → Role=UAS.
Once set, Role is immutable for the dialog lifetime.

**Synchronization (codex v2 MEDIUM):** Role is read/written under
the same `phaseMu` lock as Phase / PhaseHistory / preUpdatePhase.
`Transition()` takes the write lock for the whole transition,
which is where Role is set on Init→Dialing / Init→Ringing
transitions. A new `Role()` accessor returns the role under the
read lock, paralleling `CurrentPhase()` from Round 13.

**Discipline note (codex v3):** Role is an exported field for the
same reason Phase is — backwards-compatible accessor surface and
test ergonomics. The accidental-write risk is identical to the
Phase risk: a future direct write bypasses `phaseMu` and races
with concurrent `Transition()` calls. Mitigated by code review;
a future round could promote both fields to unexported with
forced-getter access, but that's a bigger refactor than this
plan's scope.

## `updatingDirection` field on State (v6 addition, codex v5 HIGH)

Role tracks the INITIAL INVITE direction (UAC = this endpoint
sent the initial INVITE). It doesn't tell us who initiated the
CURRENT re-INVITE. Crossed re-INVITEs (RFC 3261 §14.2 glare):

1. Endpoint A is in Answered (Role=UAC from initial INVITE).
2. A sends re-INVITE → EventReInviteSent → A enters Updating.
3. B sends re-INVITE simultaneously; arrives at A while A is in
   Updating.
4. A correctly replies 491 Request Pending to B's re-INVITE.

Under a coarse `Phase == Updating` reject gate, A's 491 send
would fire `EventReInviteRejected` and restore `preUpdatePhase`
— wrong. A's OUTBOUND re-INVITE is still in flight; A should
stay in Updating until its own re-INVITE resolves.

v6 adds an unexported `updatingDirection Role` field to State,
set in `Transition()` when entering Updating:

```go
// inside Transition, after computing 'next':
if next == PhaseUpdating {
    switch event {
    case EventReInviteSent:
        s.updatingDirection = RoleUAC
    case EventReInviteReceived:
        s.updatingDirection = RoleUAS
    }
}
// also clear updatingDirection when leaving Updating
if s.Phase == PhaseUpdating && next != PhaseUpdating {
    s.updatingDirection = RoleNone
}
```

The UAS reject gate now reads:

```go
if ds.CurrentPhase() == PhaseUpdating && ds.UpdatingDirection() == RoleUAS {
    transitionOn(ds, EventReInviteRejected)
}
```

A's crossed-re-INVITE 491 send sees `updatingDirection == RoleUAC`
(A entered Updating from its OWN re-INVITE), so the gate refuses
to fire `EventReInviteRejected` — phase stays Updating until A's
own outbound re-INVITE completes.

`UpdatingDirection()` accessor takes the read lock. The field is
unexported to enforce write-through-Transition discipline (no
direct-field-write risk like Role/Phase have).

This disambiguates `PhaseRinging`:
- `Phase == PhaseRinging && Role == RoleUAC` → UAC saw 180.
- `Phase == PhaseRinging && Role == RoleUAS` → UAS got INVITE,
  awaiting local answer.

Both meanings are semantically "the call is in the alerting
window"; the asymmetry is just which side is observing.

UAC-side: today's `Early` collapses 180 + 183. Splitting them:
- 180 from peer = "the callee is ringing" → UAC's view is
  `Ringing` (Role=UAC).
- 183 from peer = "session is progressing, early media may flow"
  → UAC stays in `Early`.

## Events (additions over current 16)

```
# UAC-side (existed)
EventInviteSent          UAC sent INVITE         → Dialing
EventProvisional         UAC got 1xx             → Early (today)
EventAnswered            UAC got 2xx             → Answered (today)
EventBye                 UAC sent BYE
EventByeOK               UAC got 2xx for BYE
EventCancelled           UAC sent CANCEL
EventErrorResponse       UAC got 3xx-6xx
EventReInviteSent        UAC sent re-INVITE
EventHeld                Hold applied
EventResumed             Hold released
EventReInviteRejected    UAC got 4xx-6xx for re-INVITE
EventTransportFailure    Underlying transport died

# UAS-side (existed)
EventInviteReceived      UAS got INVITE          → Ringing
EventAnswerSent          UAS sent 2xx
EventByeReceived         UAS got BYE
EventByeOKSent           UAS sent 2xx for BYE

# NEW events for the expansion
EventTryingReceived      UAC got 100             → Trying [NEW]
EventRingingReceived     UAC got 180             → Ringing(UAC) [NEW]
EventEarlyMedia          UAC got 183             → Early [NEW]
EventAckReceived         UAS got ACK for its 2xx → Answered [NEW]
EventAckSent             UAC sent ACK for 2xx,
                         only fired when current
                         phase == Answering      → Answered [NEW]
EventReInviteReceived    UAS got re-INVITE in established dialog
                                                  → Updating [NEW]
EventCancelReceived      UAS got CANCEL          → Cancelling [NEW]
EventCancelConfirmed     487 final response observed (UAC: received,
                         UAS: sent)              → Cancelled [NEW]
```

**Note on `EventCancelled`:** semantics narrowed. v2 used
`EventCancelled` to mean "UAC sent CANCEL" AND made it directly
terminal. v3 keeps the event name but changes its target:
`EventCancelled` now transitions to `PhaseCancelling`, not to a
terminal. UAS-side CANCEL receipt uses the new
`EventCancelReceived` for symmetry.

NOT REMOVED: `EventProvisional` stays (codex HIGH #3). Direct
callers in `pkg/dialog/dialog_test.go` continue to work.
Semantics: `EventProvisional` is the coarse "1xx received" event
landing in `PhaseEarly` regardless of status code. New code
should prefer the specific events (`EventTryingReceived`,
`EventRingingReceived`, `EventEarlyMedia`). The endpoint switches
to specific events; the dialog package keeps both surfaces for
test convenience and backwards compatibility.

DROPPED from v1: `EventTryingSent` (codex LOW — was orphaned),
`EventCancelAcked` (codex BLOCKER — Cancelled is now terminal so
no transition needed out of it).

## Updated Transition Map (key paths)

```
Init:
  EventInviteSent       → Dialing             (UAC initiator)
  EventInviteReceived   → Ringing             (UAS receiver)

Dialing (UAC):
  EventTryingReceived   → Trying              [NEW]
  EventRingingReceived  → Ringing             [NEW]
  EventEarlyMedia       → Early               [NEW]
  EventAnswered         → Answering           [WAS → Answered]
  EventCancelled        → Cancelling          [WAS → Terminated] (v3)
  EventErrorResponse    → Terminated
  EventTransportFailure → Terminated

Trying (UAC) [NEW]:
  EventRingingReceived  → Ringing
  EventEarlyMedia       → Early
  EventAnswered         → Answering
  EventCancelled        → Cancelling          (v3)
  EventErrorResponse    → Terminated
  EventTransportFailure → Terminated

Ringing (UAC view of 180, OR UAS pre-answer):
  # UAC paths (180 received)
  EventEarlyMedia       → Early
  EventAnswered         → Answering
  EventCancelled        → Cancelling          (v3)
  # UAS paths
  EventAnswerSent       → Answering           [WAS → Answered]
  EventErrorResponse    → Terminated
  EventCancelReceived   → Cancelling          (v3 — UAS-side CANCEL)
  EventTransportFailure → Terminated

Early (UAC):
  EventAnswered         → Answering
  EventCancelled        → Cancelling          (v3)
  EventErrorResponse    → Terminated
  EventTransportFailure → Terminated

Cancelling [NEW, transient — CANCEL/200 race resolution]:
  EventCancelConfirmed  → Cancelled           (cancel won)
  EventAnswered         → Answering           (UAC: late 2xx beat
                                                the CANCEL — dialog
                                                actually established)
  EventAnswerSent       → Answering           (UAS: 2xx already
                                                committed before
                                                CANCEL arrived —
                                                same race, mirror
                                                side)
  EventErrorResponse    → Terminated          (non-487 error)
  EventTransportFailure → Terminated
  # Late provisional responses (1xx) while in Cancelling are NOT
  # listed and are silently ignored (transitionOn returns a "no
  # such transition" error which is swallowed at the call site).
  # This is intentional: a late 100/180 after CANCEL was sent does
  # not change the resolution outcome.

Answering [NEW]:
  # UAC: after seeing 2xx, sends ACK
  EventAckSent          → Answered
  # UAS: after sending 2xx, awaits ACK
  EventAckReceived      → Answered
  EventTransportFailure → Terminated

# v4 clarification: EventAnswerSent / EventAckReceived only fire
# when the INVITE being acknowledged is the INITIAL INVITE
# (current phase before fire == Ringing for AnswerSent, ==
# Answering for AckReceived). They do NOT fire on re-INVITE-2xx
# or re-INVITE-ACK paths. The re-INVITE completion path uses
# SDP-driven EventResumed / EventHeld events on the Updating
# phase, exactly as the existing UAC-side re-INVITE-sent flow
# already does. Specifically:
#
# Updating (UAS or UAC, re-INVITE in flight):
#   EventResumed          → Answered          (existing)
#   EventHeld             → Held              (existing)
#   EventReInviteRejected → Answered or Held  (uses preUpdatePhase
#                                              — set on BOTH Sent
#                                              and Received in v2)
#   EventTransportFailure → Terminated
#
# Where these fire on UAS side (parallels UAC side):
#   - UAS sends 2xx for re-INVITE → inspect the SDP in the OFFER
#     (incoming re-INVITE body): if hold (a=sendonly/inactive),
#     fire EventHeld; if resume (a=sendrecv), fire EventResumed.
#     The 2xx and ACK are wire-only — the FSM transition is
#     SDP-driven and happens at 2xx send time.
#   - UAS receives ACK for re-INVITE 2xx → no FSM event (the
#     transition already happened on 2xx send).

Answered (existed):
  EventReInviteSent     → Updating
  EventReInviteReceived → Updating            [NEW]
  EventBye              → Ending              [renamed]
  EventByeReceived      → Ending              [renamed]
  EventTransportFailure → Terminated

Updating:
  EventResumed          → Answered
  EventHeld             → Held
  EventReInviteRejected → Answered or Held    (uses preUpdatePhase
                                                — set on BOTH sent
                                                and received
                                                re-INVITE per v2)
  EventTransportFailure → Terminated

Held:
  EventReInviteSent     → Updating
  EventReInviteReceived → Updating            [NEW]
  EventBye              → Ending              [renamed]
  EventByeReceived      → Ending              [renamed]
  EventTransportFailure → Terminated

Ending (renamed from Terminating):
  EventByeOK            → Terminated          (UAC sent BYE, got 2xx)
  EventByeOKSent        → Terminated          (UAS got BYE, sent 2xx)
  EventTransportFailure → Terminated

Cancelled (TERMINAL — no outgoing transitions; see v2 design note
above. EventTransportFailure on an already-Cancelled dialog is a
no-op rather than a transition to Terminated, since Cancelled is
already a final state).
```

## `EventProvisional` Migration (v2 revised)

Codex HIGH #3 caught the contradiction in v1: removing
`EventProvisional` breaks `pkg/dialog/dialog_test.go` callers
that hit `Transition(EventProvisional)` directly.

**v2 approach:** keep `EventProvisional` permanently. Add the
three specific events (`EventTryingReceived`,
`EventRingingReceived`, `EventEarlyMedia`) as more precise
alternatives. Both surfaces transition the FSM:

- `EventProvisional` → Phase=Early (coarse; matches prior
  behavior for unit-test ergonomics)
- `EventTryingReceived` → Phase=Trying
- `EventRingingReceived` → Phase=Ringing (with Role=UAC)
- `EventEarlyMedia` → Phase=Early

The endpoint code (`pkg/endpoint/diago.go`) calls
`FireProvisional(ds, statusCode)` which dispatches to the
specific event based on the wire status code:

```go
func FireProvisional(ds *State, statusCode int) {
    switch statusCode {
    case 100:
        transitionOn(ds, EventTryingReceived)
    case 180:
        transitionOn(ds, EventRingingReceived)
    case 183:
        transitionOn(ds, EventEarlyMedia)
    default:
        // 181/182/189/etc — coarse-grained Early fallback.
        transitionOn(ds, EventEarlyMedia)
    }
}
```

This keeps the dialog package API a superset of the old API and
removes the breaking-change risk.

## Where Events Fire (call site map)

| Wire event | Endpoint method | New event |
|---|---|---|
| UAC: receives 100 | `Diago.handleResponse` 1xx branch | `EventTryingReceived` |
| UAC: receives 180 | same | `EventRingingReceived` |
| UAC: receives 183 | same | `EventEarlyMedia` |
| UAC: receives 2xx for INVITE | `Diago.handleResponse` 2xx branch | `EventAnswered` (→ Answering) |
| UAC: sends ACK to 2xx | `Diago.sendRequest` ACK branch, GATED on `Phase == Answering` (codex MEDIUM) | `EventAckSent` (→ Answered) |
| UAS: receives INVITE | `Diago.OnInvite` | `EventInviteReceived` (no change). Also: set `Role=UAS`. |
| UAS: sends 2xx for INITIAL INVITE (phase=Ringing) | `Diago.sendResponse` 2xx branch, GATED on `Phase == Ringing` | `EventAnswerSent` (→ Answering). **Capture `originDialog` here** so the subsequent `OnAck` can route to the correct dialog (codex v2 HIGH #2) — same pattern as the Round 8 fix for CANCEL routing. |
| UAS: sends 2xx for RE-INVITE (phase=Updating) | `Diago.sendResponse` 2xx branch, GATED on `Phase == Updating`. Inspect the OFFER SDP direction attribute (`a=sendonly`, `a=recvonly`, `a=inactive` ⇒ hold; `a=sendrecv` or absent ⇒ resume — matches the existing UAC-side helper at `diago.go:1340`) to choose `EventHeld` vs `EventResumed`. | `EventHeld` (→ Held) OR `EventResumed` (→ Answered). No `EventAnswerSent` fire. |
| UAS: sends 4xx-6xx for RE-INVITE (phase=Updating, updatingDirection=UAS) | `Diago.sendResponse` ≥300 branch, GATED on `Phase == Updating && UpdatingDirection == RoleUAS` | `EventReInviteRejected` (→ preUpdatePhase). The dual gate distinguishes "rejecting the inbound that put me in Updating" from "rejecting a crossing inbound while my own outbound is in flight" (RFC 3261 §14.2 glare — codex v5 HIGH). |
| Either side: sends 491 Request Pending to crossing re-INVITE (phase=Updating, updatingDirection=UAC) | `Diago.sendResponse` 491 branch — no FSM event | No transition. The endpoint's OWN outbound re-INVITE is still in flight; phase stays Updating until that resolves. |
| UAS: receives ACK for INITIAL INVITE 2xx (phase=Answering) | `Diago.OnAck`, GATED on `Phase == Answering` | `EventAckReceived` (→ Answered) on the **captured `originDialog`**, NOT `dialogs.Active()`. Sources the dialog pointer from a per-INVITE map populated at sendResponse time. |
| UAS: receives ACK for RE-INVITE 2xx | `Diago.OnAck` (phase already transitioned to Held/Answered on 2xx-send) | No FSM event. |
| UAS: receives re-INVITE in established dialog | `Diago.OnInvite` `Answered`/`Held` branch | `EventReInviteReceived` (→ Updating, also stashes `preUpdatePhase`) |
| UAC: sends CANCEL | `Diago.sendCancel` | `EventCancelled` (→ Cancelling). v3 change — was → Terminated. |
| UAC: receives 487 final response | `Diago.handleResponse` 4xx-6xx branch, when status == 487 | `EventCancelConfirmed` (→ Cancelled) |
| UAS: receives CANCEL | existing `tx.OnCancel` hook (Round 12 — already captures originDialog) | `EventCancelReceived` (→ Cancelling) on the **captured originDialog**. v3 change — was → Terminated via existing `EventCancelled`. |
| UAS: sends 487 | `Diago.sendResponse` 487 branch | `EventCancelConfirmed` (→ Cancelled) on the **captured originDialog**. |
| UAC: sends BYE / UAS: receives BYE | existing | unchanged (now → Ending) |
| Either: 487 ACK on the wire | NOT FSM-OBSERVABLE (Cancelled state already reached on EventCancelConfirmed; the ACK is wire-only cleanup tracked by tx.Acks() per existing code) | none |
| Either: UAC sends INVITE | `Diago.sendRequest` INVITE branch | `EventInviteSent` (no change). Also: set `Role=UAC`. |

## Implementation Notes

- `pkg/dialog/state.go` — extend Phase + Event consts, update
  `transitions` map. Add `Role` field initialized at dialog
  creation. Maintain `phaseMu` invariant from Round 13.
  Add `preUpdatePhase` setting on BOTH `EventReInviteSent` AND
  `EventReInviteReceived` so reject-revert works on both sides.
- `pkg/endpoint/diago.go` —
  - Replace `EventProvisional` fire sites with
    `dialog.FireProvisional(ds, statusCode)`.
  - Wire `EventAckSent` on UAC ACK transmission, GATED on
    `ds.CurrentPhase() == PhaseAnswering` (codex v1 MEDIUM —
    prevents firing on non-2xx ACK auto-suppression paths).
  - Wire `EventAckReceived` on UAS `OnAck` callback. **Routing
    fix (codex v2 HIGH #2):** add a per-INVITE
    `originDialog` capture in `sendResponse` (2xx branch),
    keyed by the INVITE's Call-ID + CSeq. The `OnAck` handler
    looks up the captured dialog rather than reading
    `dialogs.Active()`. Mirror the Round 8 CANCEL routing fix.
  - Wire `EventReInviteReceived` on UAS `OnInvite` when current
    phase is `Answered` or `Held` (closes Round 12 Medium /
    cluster-1 A7). Use the existing `originDialog` capture from
    Round 8.
  - Set `Role` on `EventInviteSent` (UAC) and
    `EventInviteReceived` (UAS) call sites.
  - **CANCEL race handling (v3):** wire
    `EventCancelConfirmed` on UAC 487 receipt and UAS 487 send;
    the existing `EventCancelled` / new `EventCancelReceived`
    call sites stay where they are but now transition into
    `Cancelling` instead of `Terminated`.

## Existing Tests Requiring Update (codex MEDIUM #5)

These tests assert `PhaseAnswered` immediately after observing
2xx. Under v2 they will land in `PhaseAnswering` first and
advance to `PhaseAnswered` only after ACK. Required updates:

- `pkg/endpoint/diago_integration_test.go:581-594` — UAC
  `TestDiagoFSMTransitionsThroughCallFlow` asserts UAC `Phase`
  after sending INVITE + receiving 200 + sending ACK. After
  this work, the assertion must either (a) wait for ACK
  round-trip then assert `Answered`, or (b) split into "after
  200, expect `Answering`" then "after ACK, expect `Answered`".
- `pkg/endpoint/diago_integration_test.go:695-703` — same shape
  for UAS-side test.
- `pkg/endpoint/diago_integration_test.go:819` — UAS-side
  asserts `PhaseAnswered` immediately after sending 200 OK
  (codex v2 MEDIUM #3 added this site). Becomes `PhaseAnswering`
  until the ACK arrives. Same fix options as :695-703.
- Any benchmark/runner test that polls for `Answered` as the
  "ringback finished" signal may need to wait one extra step.

## New Test Coverage (positive + negative, codex MEDIUM #6)

Positive:
- 100 received → `Trying` (UAC)
- 180 received → `Ringing` with `Role=UAC`
- 183 received → `Early`
- INVITE received → `Ringing` with `Role=UAS`
- 2xx sent (UAS) → `Answering`; ACK received → `Answered`
- 2xx received (UAC) → `Answering`; ACK sent → `Answered`
- re-INVITE received in `Answered` → `Updating`
- re-INVITE received in `Held` → `Updating` (preUpdatePhase=Held)
- re-INVITE-received then rejected → `preUpdatePhase` restores

Negative / edge:
- **CANCEL/200 race — UAC side:** UAC sends CANCEL, simultaneous
  late 200 arrives. UAC fires `EventCancelled` → Cancelling,
  then `EventAnswered` → Answering. Test confirms dialog
  proceeds through ACK to Answered and is NOT stuck in
  Cancelled. This is the v3 BLOCKER fix coverage.
- **CANCEL/200 race — UAS side:** UAS receives CANCEL after
  already committing a 2xx. UAS fires `EventCancelReceived` →
  Cancelling, then `EventAnswerSent` → Answering. Same dialog
  goes through ACK to Answered.
- CANCEL during `PhaseAnswering` (between 2xx and ACK) — RFC
  3261 §15.1.2 says CANCEL is not allowed after a final
  response. Test confirms: CANCEL at this stage has no FSM
  effect; the wire CANCEL is rejected by sipgo's transaction
  layer with 481.
- `PhaseCancelled` reached, 487 ACK never arrives — Phase stays
  `Cancelled` (terminal). Verify no leak / no spurious
  transition. The 487 ACK is wire-cleanup-only and does not
  feed the FSM.
- UAS re-INVITE rejected after entering `Updating` from `Held`
  — `preUpdatePhase` restores `Held`, not `Answered`.
- 181/182/189 received → falls back to `Early` (coarse).
- Direct `EventProvisional` fired in unit test → `Early`. Existing
  `TestDialogTransitionsHappyPathUAC` etc. continue passing.
- Multiple `EventTryingReceived` fired (proxies may emit several
  100s; sipgo deduplicates but FSM should be idempotent).
- **UAS ACK routing race:** UAS sends 2xx on dialog A, runner
  switches active dialog to B, ACK arrives. Verify
  `EventAckReceived` fires on dialog A (the originDialog
  captured at sendResponse time), not dialog B
  (`dialogs.Active()`). Mirrors Round 8's regression test.

## What This Plan Explicitly Does NOT Do

- Add `@assert.dialog.phase` scenario annotation. The expanded
  FSM is observable via existing `DialogManager()` accessors;
  scenario-level assertions on phase are a follow-up.
- Track sub-states of Held (sendonly vs inactive vs recvonly). Not
  required for certification.
- Add provisional/183 dialog forking. Tracked in cluster 6.
- **Offerless re-INVITE (RFC 3261 §14.2):** when the re-INVITE
  arrives without an SDP body, the offer/answer model inverts —
  the UAS's `2xx` carries the offer and the ACK carries the
  answer. The plan's SDP-at-2xx-send completion rule does not
  apply because there is no SDP to inspect at 2xx-send time.
  Out of scope for v1 because the MS Teams / Webex / Zoom Phone
  certification flows always carry SDP on re-INVITE. If a target
  test exercises an offerless re-INVITE, the UAS will fire
  `EventResumed` by default (treating no SDP as "no change"),
  which is wrong but not catastrophic — the dialog stays in
  Answered. A future iteration should add an "OFFER_LATE_IN_ACK"
  state with completion on ACK observation; tracked as a
  follow-up to this cluster.

## Resolved Questions (per codex review history)

1. **`PhaseTrying` UAC-only.** Confirmed correct (codex v1 LOW
   agreed). No UAS-side `EventTryingSent`. Field removed from v2.
2. **`PhaseCancelled` terminal, but only after confirmation.**
   v1 had it transient; v2 had it terminal but entered too early;
   v3 introduced `PhaseCancelling` as the transient pre-resolution
   state, with `PhaseCancelled` terminal only after observing the
   487 (`EventCancelConfirmed`). The 487 ACK is wire-only cleanup
   tracked by `tx.Acks()`; it doesn't advance the FSM.
3. **UAS ACK routing scope.** Keying captured `originDialog` by
   Call-ID + CSeq is sufficient for the current non-forking
   scope. If forking is added (cluster 6), the key must extend
   to include the response To-tag to distinguish forked-dialog
   branches that share Call-ID + CSeq.
4. **EventAnswerSent / EventAckReceived gating (v4).** Both
   events only fire on the INITIAL INVITE acceptance (current
   phase Ringing / Answering respectively). Re-INVITE completion
   is SDP-driven via EventResumed / EventHeld, same as the
   existing UAC-side re-INVITE flow.
