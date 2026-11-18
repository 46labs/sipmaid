# Retransmissions as diagram lines

## Goal

The diagram reads like the capture. Every copy of a message on the wire is its
own line, marked `@retransmit`, so a scenario that tests how a DUT absorbs or
relays a retransmission shows each copy where it goes. This replaces
`@retransmit count=N delay=D`, which writes copies the diagram does not show.

PEE needs it for the a2 row of the late-negotiation plan: a retransmission
while the original is in the script.

## Syntax

```
UAC->>DUT: INVITE
%% @retransmit
UAC->>DUT: INVITE
DUT-->>UAC: 100 Trying
DUT->>UAS: INVITE
UAS->>DUT: 200 OK
%% @retransmit delay=500ms
UAS->>DUT: 200 OK
DUT->>UAC: 200 OK
%% @retransmit
DUT->>UAC: 200 OK
UAC->>DUT: ACK
```

- `%% @retransmit [delay=D]` over a step, as `@header`, `@wait` and every
  other annotation that shapes how a step is sent sit, makes that step a copy
  of its original, not a new message. The old form sat under the original and
  meant "copy the step above"; in an unconverted scenario it now marks the
  step below, which has no original of its kind and fails validation.
- A copy line carries no `@header`, body, SDP or other message-shaping
  annotation (validation error): it cannot change bytes. Assertions on it
  read the copy.
- The count is the number of lines.
- `delay=D` is measured from the previous transmission of that message, the
  original or the copy before, so `500ms`, `1s`, `2s` on three copies is RFC
  3261 Timer A or G backoff. The step blocks until its copy is written,
  waiting `max(0, previous+D-now)`, so a later line never overtakes it.
  Without `delay=` the copy goes out as soon as the step runs.
- `count=` is a validation error naming the line form, not a parser warning:
  a dropped marker would run the line as a new message.

## What a copy repeats

| Step | Repeats |
|---|---|
| Request, controlled sender | the last request of that method this participant sent on the dialog, Via branch and CSeq included |
| Response, controlled sender | the last response with that status this participant sent on the transaction the step answers |
| ACK | the last ACK on the dialog (answering a 2xx copy) |
| CANCEL | the last CANCEL, into its own transaction |

Validation resolves each copy's original to a step and stamps the reference
on the copy (`types.Step`): the nearest step above with the same sender,
receiver, dialog and `@branch`, and the same method (a request) or status
(a response, after the request it answers; a reliable 1xx keeps its RSeq).
The original's step keeps a clone of the message it put on the wire, and its
destination; the call keeps no full messages today (`RequestCopy` and
`ResponseCopy` are identifiers only).

A copy is written to the transport, outside the transaction, logged with
`Retransmit` and captured. It is not a new transaction and changes no dialog
or offer/answer state: the runner's CSeq pairing (`applyCSeqPairing`) and
request ordinals skip it, and a response copy does not go through
`waitForPendingTx` or `respondOp`, since its transaction was already
removed when the original was sent.

## Receiving

A controlled receiver's `@retransmit` step expects a repeat of the message its
original received. Identity is the parsed message as sipgo writes it
(`StringWrite`, hashed), not raw bytes.

Every repeat is kept in a per-call buffer, so one that arrives before its step
is installed is not lost; a `@retransmit` step takes, and removes, the oldest
repeat of what its original received. The buffer is filled where every inbound message passes,
the transport observer (`observeMessage`, `noteRepeat`), while copies are
counted (`CountCopies`, on for any controlled sender or receiver of a copy
step). That
reaches what the later layers drop or never see:

| Message | Dropped today by | After |
|---|---|---|
| Response to our request | `sendOp.onResponse`, or no observer once the transaction's grace ended | buffered at the transport |
| Request to us | sipgo's server transaction | buffered at the transport |
| ACK | nothing: a repeat reached the steps | the ACK handler drops a repeat (`repeatedAck`); buffered at the transport |
| CANCEL response | sipgo's client transaction, which ignores finals once Completed | buffered at the transport |

A repeat no `@retransmit` step claims is filtered as today and the audit skips
it, so the transaction layer's own UDP retransmissions do not fail a
scenario. A claimed one is matched to its step by the audit like any other
message (`Retransmit` entries are skipped unconditionally today).

With copies not counted (no `@retransmit` or `@assert.copies` line, and so
every benchmark) none of this runs: no message is kept, the runner keeps no
pairing for copies, and the one hash beyond main is each inbound ACK's, so a
repeated ACK is dropped as a retransmission in every scenario.

A DUT that absorbs a copy shows as one relayed line where the sender has two.
`@assert.copies` stays to prove that nothing more arrived; a missing arrow
cannot.

sipmaid's UAS sends a 2xx once (`respondTx`, no TU retransmission), so a
scripted 2xx copy is the only one from that side. sipgo resends a non-2xx final
on UDP until its ACK (Timer G); those copies are filtered unless a step
expects them.

## Validation

- `@retransmit` takes only `delay=`.
- The step's sender is controlled (or, for a step a DUT sends, its receiver is)
  and its transport is UDP.
- A copy has an original above it (the lookup above).
- No message-shaping annotation on a copy.

## Phases

1. Parser, types, validation: `@retransmit [delay=D]` above any step,
   `types.OriginalOf`, `count=` and message-shaping annotations refused.
2. Runner: copies take the original's CSeq pairing and open no request; the
   audit leaves copy steps out; the T1 settle after the last copy stays.
3. Endpoint: every sent message kept on its call; copies written through the
   client or server transport; repeats buffered at the transport and taken by
   a receiving copy step; repeated ACKs and CANCEL responses dropped; the
   background copier removed.
4. Scenarios and docs: the two scenarios in the line form,
   `tests/retransmit-2xx.md` and `tests/retransmit-cancel.md`; goldens show
   each copy in place; README and AGENTS.

## Decisions

- Lines over a count: the diagram is the capture.
- `@retransmit` on every copy, responses included, though a repeated final on
  one transaction could only be a copy: the reader sees it without knowing
  the rule.
- `delay=` from the previous transmission, so backoff reads off the lines.
- Unscripted repeats stay filtered: UDP timers are not the scenario's to script.
- `@retransmit` sits over the copy, with `@header`, `@wait` and the rest of the
  annotations that shape how a step is sent; only assertions, `@branch` and
  `@reliable` sit under their step.
- Repeat identity is the parsed message: sipgo hands no raw bytes, and the
  response filter already compares this way.
- The golden SIP view shows a copy as its start line, marked, where it went
  out, not as a count on its original.
- A CANCEL is captured after sipgo sends it, so the capture holds the
  `Content-Length` the transport adds and its copy matches it.
