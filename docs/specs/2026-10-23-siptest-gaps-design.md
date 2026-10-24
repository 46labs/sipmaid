# siptest gaps: what sipmaid cannot express yet

Status: Implemented, 2026-10-23, on `feat/siptest-gaps` (one commit per phase, then a 4-band pass). v1 reviewed by Codex (10 findings, all accepted); every phase Codex-reviewed to clean, ICE in six rounds.

## Goal

PEE issue 46labs/pee#1198 lists the siptest scenarios with no sipmaid
equivalent. Most need only new PEE scenarios. Five need sipmaid to express
a check or an action it cannot today:

1. A response's reason phrase (`603 Network Blocked`, `603 Do Not Originate`).
   The runner compares the status code only (`pkg/runner/runner.go:672`).
2. A token missing from a header list (`refer` not in `Allow-Events`,
   `100rel` not in `Supported`). Header `absent` tests the whole header.
3. An RTCP round trip: a received report that echoes an SR this endpoint
   sent. `rtcp_present` and `rtcp_sr_present` pass with RTCP flowing one way,
   which is how the go-mediabridge one-way RTCP bug went unseen.
4. An action in the middle of a call (siptest turns `refer_enabled` off
   mid-call). Setup hooks run before a scenario, plan checks between
   scenarios.
5. ICE on a plain RTP call (siptest `ice_term`, `ice_mux_*`). ICE exists only
   inside `media=webrtc`, with DTLS-SRTP.
6. A pause in received RTP. `rtp_continuous` measures relative transit, so a
   sender that stops and resumes with continuous sequence numbers and a
   timestamp advanced by the pause passes it (PEE `cn-fill-carrier-without-cn`).

## Constraints

- No change to the meaning of an existing scenario's assertions. New
  syntax only, or a form `validate` rejects today. One wire change: a
  controlled endpoint sends the reason phrase its step names (section 1).
- Each phase proves itself in sipmaid: unit tests, a loopback scenario with a
  golden file where the runner is involved, the compose DUT where a DUT is.
- sipmaid only. PEE adopts the tag in its own change.

## Design

### 1. Reason phrase

A controlled endpoint sends the reason phrase its response step names
(`UAS->>DUT: 603 Network Blocked`), or the standard phrase when the step
gives only the code. Today it always sends the standard phrase: the parser
keeps the text only in `Step.Label` and `buildResponse` reads `Step.Method`,
empty on a response. siptest's carrier 603+ (`Network Blocked` from a UAS)
needs the phrase on the wire.

`@assert.reason OP VALUE` on a response step checks the reason phrase of
that response, read from the same side as the step's header assertions
(the controlled receiver's last received, else the sender's last sent).
Operators: `equals`, `contains`, `matches`, `format`. On a request step it
fails with "a request has no reason phrase".

The endpoint keeps the last response's reason beside its headers:
`Endpoint.LastReason(sent bool) string`, as `LastRequestURI` does for the
Request-URI. `Mock` reports what `SetLastReason` set.

### 2. Token absent from a header list

A new header operator, `excludes`: `@assert.header NAME excludes TOKEN`
passes when no comma-separated value of `NAME` equals `TOKEN` once its
parameters are dropped (`refer;id=1` reads `refer`), compared exactly, as
`@assert.allow absent` compares methods. A missing header passes. `absent`
keeps its meaning (the header is not there); it accepts a value today and
ignores it, so it cannot be reused without changing what a scenario
asserts.

### 3. RTCP round trip

Media check `rtcp_round_trip`: during the step the participant received an
RTCP report block, in an SR or RR, about its own SSRC whose LSR field
equals the middle 32 bits of the NTP time of an SR it sent (RFC 3550
§6.4.1). The collector records the LSR value of each SR it writes and
counts matching report blocks on read. A one-way leg, where the peer
receives our SR but sends no report, or sends one without LSR, fails.
Single-leg, like `rtcp_sr_present`.

A report echoing our SR comes up to two reporting intervals after the step
starts: diago's next SR, then the peer's next report. A fixed step length
would race the peer's interval, so the runner waits for the event instead:
after a step asserting `rtcp_round_trip`, its collectors keep running until
every asserting participant has seen a round trip, or 15 s from the step's
start (three diago intervals). A passing step stops waiting when the echo
lands; only a failing one spends the ceiling.

### 4. Actions between steps

`%% @action NAME [JSON]` attaches to the step below it, like `@header`, and
runs before that step. `NAME` is a registered `setup.Action`:

```go
type Action interface {
	Act(ctx context.Context, params json.RawMessage, vars *variables.Variables) error
}
```

registered with `sipmaid.RegisterAction` (and `Registry.RegisterAction`).
The params are the raw JSON, as `@setup.params` and `@check` params are;
`vars` is the scenario's variables, never nil. An error fails the step it
attaches to, which stops the scenario as a step failure does.

`validate` has no registry, so it checks only the form. `Run` and plan
preflight reject an unregistered action before setup, as they do an
unregistered hook or check. sipmaid tracks nothing an action changes:
undoing it belongs to the scenario's setup hook teardown (PEE's teardown
already restores trunk groups). A benchmark scenario with an `@action` is
rejected by `validate`: its runners run per call and per side.

### 5. ICE on plain RTP

`ice=true` on a participant with `rtcp_mux=true` and plain RTP media
gives it a full ICE agent (RFC 8445) on its RTP socket: the offer or answer
carries `a=ice-ufrag`, `a=ice-pwd` and host candidates beside `a=rtcp-mux`,
with the audio profile unchanged (`RTP/AVP`). SDES over ICE is out: no
siptest scenario needs it, and the SDES path reads sipmaid's own transport,
which the ICE conns replace. It
takes the controlling role against an `a=ice-lite` peer and when it
offers to a full agent, and the controlled role when it answers a full
agent's offer (RFC 8445 §6.1.1). RTP and RTCP flow over the selected pair,
one component. `@assert.media X ice=connected` passes once a pair is
selected, as for WebRTC.

The ICE agent comes from `pkg/webrtc`; DTLS stays WebRTC-only. The call
gets its own ICE leg beside the WebRTC one: it starts the agent when the
remote description arrives, arms RTP on the selected pair as soon as ICE
connects (no handshake), and publishes its state for `ice=connected` and
`AwaitMedia`. RTP and RTCP ride the `pkg/rtpmux` pair the plain
`rtcp_mux=true` path already uses.

Limits, each rejected by `validate` or failed with a reason:
- Two components (ICE without rtcp-mux): `ice=true` requires `rtcp_mux=true`.
- Delayed offer: supported. The side offering in its 2xx starts its agent
  from the ACK's answer, as the controlling one; the side that sent the
  bodyless INVITE answers controlled. `@sdp.mode none` from the participant
  is rejected: the peer never gets the answer.
- A re-INVITE (a hold included) goes through the media exchange: the fork
  keeps the session's conns, so RTP stays on the selected pair, and every
  offer and answer repeats the same credentials and candidates (no ICE
  restart, RFC 8839 §4.4.1.1.2). A peer whose offer or answer restarts or
  drops ICE fails the call with a recorded reason; SDP outside offer/answer
  (an OPTIONS body) is not judged.
- Benchmarks: rejected, as `media=webrtc` is.
- `media=webrtc` already runs ICE: `ice=true` with it is rejected.
- `srtp` with `ice=true`: rejected (above).
- The RTP-tracking checks read sipmaid's own transport, so they are
  rejected on an ICE leg, as on a WebRTC one.

The ICE-lite controlling rule applies to WebRTC legs too: a WebRTC answerer
facing an ICE-lite offerer was controlled, and two controlled agents never
nominate a pair.

`@assert.sdp.ice-lite present|absent` reads `a=ice-lite` at session or
media level, beside the existing `candidate`, `ice-ufrag` and `ice-pwd`
subjects.

### 6. Longest gap in received RTP

Media check `rtp_max_gap=DURATION`: the longest wall-clock interval between
consecutive RTP packets the participant received during the step, and from
the last one to the end of the step, is at most `DURATION`. Every packet
counts: comfort noise, telephone-events, duplicates, any SSRC. The time from
the step's start to its first packet does not count: RTP can start a little
after the ACK, and a tight bound must not flake on it. No packet in the step
fails.

The gap is measured where `Continuity.Packet` receives each packet, before
its sequencing returns, from a mark the runner sets at the step's start. The
window closes when the step's media ends, before the collectors' 200 ms
tail: a sipmaid peer stops sending when the media ends, so counting the tail
would put a 200 ms gap at the end of every step and make a tight bound flaky. A scenario asserting `rtp_max_gap` turns
on the RTP tracking `rtp_continuous` uses. A hold (`inactive`, `recvonly`)
sends no RTP by design, so the check belongs on a step that expects media.

## Phases

1. Reason phrase: the step's phrase on the wire, endpoint accessor, `reason` domain, parser, validate, tests, README.
2. Header `excludes`: operator, evaluator, validate, tests, README.
3. `rtcp_round_trip`: collector LSR tracking, check, the runner's bounded wait, unit tests, loopback and compose DUT scenarios.
4. `@action`: setup.Action, registry and root API, parser, validate (form, benchmark), run and plan preflight, runner, tests, README.
5. `rtp_max_gap`: gap tracking in `Continuity`, step mark, check, validate, tests, README.
6. ICE on plain RTP: participant property, transport wiring, SDP decoration and remote parsing, `ice-lite` subject, loopback ICE test, README.
7. 4-band pass over the branch.

## Decisions

<<<<<<< resolved
||| Claude [question]
Which gaps go in this branch?
||| user [accept] All five, in one sipmaid branch, phase by phase, to a PR.
=======
All five in `feat/siptest-gaps` (2026-10-23).
>>>>>>> resolved

<<<<<<< resolved
||| user [edit]
Add `rtp_max_gap` to this branch; nothing flaky.
=======
Section 6. The lead-in before the first packet is excluded so a tight bound
cannot flake on RTP starting late (2026-10-23).
>>>>>>> resolved

<<<<<<< resolved
||| Codex [gap]
Keep the rtp_max_gap window open through the media tail.
||| Claude [reject] A sipmaid peer stops at the media's end; the tail would
add a 200 ms gap to every step. The window closes at the media's end.
=======
The window closes before the tail (2026-10-23).
>>>>>>> resolved
