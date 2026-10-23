# siptest gaps: what sipmaid cannot express yet

Status: Draft v2, 2026-10-23. v1 reviewed by Codex (10 findings, all accepted).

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

The collector runs only during the media step, and a report echoing our SR
comes one peer reporting interval after it. diago reports every 5 s, so
`validate` rejects `rtcp_round_trip` on a media step shorter than 12 s:
two of our intervals and a margin for the peer's.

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

`ice=true` on a participant with `rtcp_mux=true` and plain or SDES media
gives it a full ICE agent (RFC 8445) on its RTP socket: the offer or answer
carries `a=ice-ufrag`, `a=ice-pwd` and host candidates beside `a=rtcp-mux`,
with the audio profile unchanged (`RTP/AVP`, or `RTP/SAVP` with SDES). It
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
- Delayed offer (`@sdp.mode delayed` or `none` from the participant): rejected.
- A re-INVITE offer or answer repeats the same credentials and candidates
  (no ICE restart, RFC 8839 §4.4.1.1.2); the selected pair is kept. A peer
  that restarts ICE fails the call with a recorded reason.
- Benchmarks: rejected, as `media=webrtc` is.
- `media=webrtc` already runs ICE: `ice=true` with it is rejected.

`@assert.sdp.ice-lite present|absent` reads `a=ice-lite` at session or
media level, beside the existing `candidate`, `ice-ufrag` and `ice-pwd`
subjects.

## Phases

1. Reason phrase: the step's phrase on the wire, endpoint accessor, `reason` domain, parser, validate, tests, README.
2. Header `excludes`: operator, evaluator, validate, tests, README.
3. `rtcp_round_trip`: collector LSR tracking, check, unit tests, compose DUT scenario.
4. `@action`: setup.Action, registry and root API, parser, validate (form, benchmark), run and plan preflight, runner, tests, README.
5. ICE on plain RTP: participant property, transport wiring, SDP decoration and remote parsing, `ice-lite` subject, loopback ICE test, README.
6. 4-band pass over the branch.

## Decisions

<<<<<<< resolved
||| Claude [question]
Which gaps go in this branch?
||| user [accept] All five, in one sipmaid branch, phase by phase, to a PR.
=======
All five in `feat/siptest-gaps` (2026-10-23).
>>>>>>> resolved
