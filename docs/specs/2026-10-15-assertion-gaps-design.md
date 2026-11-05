# Assertion gaps before the PEE #1007 scenarios

Status: Implemented in `ae12942` (#37, v0.1.47), 2026-10-15. Follows v0.1.46 (sipmaid #36).

## Goal

Close the assertion gaps that would let a PEE #1007 scenario pass without
proving its point, before those 12 scenarios are written in PEE:

1. An operator a subject does not support is caught by `validate`, not by a
   confusing failure at run time.
2. A scenario can assert on the Request-URI a party received or sent.
3. A scenario can assert the codec RTP actually carried, not only what the
   SDP offered.

Plus two CI items found on the way: the runner image is pinned, and the
compose DUT e2e runs in CI.

## Constraints

- sipmaid only. PEE is written after the tag, from steps proven here.
- No `time.Sleep` in tests; table-driven Go tests.
- Each new assertion fails when the property does not hold: every one gets a
  negative check (break the property, watch the scenario fail).

## Design

### 1. Operator validation

An annotation's first word is its operator only when it names one; otherwise
the whole value is compared with `equals` (`@assert.sdp.direction sendrecv`).
So a misspelled operator (`not_contains PCMU`) becomes `equals "not_contains
PCMU"`, which fails at run time with "unsupported operator equals for codec",
or never matches.

`pkg/assert` gains `Supported(rule) bool`: the operators each domain and
subject evaluates, kept beside the evaluators. A test runs every subject
against every operator, on an input with its target and one without, and
requires the table to agree with the evaluator on both, so the two cannot
drift. `validate` reports an unsupported pair with the subject's operators
listed (rule `assert_operator`). It replaces the per-domain operator checks
validate kept for header, allow, body and TLS, which disagreed with the
evaluators (`allow equals` passed validation and failed at run time;
`body.type contains` was refused though evaluated). Multipart selectors keep
their own rules.

### 2. `@assert.ruri`

```
DUT->>UAS: INVITE
%% @assert.ruri contains anonymous.invalid
```

A new domain, `ruri`, with the header operators (`equals`, `contains`,
`matches`, `format`, `present`, `absent`). It evaluates against the
Request-URI of the request the step's assertions read (receiver's last
received, else sender's last sent, as `getAssertionContext` picks), through
`EvaluateHeader` with a one-entry map. The received-headers map stays headers
only: its readers (Content-Type lookups, the header domain) are unchanged.

The endpoint interface gains `LastReceivedRequestURI()` and
`LastSentRequestURI()`, recorded where the last request is captured. A
response step has no Request-URI; the assertion fails with that reason.

### 3. Codec on the wire

```
%% @media sendrecv 3s
%% @assert.media UAS rtp_codec=PCMA
```

The collector counts RTP packets per payload type, sent and received.
`rtp_codec=<name>` passes when every audio packet the participant sent and
received during the step carried that codec's payload type, and at least one
did each way. Comfort noise (13) and telephone-event packets are not audio
and are ignored. The name maps to a payload type through the participant's
negotiated SDP (`a=rtpmap`), and the static table (PCMU 0, PCMA 8, G722 9)
when the SDP has no rtpmap for it.

A `rtp_codec` property attaches a collector to the step like a check does.
The existing `codec=` property is unchanged: it reads the SDP.

### 3b. rtcp-mux on the wire

`@sdp.rtcp-mux true` edits the SDP only: diago opens a separate RTCP socket on
port+1, addresses RTCP to the peer's port+1, and never multiplexes. A
participant attribute `rtcp_mux=true` makes it real on a plain RTP call:

- The session is built on sockets sipmaid opens (RTP port P, RTCP P+1). A
  demux on P (RFC 5761 §4: second byte 192-223 is RTCP, also under SRTCP)
  hands diago an RTP-only conn and an RTCP conn that reads RTCP from both P
  and P+1.
- Offers carry `a=rtcp-mux`; an answer carries it when the offer did (RFC
  5761 §5.1.1). Mux is active once the committed remote description carries
  it; RTCP then goes out on P to the peer's RTP port (diago addresses port+1,
  so the write uses port-1). It follows media, not signaling: the initial
  answer, and a re-INVITE that switches media. An offer built from the
  running session, which leaves media as is, leaves the mux as is too.
- RTCP arriving on P is counted. `@assert.media X rtcp_mux` passes when both
  descriptions carry `a=rtcp-mux` and RTCP arrived on P during the call;
  `rtcp_mux_negotiated` stays the SDP-only check. `validate` requires
  `rtcp_mux=true` on every participant the check reads.
- Without the attribute nothing changes. `validate` rejects it with
  `media=webrtc` (which muxes already) and with `@sdp.rtcp-mux false` on
  that participant.

### 4. CI

- `runs-on: ubuntu-24.04` instead of `ubuntu-latest`, which moves to Ubuntu 26
  on 2026-10-19.
- A `dut` workflow builds the compose DUT and runs `just -f e2e/justfile test`
  on pull requests that touch `e2e/**`, `pkg/**` or `cmd/**`, and on main.

## Out of scope

- Overriding the Request-URI. RFC 3323 anonymity hides the From (with PAI and
  Privacy); the Request-URI addresses the target.
- An `@retransmit` for ACK, 408/481 on re-INVITE, re-INVITE media on SRTP and
  WebRTC, and UPDATE/PRACK offers after the ACK: tracked, not needed by the
  PEE #1007 scenarios.

## Phases

1. Operator validation: `assert.Supported`, the agreement test, the
   `validate` rule.
2. `@assert.ruri`: endpoint accessors (Diago, Session, Mock), parser,
   runner, validate, a two-party and a DUT scenario.
3. `rtp_codec`: collector payload-type counts, runner property, collector
   attach rule, scenarios including the bodyless re-INVITE codec change.
4. rtcp-mux on the wire (3b above).
5. Media step follow-ups found in phase 4: `@media.playCount` with
   `@media.verify` always fails, `bidirectional` without `@media.verify`
   reads no RTP, and the README names the key `play_count` while the parser
   reads `playCount`.
6. CI: runner pin, `dut` workflow.

## Decisions

- Operator support lives in `pkg/assert` with an agreement test, not in
  `validate`: a table copied there would drift from the evaluators.
- Scenarios in `tests/` whose passthrough target is another participant's
  bind (a relay that relays nothing) now run in TestScenarios; before, every
  passthrough scenario was skipped, so `tests/anonymous-from.md` never ran in
  the suite.
- `@assert.ruri` is its own domain rather than a `Request-URI` pseudo-header,
  so no reader of the headers map sees a header that was never on the wire.
- crypto, telephone-event and video check their operator before their input:
  the agreement test found each reporting a valid operator as unsupported, or
  an unsupported one as a plain miss, depending on the SDP.
- `validate` accepted two media checks no evaluator implements, `rtcp_mux` and
  `srtcp_present` (both listed since v2, used by no scenario), so they could
  only fail at run time. Both are removed; a test now holds the accepted
  checks to the evaluators. Phase 4 brings `rtcp_mux` back implemented;
  `srtcp_present` needs SRTCP inspection and is out of scope.
- A recording started only to read RTP (for `dtmf=` or `rtp_codec`) is never
  compared with a play file: before, it silently turned on audio
  verification, or widened `verify=uac`/`uas` to the other side.
- The RTP observer sees a packet diago parses but drops for an unknown
  payload type, so a stale codec after a switch is counted.
- `rtp_codec` maps codec names through the committed media session's
  negotiated codecs, not the sticky last-SDP accessors: those also hold
  offers that were rejected or never answered (a bodyless re-INVITE whose
  ACK omits the answer), while RTP stayed on the committed session.
- The ICE demux's PacketConn pair moved to `pkg/rtpmux`, shared by WebRTC
  and `rtcp_mux=true`; each owner feeds it datagrams and supplies the writes.
- An assertion on a request between two controlled endpoints reads what the
  sender wrote. It read the receiver's last received message, which the
  receiver never updates for that request (no Expect), so it saw a stale
  message or none; `@assert.ruri` already read the sender (phase 2). The ACK
  to a non-2xx is sipgo's transaction's, so the sender records that ACK,
  rebuilt from the same INVITE and final (RFC 3261 §17.1.1.3), not the
  scripted one; this replaces phase 2's Request-URI-only patch.
- The RTCP classifier reads the second octet unmasked, 192-223 (RFC 5761
  §4); masked, an RTP packet with payload type 64-95 and no marker passed
  for RTCP. The SDP side of the mux reads the audio section only, as the
  transport does.
- Verify after `@media.playCount` compares with what the far end records:
  the plays back to back, since no RTP flows in the second between them,
  cut by the media window (`audio.Playback`). A single reference failed the
  length check, and after the window closed each remaining play still slept
  its second; the loop now stops with the window.
- Received-RTP checks (`media.ReadsRTP`, held to the evaluators by a test)
  start a reader themselves: diago reads RTP only for a consumer, so
  `bidirectional` without `@media.verify` saw no packets. RTCP checks need
  none; diago reads RTCP on its own.
- A single-leg check whose `both` resolves to no participant fails, as the
  target rule always meant; it passed over nobody.
- `@media.echoMode` already reads both sides' RTP, so it feeds the
  received-RTP checks and no recorder starts beside it: a second reader took
  every packet from the echo. Its readers wait for the endpoint to arm
  (they gave up when the step began before the ACK was handled, failing 2
  runs in 6) and end with their step, unblocked by a read deadline that is
  set until they return, since another reader can clear a connection's
  deadline, and cleared after so the next echo step can read. Before, they spun on a closed session and outlived the step.
  `validate` rejects `@media.verify` with it.
- The `dut` workflow runs the compose DUT and `just -f e2e/justfile test`, as
  a local run does. rtpengine is a private ghcr.io/46labs image, pulled
  with `JMACHINE_PAT` (read:packages) as PEE's e2e does, else `GITHUB_TOKEN`
  once the package grants this repository Actions read access; it is pinned by
  digest since `latest-14` moves. It skips fork pull requests: their
  checkout runs after the registry login. Action majors match `ci.yml`.
- `rtp_codec` checks both directions: the receiver getting the codec proves
  the far end switched, the sender writing it proves this side did.
