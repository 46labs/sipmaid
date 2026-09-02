# Delayed-offer (RFC 3261 §13.2.1) support

Date: 2026-09-02
Branch: `feat/delayed-offer`
Driver: [46labs/pee#706](https://github.com/46labs/pee/issues/706) (RFC 6337 §2.1 pattern 2)

## Goal

Make an RFC 6337 pattern-2 call authorable and executable in sipmaid:
offer in the 2xx, answer in the ACK, with anchored two-way audio on both
legs. Today the offer/answer decision table already covers pattern 2; the
wire path and the scenario DSL do not.

## Constraints

- Backwards compatible. Every existing scenario, Go test, and cert cell
  behaves bit-identically. New behavior is reachable only through a new
  opt-in annotation, or through an inbound message shape that sipmaid
  currently mishandles.
- No change to `SDPRoleFor` / `SDPRoleForWithFlags`. The table is correct
  for pattern 2 already and is covered by unit tests.
- No dependency on the diago-media `MonitorBackground` / `SetRemoteAddr`
  race. Anything that needs a race-safe mid-dialog renegotiation path is
  out of scope (see Out of scope).

## Current behavior

| Element | State | Reference |
|---|---|---|
| Offer/answer role table incl. delayed-offer rows | Implemented | `pkg/endpoint/diago_sdp.go:116` |
| Per-dialog `OfferState`, transactional snapshot, 4xx rollback | Implemented | `pkg/dialog/state.go` |
| Delayed-offer 2xx / reliable 18x send (offer in a response) | Implemented | `pkg/endpoint/diago.go:2802` |
| Bodyless INVITE send | Not possible | `pkg/endpoint/diago.go:1525`, `:4376` |
| Answer-in-ACK send | Not possible | `pkg/endpoint/diago.go:1525`, `:1602` |
| Answer-in-ACK receive applied to media | Not implemented | `pkg/endpoint/diago.go:1088`, `:3527` |

Two consequences:

1. `mediaSess` is allocated at endpoint start (`diago.go:711`) and INVITE
   auto-attaches `LocalSDP()` whenever the role is Offer or Answer, so an
   INVITE carries a session description unless the step supplies an
   explicit non-SDP body or a multipart body with other than exactly one
   SDP part. `applyStepPayload` never sets an empty body, so no annotation
   can strip it.
2. An inbound ACK carrying an answer is latched into `negotiatedSDP` for
   assertion replay only. `RemoteSDP()` is never called with it, so
   `initRTP` returns early on `Raddr.IP == nil` (`diago.go:3739`) and the
   answering side arms no RTP session. A delayed-offer call has no audio
   on that leg.

## Design

### 1. `@sdp.mode early|delayed`

`delayed` means: this message does not carry the session description, it
comes later. `early` is the default and is today's behavior.

- `types.SDPConfig.Mode string`.
- Parser: `case "sdp.mode"` next to the other `@sdp.*` subjects
  (`pkg/parser/parser.go:708`). Unknown value produces a parse warning and
  leaves the default.
- Validate: reject `delayed` together with `@body.part generated`. A
  generated part is the session description, so the two contradict. Other
  parts remain legal with `delayed` (a bodyless-offer INVITE carrying only
  PIDF-LO is a real shape).
- Request path (`diago.go:1531`): `delayed` forces `wantSDP=false`, so no
  body and no `Content-Type` are attached.
- Response path (`diago.go:2832`): same suppression, so a bodyless 2xx is
  authorable for negative tests. Not required by pattern 2; sipmaid as the
  answering side already emits the offer in its 2xx without a knob.

Precedence: `delayed` suppresses SDP *generation* only. An explicit
author-written body (`@body`, `@body.file`, a file-backed
`application/sdp` part) is still applied by `applyStepPayload`, and
`OfferState` follows the SDP actually on the wire. This is the same rule
PRACK and UPDATE already follow, so `delayed` plus an explicit SDP body
yields a consistent state, just not a delayed one. Validation rejects only
the `generated` part, where the contradiction is unambiguous.

No state-machine change is required. Both `OfferState` transition sites
already gate on SDP actually present on the wire (`diago.go:1602`,
`:2975`), so a suppressed body leaves the dialog in `OfferNone` and the
delayed-offer rows of the table take effect on the next message.

### 2. Answer-in-ACK, send side

- Add `sip.ACK` to the SDP-attach gate (`diago.go:1525`) and to the
  `OfferState` transition gate (`diago.go:1602`).
- Extend `AutoAttachLocalSDP` (`diago_sdp.go:297`) to return true for
  `ACK` with role `SDPRoleAnswer`. The outer method gate alone is not
  enough: `wantSDP` delegates to that helper, which returns true for
  INVITE only, so the ACK would stay bodyless.
- The transition on ACK sets `OfferState` without calling
  `SnapshotOfferForTransaction`. The snapshot exists to roll back on a
  4xx-6xx final keyed on `(cseq, method)` (`state.go:645`, `:661`); an ACK
  draws no response, so a snapshot taken there would stay valid
  indefinitely.
- Attach only when the role is `SDPRoleAnswer` **and** the dialog carries a
  delayed-offer latch (below). Role alone is not a safe gate.

The latch, `dialog.State.DelayedOfferOut`, is set when an outbound INVITE
declared `@sdp.mode delayed` and is reset at the start of each INVITE
transaction alongside `inviteOACompleted`. It exists because
`SDPRoleAnswer` on an outbound ACK is reachable today without any delayed
offer: `sipmime.SDPFromBody` returns nil when a multipart body holds other
than exactly one SDP part (`sipmime.go:194`), so
`e2e/tests/ng911-duplicate-sdp-part.md` (two SDP parts, currently green)
stays at `OfferNone` after its INVITE and moves to `OfferRemote` when the
PSAP's 200 arrives. Gating on role alone would start attaching an answer
to that scenario's ACK, changing the wire shape of a passing cell. The
same holds for an INVITE carrying an explicit non-SDP body.
- Body is `mediaSess.LocalSDP()`. By ACK time the peer's offer from the
  2xx has already been applied via `RemoteSDP()` (`diago.go:3468`), so
  `LocalSDP()` yields the answer. This is the same generator the
  early-offer UAS path uses for its 200, so no new codec-intersection
  logic enters the tree.
- ACK is hand-built in `sendRequest` and written with `WriteRequest`
  (`diago.go:1653`), so `SetBody` plus `Content-Type` is the same
  mechanics as INVITE.

### 3. Answer-in-ACK, receive side

In `OnAck` (`diago.go:1088`), before `d.initRTP(ackOwner)`, with the body
extracted via `sdpFromMessage`:

- `applyInboundSDPRole(ackDialog, DirectionInbound, "ACK", 0, body)`.
- On `SDPRoleAnswer`, `mediaSess.RemoteSDP(body)` and latch
  `c.negotiatedSDP`. The latch has to happen here, not only in `matchMsg`:
  `executeSend` sends from a controlled endpoint and returns without
  calling `executeExpect` on the receiver (`runner.go:448-489`), so a
  request step between two controlled endpoints never drives the
  receiver's `matchMsg`, and `RemoteNegotiatedSDP()` would stay empty on
  the answering side.
- Clear the dialog's pending offer snapshot for the INVITE CSeq.
  `ClearOfferSnapshot` and `RollbackOfferIfPending` are called only from
  the response-receipt path (`diago.go:1877`), so a UAS that snapshots
  while sending a 2xx (`diago.go:2985`) never clears it. That is
  pre-existing on the early-offer path as well: the stale
  `(cseq, "INVITE")` snapshot can later be applied to an unrelated
  outbound transaction that reuses the number. Closing it here costs one
  call in code this phase already edits.

Ordering is the fix, not an optimization. `initRTP` bails on
`Raddr.IP == nil`, which is the delayed-offer answerer's state, so the
remote address must land first. The same ordering makes the call race-free
against the diago-media `MonitorBackground` / `SetRemoteAddr` race:
`MonitorBackground` is started by `initRTP`, so at the point `RemoteSDP`
runs there is no concurrent reader. `matchMsg`'s ACK branch keeps latching
`negotiatedSDP` unchanged.

### Resulting flow

```mermaid
sequenceDiagram
  participant UAC
  participant UAS
  Note over UAC,UAS: both OfferState=None
  UAC->>UAS: INVITE (no body, @sdp.mode delayed)
  Note over UAC,UAS: no transition, both stay None
  UAS->>UAC: 200 OK (SDP = offer)
  Note over UAS: role=Offer, OfferLocal
  Note over UAC: role=Offer, OfferRemote, RemoteSDP applied
  UAC->>UAS: ACK (SDP = answer)
  Note over UAC: role=Answer, OfferNone, initRTP arms
  Note over UAS: OnAck role=Answer, RemoteSDP, OfferNone, initRTP arms
  UAC-->>UAS: RTP
  UAS-->>UAC: RTP
```

## Backwards compatibility

| Path | Argument |
|---|---|
| Existing scenarios | `@sdp.mode` absent means `Mode==""` means `early`. Both suppression sites are reached only on `delayed`. |
| Outbound ACK in an early-offer call | The UAC's `OfferState` is `OfferNone` at ACK time (its offer was answered by the 200), so the table returns `SDPRoleNone` and no body is attached. Unchanged. |
| Outbound ACK reaching `OfferRemote` without a delayed offer | Reachable today: a multipart INVITE with other than exactly one SDP part, or an explicit non-SDP body, leaves `OfferNone` (`sipmime.go:194`), and a peer 2xx with SDP then moves the dialog to `OfferRemote`. `e2e/tests/ng911-duplicate-sdp-part.md` is a live instance. The `DelayedOfferOut` latch keeps the ACK bodyless for all of them. Unchanged. |
| Inbound ACK carrying SDP while `OfferLocal` | Applied to the media session where today it is ignored. Requires a peer that sends an answer in the ACK, which no controlled endpoint does today, and requires the local side to have offered in its 2xx. The apply is the RFC-correct handling of that shape and is race-safe (pre-`initRTP`). Behavior change confined to a message shape nothing in the tree emits. |
| Inbound ACK in an early-offer call | The UAS answered in its 200, so its `OfferState` is `OfferNone` and an ACK body classifies as `SDPRoleNone`. `RemoteSDP` is not called. Unchanged, including the case where a DUT or carrier sends a stray ACK body. |
| Role table and dialog state | Untouched. |
| Existing SDP annotations | `@sdp.direction`, `@sdp.codec`, `@sdp.crypto`, `@sdp.rtcp-mux` keep their current semantics; `Mode` is an additional field on the same struct. |

## Verification

- Unit: parser case for `@sdp.mode` (table-driven, including the unknown
  value warning), validate rejection of `delayed` plus a generated part.
  `SDPRoleFor` rows for the delayed-offer path already have coverage.
- Integration, in-process UAC and UAS on the `diago_prack_test.go`
  pattern: `TestDelayedOfferINVITE` asserts a bodyless INVITE on the wire,
  SDP on the 200, SDP on the ACK, both `OfferState` back to `OfferNone`,
  and an armed RTP session on both sides.
  The delayed-offer 200 must be received through the normal receive path:
  `RemoteSDP` for responses is applied only in `matchMsg`
  (`diago.go:3468`), so skipping it leaves the UAC without a remote
  address and `initRTP` unarmed. This supersedes the cluster-2 rule
  against `Expect` on SDP-bearing inbound messages for the pre-ACK case:
  that rule predates the `preInitRTP` gate (`diago.go:3466`), which is
  what makes pre-ACK application race-safe.
- Scenario `tests/delayed-offer-call.md`: two-party, no DUT. Proves the
  scenario is authorable and runs under `./sipmaid run tests/`.
- Scenario `e2e/tests/dut-delayed-offer.md.pending`: the framework
  supports the shape, the opensips DUT rejects a bodyless INVITE. That is
  the `.pending` definition in `e2e/tests/README.md` and is the artifact
  pee#706 consumes.
- Gates per phase: `go vet ./...`, `golangci-lint run`,
  `go test ./... -race`, `go test -tags integration ./... -race`,
  `./sipmaid validate tests/*.md e2e/tests/*.md`.

## Out of scope

- Bodyless re-INVITE and any mid-dialog renegotiation. `matchMsg` applies
  `RemoteSDP` to INVITE responses only while `c.rtpSess == nil`
  (`diago.go:3462`, `:3468`), so an offer arriving in a re-INVITE 200 is never
  applied to the media session. Closing that needs a race-safe path around
  the diago-media race documented at `diago.go:3445`. Separate work.
- SDP connection-address assertions (`assert.sdp.connection`) and a
  negative operator for body content. Needed for the topology assertion
  pee#706 asks for on every scenario, not needed to author the call.
- `@assert.events.contains`. Specified in the cluster-2 plan, never
  implemented. Unchanged here.
- Mermaid `par` blocks, so genuinely crossing re-INVITEs (glare) stay
  unauthorable and 491 remains testable only as a scripted response.
- Media on a two-party (no DUT) scenario. `executeSend` with a
  controlled sender returns without expecting on the receiver
  (`runner.go:448`), so a request step between two controlled endpoints
  never drives the receiver's `matchMsg` and the receiving side applies
  no `RemoteSDP`. `tests/media-call.md` fails on main for this reason,
  before any change here. Answer-in-ACK is unaffected because `OnAck`
  applies the answer directly, but the scenario runner reaches the media
  step before that handler completes, so two-way audio in a two-party
  scenario is not assertable. Media proof therefore lives in
  `TestDelayedOfferINVITE` and in the DUT cell, where the DUT is the
  sender and the receiver IS expected.
- Server-side media intent on the shared-endpoint benchmark path.
  `serverCreateCall` infers it from inbound SDP presence
  (`session.go:85`) as a stress-scaling optimization, and a delayed-offer
  INVITE is bodyless by definition, so it is indistinguishable from the
  benchmark's signaling-only bulk calls. The UAS allocates no media
  session and emits a bodyless 2xx. Lazy allocation cannot fix it
  without regressing the optimization: a bulk call's own 2xx would
  classify as a delayed offer. A fix needs explicit intent on the server
  endpoint (an `OnNewCall` variant, or an endpoint flag). Made loud
  rather than silent via a warning in `sendResponse`.
Asserting body absence is NOT a gap, contrary to an earlier draft of
this section: `@assert.body.content equals` with an empty expected value
compares the raw body to `""`. Verified both directions — it passes on a
bodyless message and fails on an SDP-bearing one with the body in the
error. The DUT cell uses it on the forwarded INVITE. What remains
missing is only a negative operator for substring checks, covered by the
connection-address bullet above.
- RFC 6337 patterns 3, 4, 5, 6. Already authorable via cluster-2 PRACK and
  UPDATE support.

## Phases

Each phase: implement, run the gates, `codex exec review --uncommitted`,
reconcile, summarize, user approval, one signed commit.

1. `@sdp.mode` annotation end to end: `types.SDPConfig.Mode`, parser,
   validate, both wire suppression sites, the `DelayedOfferOut` latch on
   `dialog.State` set at INVITE send, unit tests. The latch ships here
   because its setter sits in the code this phase edits; phase 2 consumes
   it.
2. Answer-in-ACK send (`AutoAttachLocalSDP`, both gates, no snapshot) and
   receive (`OnAck` role, `RemoteSDP`, `negotiatedSDP` latch, snapshot
   clear), plus `TestDelayedOfferINVITE`.
3. Scenarios (`tests/delayed-offer-call.md`,
   `e2e/tests/dut-delayed-offer.md.pending`) and the AGENTS.md annotation
   table refresh.

## Decisions

- Annotation is named for the SIP mode, not the mechanism. `@sdp.mode
  delayed` over `@sdp.omit` / `@sdp.defer` / `@sdp none`: "delayed offer"
  is the term in RFC 3261 §13.2.1 and in vendor configuration
  (`delay-offer` vs `early-offer`), it reads as scenario intent, and it
  fits the existing `@sdp.<subject>` grammar.
- Scope is limited to the three gaps that make pattern 2 executable.
  Mid-dialog renegotiation was excluded because it depends on the
  diago-media race and would gate this branch on an unrelated fix.
  Assertion grammar was excluded because it does not block authoring.
- Suppression is honored on responses as well as requests, so a bodyless
  2xx negative test is authorable. Pattern 2 does not need it. It is two
  lines at the same decision point and can be dropped if the response side
  should stay unconditional. A suppressed answer is not covered by
  `AllowIllegal` (which gates only the pre-provisional UPDATE case) nor by
  `SDPRoleInvalid` (which classifies bodies that are present and
  forbidden), so an author who suppresses a required answer gets no
  warning. Recorded rather than fixed here.
- The outbound ACK answer is gated on an explicit per-dialog latch rather
  than on `OfferState` alone. Role-only gating is RFC-correct in the
  abstract but not backwards compatible: it changes the ACK of at least
  one green e2e cell whose INVITE carries two SDP parts.
- Codex spec review round 1 (2026-09-02, `codex exec -s read-only`) raised
  six items. Accepted: the `AutoAttachLocalSDP` extension, the ACK
  snapshot exclusion, the `matchMsg` / `Expect` dependency, the
  multipart-INVITE compatibility row, and the `AllowIllegal` correction
  above. Partly accepted: broader validation of explicit SDP bodies,
  resolved as the precedence rule instead of more rejections, since state
  follows the wire in every case.
- Codex spec review round 2 raised four items, all accepted: the
  `negotiatedSDP` latch in `OnAck` (verified against
  `runner.go:448-489`), the uncleared 2xx-send snapshot, the overbroad
  "INVITE always carries SDP" claim, and one line reference. The third
  item was rated Low but is what forced the `DelayedOfferOut` latch, so
  it landed as a design change rather than a wording fix.
