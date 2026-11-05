# SDP late-negotiation coverage for PEE #1007

Status: Implemented in `be6af00` (#36, v0.1.46). v2 (Codex review 1 applied).

## Goal

PEE #1007 (`fix/sdp-late-negotiation`) changes how OpenSIPS handles SDP that is
not in the request: delayed offers, re-INVITE collisions, rollback, teardown.
Its only end-to-end coverage is 12 SIPp scenarios in siptest #27. sipmaid
replaces them. This spec closes the sipmaid gaps those scenarios need; the
scenarios themselves are written in PEE.

## Constraints

- The compose DUT (`e2e/`) stays isolated to sipmaid. It proves sipmaid
  features, not PEE behavior.
- Every sipmaid feature is proven in sipmaid alone (unit, loopback
  integration, compose DUT) before the tag. The 12 PEE scenarios live in PEE
  `e2e/sip/tests/`, written after sipmaid is tagged with the module bump,
  built from steps already proven here. Running them on Kind is not a
  sipmaid phase. They use `@setup.run pee.provision`, `{dut_unprotected}`, and the
  existing `codec-allow-ingress` (PCMU) and `codec-reject-ingress` (opus)
  modes.
- No SIPp. No `time.Sleep` in tests. `go test -race ./...` and golangci-lint
  before each review.
- No diago patching. Gap B uses the fork API shipped in diago v0.31
  (`MediaSession.Fork`, `RTPSession.Fork`, `RTPSession.MonitorClose`),
  available since phase 0 moved to v0.32.2.

## Scenario map

What each siptest scenario needs from sipmaid. "Authorable" means existing
syntax expresses it; phase 1 proves that on a two-party scenario before PEE
uses it.

| # | Scenario | sipmaid need |
|---|---|---|
| 1 | late_offer | Authorable: `@sdp.mode delayed`, `@assert.body contains c=IN IP4 {mb_ip}` |
| 2 | late_offer_codec_allowed | Authorable: generated PCMU answer in the ACK, `codec-allow-ingress` |
| 3 | late_offer_codec_denied | Authorable: `codec-reject-ingress`, ACK answers PCMU, `DUT->>UAC: BYE` |
| 4 | late_offer_no_answer | Gap A |
| 5 | reinvite_no_sdp | Gap B (separate spec) |
| 6 | reinvite_cancel | Check: CANCEL of an in-dialog INVITE (`pendingInvites` is keyed per dialog and set on every INVITE) |
| 7 | reinvite_rejected | Authorable: `@body.file` G.729-only offer, expect 488, second re-INVITE, `c=` check |
| 8 | reinvite_overlap | Check: hold back the ACK to CSeq 2's 200, second re-INVITE (CSeq 3), `@assert.header Retry-After format ^([0-9]\|10)$` (`matches` is a glob, `header.go:46`), ACK the 500, then the held ACK, then CSeq 4 admitted |
| 9 | update_during_reinvite | Check: UPDATE with an offer while the re-INVITE is open. `@allow_illegal` only bypasses UPDATE before the first 1xx (`diago.go:1641`), so it is not needed |
| 10 | reinvite_retransmit | Gap C |
| 11 | require_100rel | Authorable: `@header Require: 100rel`, expect 420, `@assert.header Unsupported contains 100rel` |
| 12 | reliable_183_unsolicited | Gap D: `@reliable` requires `reliable100rel` and the peer's `Supported`/`Require: 100rel` (`diago.go:2888`); FreeSWITCH's INVITE offers neither |

The `c=` checks use `@assert.body contains` with a setup variable. Assertion
values resolve `{var}` (`runner.go:1320`), so no SDP connection assertion is
needed. Scenarios 6 and 7 compare against the mediabridge address rather than
against an earlier message, which is what siptest checks too.

## Gap A: ACK without the answer

Today an outbound ACK attaches the generated answer whenever the dialog holds
the delayed-offer latch (`diago.go:1904`). `@sdp.mode delayed` on a step already
sets `wantSDP = false` for any method (`diago.go:1913`), so it suppresses the
answer on an ACK too. An empty `@body` does not: the parser cannot tell it from
an absent one.

<<<<<<< Gap A annotation
||| claude [recommend] Add `@sdp.mode none`: suppress SDP generation on this step. Same code path as `delayed` in the send path, but it reads correctly on an ACK, where nothing later carries the SDP. `delayed` stays valid on any step.
||| claude [question] Or document `@sdp.mode delayed` on an ACK and add nothing.
||| claude [edit] Implementation review: on an INVITE `none` would arm RTP on the later bodyless ACK, and a WebRTC leg arms RTP from its handshake regardless. Restricted to ACK steps from non-WebRTC participants.
=======
`@sdp.mode none` suppresses SDP generation on an ACK. Validation rejects it
on any other method, from a `media=webrtc` participant, and combined with a
generated SDP part, as it does for `delayed`. `delayed` on that ACK behaves
the same.
>>>>>>> Gap A annotation

Dialog state: an outbound ACK that leaves `OfferRemote` unanswered logs
`EventOfferUnanswered` on the dialog and leaves `OfferState` as is. Nothing
reads `OfferState` after the ACK except the next O/A message, and the call is
expected to end. The UAC applied the 200's offer, so `Raddr` is set and
`initRTP` would arm RTP for an offer this side never answered. The ACK path
skips `initRTP` when it suppressed the answer.

Tests:
- Unit: outbound ACK under `@sdp.mode none` is bodyless with the latch set;
  `EventOfferUnanswered` logged; no RTP session.
- Two-party scenario `tests/delayed-offer-no-answer.md`: bodyless ACK, the UAS
  sends BYE, UAC answers 200.
- Compose DUT `e2e/tests/dut-delayed-offer-no-answer.md`: the DUT forwards the
  bodyless ACK (`@assert.body.content equals` on the UAS side).

## Gap C: exact request retransmission

A step annotation re-sends the request it follows, byte for byte: same Via
branch, CSeq, Call-ID, tags and body.

```
UAC->>DUT: INVITE
%% @retransmit delay=1ms
```

`@retransmit [count=N] [delay=D]` is post-step, like `@reliable`. `count`
defaults to 1, `delay` to 1ms and applies before each copy. Valid on outbound
requests other than ACK and CANCEL.

Send side: after `TransactionRequest` returns, the endpoint writes a clone of
the sent `*sip.Request` with `d.client.WriteRequest`, the path the 2xx ACK
already uses (`diago.go:2056`). That skips the client transaction, so sipgo
neither absorbs the copy nor opens a second transaction. The copy goes through
`captureSIPMessage` and into `msgLog` with a new `LoggedMessage.Retransmit`
flag; the audit (`runner.go:371`, which compares log lengths today) skips
flagged entries.

Responses: a stateful DUT answers an absorbed copy by repeating its last
provisional. `observeMessage` feeds both 100s into the original branch's
channel. On a branch with `@retransmit`, a provisional whose serialized bytes
equal one already delivered on that branch is dropped before the step matcher
and logged as a retransmit. Byte equality, not status and CSeq: two reliable
183s share both and differ in RSeq and body. A 491 or 500 is not identical to anything delivered, so it still
reaches the steps and fails the scenario, which is what siptest checks.

Far end: `@assert.copies N` on a receive step counts arrivals of that request's
(top Via branch, CSeq, method) at the transport layer, before sipgo's server
transaction absorbs them. It needs a request branch in `observeMessage`, which
handles responses only today. A DUT that forwards the copy statelessly keeps
the branch and is counted; one that opens a new transaction delivers a second
INVITE to the handler, which the audit already fails.

Touches: `types.Step` (retransmit count and delay, expected copies), the
parser, validation (outbound request, not ACK or CANCEL; `@assert.copies` on a
receive step), a per-endpoint transport-arrival registry, `LoggedMessage`, the
audit, and the report.

Tests:
- Unit: the copy is byte-identical to the original; the transaction sees one
  request; a duplicate 100 is dropped once and a differing response is not.
- Integration, two endpoints, no DUT: `@retransmit` on the UAC, `@assert.copies 2`
  on the UAS (no proxy in between, so both arrive), one 200.
- Compose DUT `e2e/tests/dut-reinvite-retransmit.md`: OpenSIPS absorbs the
  copy, `@assert.copies 1` at the UAS.

## Gap D: unsolicited reliable provisional

Scenario 12's far end sends a reliable 183 to an INVITE that offered no
`100rel`. `sendResponse` makes a 1xx reliable only when the participant sets
`reliable100rel` and the INVITE carries `Supported` or `Require: 100rel`
(`reliableProvisionalAllowed`, `diago.go:2888`); otherwise it drops RSeq,
`Require` and the SDP. `@allow_illegal` on a `@reliable` step skips the peer
check, so the 183 goes out with RSeq, `Require: 100rel` and SDP. The PRACK
that comes back is matched as today.

Tests: unit for the header and body set with and without `@allow_illegal`;
a two-party scenario where the UAC does not advertise `100rel`, the UAS sends
the reliable 183, the UAC PRACKs.

## Gap B

Separate spec: `docs/specs/2026-10-14-reinvite-media-update-design.md`. A
re-INVITE with or without SDP updates the running media session through the
diago fork lifecycle, owned by one goroutine per call.

## Out of scope

- Crossing re-INVITEs (glare). Needs Mermaid `par` blocks; siptest does not
  cover it.
- Bypass trunk groups. PEE-side provisioning; stretch goal in the PEE work.
- The OpenSIPS log and ng-wire checks siptest adds for scenarios 7 and 10
  (rollback log line, one offer per CSeq). Not visible to endpoints; PEE-side.

## Phases

0. Dependency refresh: Go 1.27.2, diago v0.32.2, sipgo v1.6.0, nix dev shell.
   Done, `a955f7c`.
1. Authorability check: two-party scenarios in `tests/` for 6, 8, 9 and 11
   (scripted UAS responses, including 500 with Retry-After), plus Gap D for
   12. Fix what fails on the sipmaid side.
2. Gap A: `@sdp.mode none`, unanswered-offer state, tests.
3. Gap C: `@retransmit`, provisional dedupe, `@assert.copies`, tests.
4. Gap B, per its spec (phases B1 to B4).
5. Tag sipmaid. Bump the module in PEE and add scenarios 1 to 12 to PEE
   `e2e/sip/tests/`, each built from steps proven in sipmaid.

## Decisions

- Scenarios live in PEE, not sipmaid: only PEE's harness can provision the
  Kind DUT and its trunk groups.
- No SDP connection assertion: `@assert.body contains` with a resolved setup
  variable expresses the `c=` check.
- Retransmission bypasses the client transaction with `WriteRequest`, the same
  path the 2xx ACK uses.
- `@sdp.mode none` over reusing `delayed` on an ACK: on an ACK nothing later
  carries the SDP, so `delayed` misdescribes the step.
- `none` is ACK-only: an INVITE withholding its offer is `delayed`, and
  `none` there would leave the later ACK arming RTP.
