# Cert unblock: call-wide SSRC, CN negotiation, session refresh answers

Status: Implemented, 2026-10-16 (5c1479f, 838a451, 7f40f07). v1-v4 reviewed by Codex per section; each phase reviewed by Codex until clean.

## Goal

Close the three sipmaid gaps that hold PEE Teams Direct Routing cert scenarios
in `.pending` (PEE `origin/main` 1dd40585, `e2e/sip/tests/`):

| Gap | Certs |
|---|---|
| SSRC stability is judged per media step only | 11351, 11352; also 11413-11416, 114110, 114111 |
| sipmaid cannot advertise CN (PT 13) | 11442, 11443, 11444, 11445 |
| sipmaid answers only scripted requests, so a session timer refresh fails the call | 11413, 11414, 11415, 11416, 114110, 114111 |

Cert plan library items: #9 `assert_ssrc_stable` ("SSRC non-zero and unchanged
for the whole session"), #14 `assert_comfort_noise`, and the long-running lane
(FreeSWITCH `session-timeout=1800` refreshes each leg at about 900 s).

## Constraints

- No change to the meaning of existing checks or annotations.
- New behavior is opt-in; existing scenarios keep their SDP and message audit.
- Proven in sipmaid isolation (unit, loopback runner tests, `tests/*.md`). PEE
  scenarios move out of `.pending` in PEE after the tag.

## Design

### 1. `ssrc_constant`

A single-leg media check. Passes when every RTP packet the participant received
on the call, from the call's start to the end of the asserting step, carried
one SSRC and that SSRC is non-zero. Fails when none arrived.

- Source: the call-level `rtpTransport` (`pkg/endpoint/rtptransport.go`), which
  reads every packet across media steps and the signaling between them. The
  transport records the set of received SSRCs (first-seen order, packet count
  each) for the call; it is not reset between steps.
- On an SDES call only packets that authenticate under the committed key count,
  as for `rtp_continuous`.
- Telephone-events share the audio SSRC (RFC 4733 §2.1) and count. CN from the
  peer counts: a CN stream on its own SSRC is a second source and fails.
- One media stream per participant: an endpoint keeps one call, and its
  transport, across `@dialog` switches. `validate` rejects `ssrc_constant` on a
  participant with INVITEs on more than one dialog.
- The runner snapshots the set when the asserting step ends, as it takes the
  `rtp_continuous` window.
- Enabling: `run.go:484` turns on `TrackRTP` when the scenario asserts
  `rtp_continuous` or `ssrc_constant`, so the call runs on sipmaid's own
  sockets. `validate` registers the check and extends the `rtp_continuous`
  rejection of `media=webrtc` and benchmarks (`validate.go:627`) to it.
- What it sees: the SSRC the DUT sends toward the participant. A far-side
  change the B2BUA hides behind one SSRC is not visible, and is not what the
  cert asks.
- Failure message names each SSRC seen and its packet count.

Rejected: making `ssrc_stable` call-wide (changes its meaning in existing
scenarios); comparing per-step SSRC sets in the runner (misses packets between
steps).

### 2. `cn=true`

A participant attribute. sipmaid adds CN to the descriptions that participant
sends, after diago renders them, the way `withRTCPMux` (`diago.go:6036`) adds
`a=rtcp-mux`. CN never enters diago's codec list.

- Offer: PT 13 appended to the audio `m=` formats, after the audio codecs and
  before `telephone-event`, with `a=rtpmap:13 CN/8000`.
- Answer: the same, only when the offer's audio section carries CN (PT 13, or a
  dynamic PT whose rtpmap names `CN/8000`; a dynamic CN keeps the offer's PT).
- `@sdp.codec` naming CN keeps it; `@sdp.codec` without CN on a `cn=true`
  participant removes it, as for any codec. The CN edit runs before the codec
  filter in `buildLocalSDPFor`, and on every path that renders a local
  description (initial offer and answer, re-INVITE and UPDATE offers and
  answers, the kept-key renders in `key_continuity.go`), and on the second
  fork render `media_exchange.go:122` compares against with `sameAudio`, so
  both sides of that comparison carry the edit.
- Receive: a PT 13 packet reaches sipmaid's RTP observer even though diago
  does not know the PT (`rtp_observer.go:50-54`), so `cn_present` counts it.
  sipmaid's recorder already skips it (`media.go:164`).
- Why outside diago: diago's `CodecAudioFromList` skips only
  `telephone-event`, so a CN-first peer list would make CN the audio codec;
  diago's common-codec intersection compares whole `Codec` structs, so a
  local CN entry does not match a parsed remote one; diago's generic rtpmap
  writes `CN/8000/<channels>`.
- `@media.send_cn` sends only on a call that negotiated CN, on the negotiated
  CN payload type (13, or the offer's dynamic PT), not the fixed
  `cnPayloadType` (`comfort_noise.go:119`). `validate` requires `cn=true`
  on a participant that sends CN. `e2e/tests/dut-comfort-noise.md` gains
  `cn=true` and its stale v0.28 note goes. The `comfort_noise.go` bypass of
  `RTPSession.WriteRTP` stays: the unknown-PT `rtcpMU` leak is still in diago
  v0.32.2 (`rtp_session.go:406-420`).
- `CommittedCodecs()` (`call.go:422`) lists CN only when the committed
  descriptions both carry it, so `rtp_codec=` and reports do not show an
  unnegotiated CN.
- Default off: offering CN everywhere would make FreeSWITCH send CN in
  silence on existing scenarios.

### 3. `%% @session.refresh answer`

A test-level annotation. While it is set, a controlled participant answers an
in-dialog request that only refreshes the session with a 200 OK that no step
scripts. The request goes through the handler's normal FSM, ownership and SDP
role handling; it is kept away from steps (Dispatch, below), and its response
comes from sipmaid instead of the scenario.

**Answer path.** `sendResponse` is split at `waitForPendingTx`
(`diago.go:3784`): the part after it becomes `respondTo(c, pt, txKey, step)`,
which a scripted step reaches through `sendResponse` and the auto responder
calls directly with the transaction it claimed. The auto step carries only
`StatusCode: 200`, reason `OK` and `Auto`; it needs no dialog scope, ordinal
or pairing because the transaction is already chosen. From there the 200 is
built exactly as for a scripted `UAS->>DUT: 200 OK`. Offer/answer state, the
media exchange and its commit at the ACK, the kept SDES key, direction (a
refresh during a hold answers on hold), PRACK/UPDATE rules, glare handling and
ACK routing are the existing ones. The only new state is the outbound-offer
counter below.

**Which requests.** In `blockingHandler`, before `applyInboundSDPRole`
(`diago.go:1199`) and `EnterUpdate` (`1311`) change them, the handler takes a
snapshot of the dialog's phase, update owner, `OfferState` and committed
remote origin, together with the outbound-offer counter, under the dialog's
offer lock. It holds that lock until the request's own role and ownership
transition has run, so no outbound offer can start in between. A request
qualifies when all hold:

- method is INVITE (re-INVITE) or UPDATE, on a confirmed dialog;
- in the snapshot, the dialog had no update owner (`RoleNone`), `OfferNone`,
  and a zero outbound-offer counter (below);
- the request's SDP role came out `SDPRoleOffer` with a body, or it is an
  UPDATE without a body;
- with a body, its `o=` session id and version equal those of the remote
  description the dialog's media session last committed (RFC 3264 §8: an
  unchanged version is an unchanged description). With none recorded, the
  request is not a refresh.

The `o=` rule is what keeps a scripted re-INVITE from the DUT (a hold, a codec
change, each with a new version) away from the auto responder.

Anything else is published as today and left to the scenario. A request that
reuses `o=` with a changed body is a DUT fault under §8; it is still answered
correctly, because the answer goes through the normal negotiation, not a
replay.

**Outbound offers in flight.** `fireOnSent` sets the outbound re-INVITE owner
only after the request is written (`diago.go:3096-3101`), an outbound UPDATE
sets none, and `OfferState` changes after `buildForkOffer`
(`diago.go:2187`, `2290`). A per-dialog counter closes that window: it is
incremented before an outbound INVITE, UPDATE or PRACK that carries an offer
is built and decremented when that transaction ends (final response, timeout
or send failure). A counter has no owner, so a displaced or crossing request
cannot clear another's entry. The handler reads it under the same lock.

**Dispatch.** A qualifying request is not published to `pendingTx`, not queued
on `incoming` and not recorded by `noteInbound`, so no `Expect`, no response
step and no per-dialog request ordinal (`inboundIn`, `call.go:283`) ever counts
it: the runner numbers only scripted requests, and an auto request in
`inboundOrder` would shift every later ordinal. The handler starts one
goroutine that calls `respondTo` with the transaction. For scripted steps,
`waitForPendingTx` and the removal from `pendingTx` become one operation under
`c.mu`, closing the gap between them (`diago.go:4463-4491`, `3789-3796`).

**Session timer.** sipmaid does not support RFC 4028 (no `timer` in
`Supported`). The 200 carries no `Session-Expires` and no `Require: timer`.
RFC 4028 §7.2 covers this case ("the UAS doesn't support the session timer
extension"): the UAC, which asked for the timer, keeps refreshing. When
FreeSWITCH is the UAS and sipmaid's INVITE did not list `timer`, FreeSWITCH
has to be the refresher itself (§9), so its refreshes also arrive as in-dialog
requests here.

**Audit and report.** The handler logs the request with `Auto` set (it
classifies before it appends). `respondTo` logs the 200 with `Auto` from the
step it was given, and `OnAck` marks the ACK `Auto` from a flag on its
`inviteAckRouting` entry. The message audit drops `Auto` entries before its
count check, as it drops `Retransmit`. The report lists each auto-answered
refresh (endpoint, method, CSeq, time).

Rejected: scripting each refresh as a step (a media step does not read inbound
messages, so a refresh arriving mid-window waits until FreeSWITCH times it
out); a separate answer path with its own offer reservation and stored wire
descriptions (v2-v3: it duplicated offer/answer state the existing path keeps,
and missed PRACK offers, reliable-18x commits, delayed offers and glare
ownership); suppressing timers by negotiation (a UAS cannot raise
`Session-Expires` above the request, and inbound FreeSWITCH is the UAC).

## Testing

- Unit: SSRC set tracking and the `ssrc_constant` evaluation (one SSRC, two,
  zero SSRC, none received); CN SDP edit for offer, answer with and without CN
  in the offer, dynamic-PT CN, `@sdp.codec` interplay; refresh classification
  rules above, including a request during an outbound re-INVITE (counter
  held), during an inbound re-INVITE, and a changed `o=`.
- Runner loopback (`pkg/runner`, its port range): an SSRC change between two
  media steps fails `ssrc_constant` and passes `ssrc_stable` in each step; a CN
  offer answered with and without CN; a controlled peer sends a refresh
  re-INVITE and a bodyless UPDATE mid-window and the opted-in endpoint answers
  both while media continues and the audit passes; a refresh during an
  `a=inactive` hold answers inactive and SRTCP keeps the call's key; a
  changed-SDP re-INVITE is not auto-answered and a step answers it; a peer
  sending PT 13 to a `cn=true` endpoint passes `cn_present`.
- `tests/*.md`: one scenario per feature, run by `TestScenarios`.
- Compose DUT: CN offer through OpenSIPS/rtpengine. The compose DUT does not
  generate session refreshes; PEE's FreeSWITCH is the first real refresher.

## Phases

1. `cn=true`: SDP edit on every render path, answer rule, `send_cn` gate, `CommittedCodecs`, `dut-comfort-noise.md`, scenario.
2. `ssrc_constant`: transport SSRC set, check, validator enablement, scenario.
3. `@session.refresh answer`: `respondTo` split, atomic claim for steps, offer lock and outbound-offer counter, pre-role snapshot and qualification, `Auto` on log and ACK route, audit, report, scenario.
4. README and AGENTS.md, tag.

## Decisions

- Opt-in for all three: existing scenarios keep their wire behavior.
- New check name `ssrc_constant`; `ssrc_stable` keeps its per-step meaning.

<<<<<<< ssrc-enablement
||| codex [gap] v1 said the validator enables tracking; `run.go:484` enables `TrackRTP` for `rtp_continuous` only, and `validate.go:627` rejects WebRTC and benchmarks for `rtp_continuous` only.
||| claude [accept] Verified both lines. v2 extends both to `ssrc_constant`.
=======
Superseded by v4 (refresh-v3-machinery): the auto 200 uses the existing response path.
>>>>>>> refresh-ack

<<<<<<< refresh-timer-v2
||| codex [reject] v2's "no Session-Expires" is not RFC 4028 §9 behavior: §9 says the UAS copies Session-Expires into the 2xx and sets `refresher`.
||| claude [reject] §9 is the behavior of a UAS that supports the extension. §7.2 defines the 2xx from a UAS that does not ("This will happen when the UAS doesn't support the session timer extension"); the UAC then refreshes itself. sipmaid does not list `timer`, so §7.2 applies. Citation in v3 corrected from §9 to §7.2.
=======
No session timer headers in the auto 200 (RFC 4028 §7.2).
>>>>>>> refresh-timer-v2

<<<<<<< refresh-v3-machinery
||| codex [gap] v3: PRACK offers bypass the reservation; reliable 18x and PRACK answers are missed commit points; a plain flag loses ownership across glare and inbound CSeq takeover (`diago.go:2985`, `4322`); delayed offers need the 2xx's final stamped bytes until the ACK (`media_exchange.go:131`).
||| claude [edit] All four follow from v2-v3 building a second offer/answer state beside the existing one. v4 drops it: the auto 200 goes through `sendResponse` like a scripted step, which already handles PRACK, reliable 18x, delayed offers and glare. What remains new is the qualification guard (existing `UpdateOwner`, `OfferState`, plus an ownerless outbound-offer counter) and the `auto` routing.
=======
v4: synthesized response step on the existing path; no separate reservation or stored descriptions.
>>>>>>> refresh-v3-machinery

<<<<<<< refresh-v4
||| codex [gap] v4: `sendResponse` cannot answer a transaction it must skip (`diago.go:3784`), and a synthesized step routed through it needs full pairing (`4440`, `3798`); the guard read after `applyInboundSDPRole` (`1199`) and `EnterUpdate` (`1311`) sees this request's own offer and ownership, so every refresh fails it; `noteInbound` (`1414`) counts auto requests and shifts later scripted ordinals (`call.go:283`).
||| codex [accept] The held SDES answer path holds: the kept exchange answers `a=inactive` with `a=inactive` on the committed key.
||| claude [accept] All four verified against the lines cited. v5 splits `respondTo` out of `sendResponse`, snapshots the guard state before the role and ownership transition under the offer lock, and keeps auto requests out of `pendingTx`, `incoming` and `noteInbound`.
=======
v5: auto responder calls `respondTo` with its own transaction; guard from a pre-role snapshot; auto requests invisible to steps and ordinals.
>>>>>>> refresh-v4

<<<<<<< ssrc-scope
||| codex [gap] Phase 2: `call.go` returns the transport-wide set, and `SetDialog` only switches the dialog manager, so a second `@dialog` call carries the first call's SSRC; and the runner reads the live set at evaluation, after the step ended.
||| claude [accept] Verified: `Diago` holds one `currentCall` (`diago.go:850`), `SetDialog` changes `dialogs` only (`diago.go:5189`), and the UAC applies a remote description only before RTP arms (`diago.go:4684`). v5's "a transfer's new dialog has its own transport" was wrong. No scenario runs media on two dialogs of one participant; `validate` now rejects that case for `ssrc_constant`, and the runner snapshots the set in `takeContinuity`.
=======
`ssrc_constant` covers the participant's one media stream, snapshotted at the end of the asserting step; multi-dialog participants rejected.
>>>>>>> ssrc-scope

<<<<<<< refresh-offer-scope
||| claude [edit] Phase 3: the outbound-offer counter is per call, not per dialog as v5 wrote.
||| codex [gap] Round 3: an offer outstanding on dialog A makes a refresh on independent dialog B go to the scenario; key the counter by `*dialog.State`.
||| claude [reject] An endpoint has one media owner per call and one pending exchange (`c.media.pending`); the auto 200 answers through it (`buildLocalSDPFor` -> `answerExchange`). A refresh on B auto-answered while A's offer is open would negotiate against A's exchange. Per call, B's refresh goes to the scenario and fails visibly. No scenario runs media on two dialogs of one participant (see ssrc-scope).
=======
Outbound-offer counter per call: offers share the call's one media exchange.
>>>>>>> refresh-offer-scope
