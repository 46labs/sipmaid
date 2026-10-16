# RTP continuity check (TL-20)

## Goal

Fail a DUT that re-bridges a leg to a new media source (transfer, answer
after early media) and keeps its own SSRC without keeping that SSRC's RTP
sequence and timestamps continuous. The Teams certification register's
TL-20 review showed timestamp jumps of about 1e9 ticks inside one SSRC at a
transfer. A new SSRC is compliant (RFC 3550 §8); the same SSRC with a jump
is not. Supersedes PR #39.

## RFC grounding

- RFC 3550 §5.1: the sequence number "increments by one for each RTP data
  packet sent"; the timestamp comes from a clock that "increments
  monotonically and linearly in time" and advances through silence whether
  or not a packet is sent.
- RFC 3550 A.1: a packet more than MAX_DROPOUT (3000) ahead or MAX_MISORDER
  (100) behind is suspect; the next packet in sequence after it confirms a
  restart. Smaller gaps are loss, reordering or duplicates.
- RFC 3550 §6.4.1 / A.8: relative transit D(i,j) = (Rj - Ri) - (Sj - Si),
  arrival R and timestamp S in timestamp units. One continuous source keeps
  |D| within jitter; a splice onto the same SSRC is a step of the splice's
  size.
- RFC 4733 §2.1: telephone-events share the stream's sequence and
  timestamp space; §2.2.1: a packet carries its event's start timestamp.

## Check

`@assert.media P rtp_continuous` (bound 200ms) or `rtp_continuous=BOUND`,
over the RTP P received since its previous `rtp_continuous` assertion (the
call's start for the first):

- Sequence, per SSRC, by A.1. A confirmed restart fails.
- Timing, per SSRC: each in-order packet's |D| against the previous
  in-order packet that is timed. The largest |D| must not exceed BOUND.
  BOUND is jitter tolerance; a clock frozen across a pause fails, as §5.1
  requires it to advance.
- Not timed: telephone-events (still sequenced), late, reordered and
  duplicate packets, a payload type with no known clock. A clock-rate change
  between payload types restarts the timing pair.
- A new SSRC is a new source; nothing is judged across it.
- No pair timed fails: nothing was proved.

The window spans signaling steps: a splice during a transfer arrives
between media steps and lands in the next assertion's window.

## Where

- `pkg/media/continuity.go`: the tracker, pure. `Packet(header, arrival)`,
  payload clocks set from the SDP, `Take()` returns the window and resets
  it.
- `rtpTransport` reads both sockets in goroutines for the call's life,
  across re-INVITEs and transfers (`c.wire` is set once per call;
  `media_exchange.go` keeps it and calls `follow`). Its read loop stamps
  arrival right after `ReadFrom` and feeds RTP-branch datagrams to the
  tracker; on an SDES call only those that authenticate. `follow` sets the
  payload clocks and telephone-event types from the committed remote
  `rtpmap`; static types use RFC 3551's clocks.
- A call uses `rtpTransport` when the scenario asserts `rtp_continuous`
  (`TrackRTP`, set before Start like `LogHeaders`).
- The runner takes the window at the end of a media step that asserts it
  for that participant.
- `validate` rejects it on a DUT or `media=webrtc` participant (pion owns
  that path) and a non-positive bound.

## Testing

- Tracker unit tests: continuous, the TL-20 splice (same SSRC, sequence
  continuous, timestamp +1e9), a backwards splice, a splice with a sequence
  restart either way, a frozen clock across a pause, DTX with the clock
  advancing, CN, telephone-event, loss, reorder, duplicate, sequence and
  timestamp wrap, new SSRC, clock change, unknown clock, no pair.
- Endpoint tests over raw UDP into a tracked transport: a bad sender
  splicing between two takes fails; a good one (timestamp advanced by
  elapsed time, or a new SSRC) passes; an SDES call times only
  authenticated packets; RTCP on the RTP port is not tracked.
- Scenarios: loopback and through the compose DUT, across signaling
  between two media windows (`media-rtp-continuous`, `dut-rtp-continuous`).

## sipmaid's sender

The check found sipmaid breaking §5.1 itself: between media steps it sends
nothing, and diago's writer resumed one packet on. A DUT that relays the
stream unchanged (rtpengine) passes that on, and an assertion on the far
leg fails for sipmaid's fault. Each send (playback, DTMF) now advances the
writer's clock by the time since the call's last send ended
(`resumeClock`). The first packet leaves one or two ticks after that, so a
resume is about 20ms ahead, inside sender jitter. Comfort noise, its own
SSRC, stamped each packet at its tick and then waited out a playback on the
send lock; it now reads its clock from wall time once it holds the lock
(`dut-comfort-noise` failed at 1.9s of transit before).

## Phases

1. Tracker in `pkg/media` with unit tests.
2. Transport: arrival stamp, SDES gating, rtpmap clocks, `TrackRTP`, take;
   endpoint tests over raw UDP.
3. Assertion, runner window, validate, README, scenarios.

## Decisions

- Relative transit over "timestamp not backwards, not ahead of read time":
  one symmetric test, arrival-stamped, no step-boundary carry-over.
- Sticky window since the previous assertion, not per media step: per-step
  snapshots lose a splice during signaling (Codex).
- A.1 probation for restarts: a lone large gap may be loss (Codex).
- Unknown clock is not timed rather than guessed.
- sipmaid's sender advances its clock through its own pauses, on the
  writer's clock, not by rewriting packets on the way out.
- No `ssrc_continues`: an SSRC change is compliant, so not judging across
  it is correct.
