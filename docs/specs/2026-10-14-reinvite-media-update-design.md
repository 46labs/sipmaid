# Re-INVITE media update

Status: Implemented in `be6af00` (#36, v0.1.46). v3 (Codex reviews 1 and 2 applied).

## Goal

Apply mid-dialog SDP to the running media session. Today no SDP received
after the dialog's first ACK reaches media, in either direction, so a
re-INVITE that moves the remote address or codec leaves RTP on the old
values. The driving case is PEE #1007 scenario 5 (bodyless re-INVITE: offer in
the 200, answer in the ACK, audio continues). A follow-on spec builds
mediabridge ICE restart (RFC 8839 §7.5) on the same owner; WebRTC legs are not
part of this one.

## Current behavior

| Site | Message | Why a re-INVITE body is not applied |
|---|---|---|
| `blockingHandler` (`diago.go:1057`) | inbound INVITE offer | gated on `rtpSess == nil && !hasToTag(req)` |
| `matchMsg` (`diago.go:3937`) | INVITE 18x/2xx | gated on `rtpSess == nil` |
| `OnAck` (`diago.go:1393`) | inbound ACK answer | not gated, but ACK routing is published only for a 2xx to an initial INVITE (`diago.go:3506`), so a re-INVITE ACK has no `ackDialog` |

The `rtpSess` gates exist because `MonitorBackground`, started by `initRTP`,
reads `MediaSession.Raddr` for the session's life, and `SetRemoteAddr` writes
it. After the first ACK, received bodies are latched into `negotiatedSDP` for
assertions only.

The send side already works: `SetDelayedOfferOut` runs for every INVITE,
re-INVITEs included (`diago.go:1679`), and the UAS builds an offer for a 2xx to
a bodyless INVITE (`sendResponse`, role `SDPRoleOffer`).

## Upstream lifecycle

diago v0.31 added the update path its own `DialogMedia` uses
(`dialog_media.go:249-285`):

1. `msess := current.Fork()`: shares the RTP and RTCP connections; copies
   `Codecs`, `Mode`, raw SDP and session id/version.
2. `msess.RemoteSDP(sdp)` on the fork. The running session is not touched.
3. `old.MonitorClose()`: stops the RTCP monitor and waits for its goroutines.
4. `rtpSess := old.Fork(msess)`: keeps stats and RTCP callbacks, resets clock
   state on a sample-rate change.
5. `rtpSess.MonitorBackground()`.
6. `reader.UpdateRTPSession(rtpSess)`, `writer.UpdateRTPSession(rtpSess)`.

The running session is never written, and the old monitor exits before the
new one starts, so the `Raddr` race is gone by construction.

`Fork` does not carry `Raddr`, the negotiated direction, `filterCodecs`, or any
SRTP state (`SecureRTP`, `SRTPAlg`, SRTP contexts) (`media_session.go:295`).
Raddr and direction come back from `RemoteSDP` on the fork. SRTP does not.

<<<<<<< SRTP calls
||| codex [gap] Fork drops SRTP state; without a diago patch, SDES/DTLS media updates need another preservation mechanism or must be excluded.
||| claude [recommend] Exclude: on a call with SRTP negotiated, a re-INVITE keeps today's behavior (latched, not applied) and logs that it did. PEE #1007 scenarios are plain RTP. SDES re-keying is its own change.
=======
SRTP calls keep today's behavior.
>>>>>>> SRTP calls

## Design

### One owner per call

A `mediaOwner` goroutine per call owns every media mutation: arm, fork,
apply, commit, abort, stop, and `inboundSDP` (today under `mediaMu`). Other
goroutines send requests over a channel and wait for the reply. `mediaMu` goes
away: `LocalSDP` and `RemoteSDP` run on the owner, one at a time. `sendMu`
stays: it serializes RTP writers.

The owner publishes an immutable `mediaView` (media session, RTP session,
reader, writer) through an `atomic.Pointer`. Accessors (`RTPSession`,
`NegotiatedCodec`, `RTPReady`) load the view.

### Stable packet path

Long-lived consumers (`PlayAudio`, DTMF, recording, media collectors) hold a
reader or writer across a loop. The packet reader and
writer are built once on an `rtpPath`: a synchronized indirection that holds
the observer (when installed) and the current `*media.RTPSession`, swapped by
the owner under its lock. A commit with the same codec only re-points
`rtpPath`; consumers keep their reader and writer.

A codec change also needs the writer's codec and clock reset, which diago
exposes only through `UpdateRTPSession`, and that call bypasses `rtpPath`. On a
codec change the owner builds a new writer on `rtpPath` and publishes it in
the view. A new writer only changes packetization and payload type, not the
payload bytes: `playWAVToRTP` builds its PCM encoder once
(`media.go:33`). Writer loops check the view's codec per frame, under
`sendMu`, and rebuild the encoder and writer when it changed, so PCMU bytes
never go out labeled PCMA. The reader needs nothing: `RTPSession.ReadRTP`
resolves the codec per packet from the session's codec list.

The CN loop stays off `rtpPath`. It writes PT 13 to the `MediaSession`
directly and notifies the observer itself (`comfort_noise.go:125`), because
diago's `RTPSession.WriteRTP` returns on a payload type outside the session's
codecs while still holding `rtcpMU` (`rtp_session.go:406`), which would
deadlock the next writer. It loads the media session from the view per emit.
The lock leak is an upstream bug to report, not to patch.

### Exchanges

The owner holds at most one pending exchange, keyed by (dialog, INVITE
CSeq). The exchange carries its own fork and the remote offer it answers, so
the answer for an exchange never reads another exchange's offer
(`inboundSDP`, keyed by dialog only, is replaced for re-INVITEs). A second
INVITE exchange while one is pending gets no fork: it proceeds as signaling
only and the owner logs it. Scenario 8 sends exactly this, and the DUT refuses
it.

The fork's local side must match what went on the wire. `buildLocalSDP` edits
`LocalSDP` after generation (`advertiseSDPOrigin`, `applySDP` for `@sdp.*`,
WebRTC decoration; `diago.go:5201`). The owner compares the final wire SDP's
audio section with the fork's `LocalSDP` after the origin rewrite; when they
differ in codecs, direction, address or port, the exchange gets no fork. That
covers `@body`, `@body.file`, a non-`generated` multipart part, and `@sdp.*`
edits. `@sdp.direction` is the exception since 2026-10-15
(`2026-10-15-teams-cert-gaps-design.md`, G7): the fork renders that
direction, so a hold re-INVITE forks and commits like any other. Scenario 7's G.729 offer
is such a body; it is refused with 488, and media continues unchanged, which is
the check.

Commit points follow RFC 3264 §§5-6: a side switches to the new session once
it has both offer and answer, and the answerer is media-ready when it sends
the answer.

| Exchange | Fork created | Commit | Drop the fork |
|---|---|---|---|
| We send re-INVITE with offer | at send, offer from the fork | valid 2xx answer received and applied | non-2xx final; answer fails `RemoteSDP` |
| We send bodyless re-INVITE | 2xx offer received, `RemoteSDP` on the fork | ACK carrying the fork's answer written | ACK sent under `@sdp.mode none` (no answer exists) |
| We receive re-INVITE with offer | at receipt, `RemoteSDP` on the fork | 2xx answer sent | we send a non-2xx final |
| We receive bodyless re-INVITE | 2xx sent, offer from the fork | ACK answer received and applied | ACK without an answer; answer fails `RemoteSDP` |

Dropping the fork leaves the running session as it was. Dialog consequences
are not the owner's: 408, 481 or timeout end the dialog through the existing
FSM, and a missing or bodyless ACK is followed by whatever BYE the scenario
scripts or the DUT sends (RFC 3261 §13.3.1.4, §14.1).

The initial INVITE uses the same owner with no running session: its commit
arms RTP (`initRTP`), replacing the two `rtpSess` gates. Reliable 18x and PRACK
answers in an early dialog keep their current handling, moved onto the owner
unchanged.

The re-INVITE ACK reaches the owner through new ACK routing for a 2xx sent in
`PhaseUpdating`, keyed like the initial-INVITE routing by (Call-ID, CSeq,
To-tag), and published before `tx.Respond` for the same reason the initial
routing is (`diago.go:3498`): on loopback the ACK can arrive before `Respond`
returns.

### Commit failure

`MonitorClose` marks the old RTP session closed and stops its ticker before
it can return an error (`rtp_session.go:199`), so after it is called the old
session cannot be resumed. If `MonitorClose` errors, or the new session's
`MonitorBackground` fails, the owner still publishes the new
session (RTP flows; RTCP monitoring is lost), records the error on the call,
and the next media step on that call fails with it. Nothing claims the old
session is still running.

### Stop

`Stop` sends the owner a stop request; the owner closes the RTP session and
media session and exits. An ACK or response that reaches the owner after stop
gets an error reply and is logged, not applied.

### Scope

<<<<<<< UPDATE offers
||| claude [question] UPDATE and PRACK offers after the first ACK fit the same owner (fork keyed by the UPDATE transaction, commit on its 2xx). Include them, or keep this to INVITE?
||| claude [edit] INVITE only. The scope is the gaps PEE #1007 needs; no scenario sends an offer in UPDATE or PRACK after the first ACK.
=======
INVITE only. UPDATE and PRACK offers after the first ACK keep today's behavior.
>>>>>>> UPDATE offers

Out of scope:
- WebRTC legs: a re-INVITE on `media=webrtc` keeps today's behavior.
- SRTP calls (see above).
- Media on a two-party scenario through the runner (existing out-of-scope
  item in the delayed-offer spec). Media proof is in Go integration tests and
  on the compose DUT.

## Tests

- Owner unit tests, table-driven over the exchange table: each commit and
  drop path, second exchange while pending (its offer does not reach the
  first exchange's answer), non-generated and `@sdp`-edited bodies, both
  commit failures, request after stop.
- ACK-before-`Respond`-returns on loopback for a re-INVITE 2xx.
- Integration, two `Diago` endpoints on loopback, `-race`:
  - Bodyless re-INVITE from the UAC after audio flows. The UAS offers an `m=`
    port that belongs to a loopback UDP relay in the test; after the ACK, audio
    arrives through the relay in both directions.
  - Re-INVITE with an offer, in both directions, same relay check.
  - PCMU to PCMA re-INVITE during playback: payload type on the wire changes
    mid-playback, the payload decodes as PCMA, audio verifies on both sides.
  - CN enabled across a commit: PT 13 keeps flowing, no writer blocks.
  - Re-INVITE refused with 488: audio continues on the original path.
- Compose DUT: `e2e/tests/dut-reinvite-delayed-offer.md`, bodyless re-INVITE
  through OpenSIPS and rtpengine, `@media.verify both` after the ACK.
- PEE scenario 5, added to PEE after the tag.

## Phases

1. B1: `mediaOwner`, `mediaView`, `rtpPath`; move `initRTP`, the apply sites,
   `inboundSDP`, `Stop`, accessors and long-lived consumers onto them. No
   behavior change: the full suite and the compose e2e pass unchanged.
2. B2: re-INVITE with SDP, both directions: forks, commit, drop, codec
   change, commit failure.
3. B3: bodyless re-INVITE, both directions, including ACK routing for a 2xx
   sent in `PhaseUpdating`.
4. B4: compose DUT anchors delayed offers (2xx offer to `rtpengine_offer`,
   the ACK's answer to `rtpengine_answer`, SDP in any other ACK stripped);
   `dut-reinvite-delayed-offer.md`, `dut-ack-sdp-stripped.md`,
   `dut-delayed-offer-early-media.md`, anchoring
   asserts on `dut-delayed-offer.md`; README and AGENTS.md.

## Decisions

- Use diago's fork lifecycle; no diago patch. Upstream patching was tried and
  is not manageable.
- One goroutine owns media mutation per call; readers load an atomic view and
  a stable packet path. Follows the single-owner rule over locks around diago.
- Commit when this side holds both offer and answer; the answerer commits on
  sending the answer.
- An exchange whose wire SDP the owner did not generate gets no fork.
- SRTP calls and WebRTC legs are excluded: `Fork` drops SRTP state and no
  PEE #1007 scenario uses SRTP.
- INVITE only: no PEE #1007 scenario offers in UPDATE or PRACK after the
  first ACK.
- An exchange is keyed by (dialog, CSeq, direction): CSeq numbers count per
  direction, so a crossing INVITE with the same number is another exchange.
- SDP in an ACK answers only the offer its own 2xx carried, recorded per
  dialog (`OfferIn2xx`). Every ACK-side decision checks it; an UPDATE's
  open offer is never settled by an ACK.
- A response repeated byte for byte is a retransmission whatever the step:
  a peer resends a 2xx until the ACK, and the observer sees every copy.
- The compose DUT did not anchor delayed offers (the 2xx offer went to
  `rtpengine_answer`, the ACK was relayed raw); media flowed direct on
  loopback, so `dut-delayed-offer` passed without proving anchoring. Fixed
  in the compose config following PEE #1007's semantics; scenarios assert an
  rtpengine port. PEE #1007 already handles it (`NEG_REPLY_OFFER`,
  `NEG_ACK`); PEE main does not.
- SDP in an unreliable 18x is a preview (RFC 6337 §3.1.1) and moves no
  offer/answer state on receipt, as it already did on sending. Found by the
  DUT early-media scenario: the preview made a delayed offer's 2xx offer
  Invalid (no ACK answer), and made a re-INVITE's 2xx answer commit
  nothing.
- An ACK retransmission is not testable from sipmaid (`@retransmit` refuses
  ACK by design); the DUT relies on rtpengine treating a repeated answer as
  the same request.
