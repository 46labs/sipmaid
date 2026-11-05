# SDES key continuity

Status: Implemented in `cfb6649` (#43, v0.1.51), 2026-10-15. Follows v0.1.49.

## Goal

An SDES call keeps its key for the life of the call by default, as Microsoft
Teams does. `%% @srtp.rekey true` in a test's header gives every offer and
answer a new key, so a scenario can still test a DUT's re-key handling.

Teams keeps its `a=crypto` key across re-INVITEs, and so does the SBC in the
same trace (Microsoft Tech Community, "MS Teams Direct Routing - Internal call
transfer failure": INVITE `o=- 818192 2` and hold re-INVITE `o=- 818192 3`
carry the same `inline:L2vB…|2^31`). sipmaid offers a new key on every
re-INVITE, and that takes a different path through a B2BUA. FreeSWITCH 12ac48a
installs a changed SDES key only on the next RTP packet (`switch_rtp.c` 4454,
4476, 6799, 9109), so across an `a=inactive` hold its RTCP stays on the old
keys. PEE cert scenarios 11411, 11412 and 11418 fail on that, which real Teams
never triggers.

## Constraints

- sipmaid only, on diago v0.32.2 as published. No diago patch, no `replace`,
  no SRTP code of sipmaid's own: diago keeps encrypting and decrypting. The
  one exception, through pion/srtp, is a peer that changes its key mid-call
  (Peer key change).
- Plain RTP and DTLS-SRTP (WebRTC) calls are unchanged.
- Table-driven Go tests, no `time.Sleep`. Every new behavior gets a negative
  check.

## What diago allows

- `MediaSession.LocalSDP()` is the only place a local SDES key is made, and it
  makes a new one on every call once a key is in use (`media_session.go`
  363-385). The key context is unexported and has no setter. It also advances
  the session's private `o=` version (449-451).
- `Fork()` keeps the sockets, codecs and mode and drops the negotiated state:
  SDES suite, remote address and both key contexts (297). A fork keys itself
  on its first `LocalSDP()`.
- `RemoteSDP()` mutates the session's address, codecs, direction, version and
  remote key context, and may clear the local one (482-725). Its contract
  requires a fork for renegotiation (463), and sipmaid's running session takes
  no `RemoteSDP` once RTP arms (`call.go` 59).

So the key survives only an exchange that touches neither the running session
nor a fork: no `LocalSDP()`, no `RemoteSDP()`, no switch.

Today every in-dialog render calls `LocalSDP()` on the running session or a
fork (`buildLocalSDPFor`, `buildForkOffer`, `answerExchange`, and the version
bump in `closeExchange`), so the key changes even on a re-INVITE that is
signaling only.

## Design

### The setting

`%% @srtp.rekey true|false` at test level, beside `@media.codec`, stored on
`TestDefinition.MediaDefaults` and copied to each endpoint's config like
`SendCN`. Absent means `false`, keep the key. `validate` rejects it on a test
with no `srtp=sdes` participant.

### What the call records

- `active`: the local description behind the running session's key context:
  the render that created it (the first SDES `LocalSDP()` on the running
  session, whether an offer, a 18x, a preview or a delayed-offer ACK), replaced
  only when media switches to a fork. With `@srtp.rekey true` every render keys
  anew, and `active` is not used. Its `a=crypto` is the key diago encrypts
  with. A written offer whose exchange is then rejected, dropped or unanswered
  does not replace it. A kept-key body is built from `active` restricted to the
  negotiated media: once the first answer is applied, only the payload types
  both sides kept, with their `rtpmap` and `fmtp`, as diago's own next render
  would narrow them.
- `committed`: the remote description last applied to the running session (its
  first `RemoteSDP()`), replaced on the same rule.
- `origin`: the call's own `o=` session ID and version. Every local
  description sipmaid generates carries them (an author-written body keeps its
  own `o=`), the version one higher each time,
  whichever path rendered the body (`advertiseSDPOrigin` already rewrites
  `o=`). A fork's render, or a `RemoteSDP()` that replaced diago's session ID,
  no longer shows on the wire.

### Same media

A peer description has the same media as `committed` when, ignoring `o=` and
the direction attribute, these are equal: connection address, audio port and
transport profile, payload types with their `rtpmap` and `fmtp`, `rtcp-mux`
when this side muxes (`rtcp_mux=true`, as the transport follows it), and the
selected `a=crypto` descriptor (tag, suite, inline key, lifetime and MKI).

A peer description continues the media when it is the same media except for
the peer's own key: on the line with the tag in use, wherever it is, the
same suite and session parameters and any inline key that keys a context.
An answer may also drop codecs, other than the one diago sends. Peer offers
and answers to kept-key exchanges are judged this way; this side's own
`@sdp` edits are judged as the same media.

### Peer key change

The keys are per direction (RFC 4568): the peer's key is the one in
its latest description, and every datagram it sends has to authenticate
under that key. FreeSWITCH answers a hold re-INVITE on a call it first
offered with a new key (cert 11411). diago cannot take a new remote key
without a fork, and a fork drops the local one. So when a kept-key exchange
commits a peer key diago does not hold, the transport, which already checks
every inbound datagram under the committed key, re-encrypts each one that
authenticates under the key diago holds, and drops each one that does not.
A key is its key material and MKI; a changed lifetime is the same key. The
transport tracks how far each SSRC's SRTP and SRTCP index reached under
diago's key, so the re-encryption carries on from the rollover counter
diago infers (RFC 3711 Appendix A) and never repeats an SRTCP index. It
stays on until media switches to a fork, also when the peer is back on
diago's key: the re-encrypted SRTCP has moved diago's index past the
peer's.

### Kept key

With `@srtp.rekey` off, on a call whose first answer kept SDES, once the
running session's key is in use (its first SDES render), every later local
description is `active` with the direction
and `origin` that exchange needs, and the `a=crypto` line byte-for-byte
`active`'s. That covers the 2xx after a 183 on the same exchange, a reliable
18x and its PRACK, `@sdp.preview`, re-INVITEs, and a PRACK or UPDATE body after
the first ACK. For the reliable 18x, PRACK and post-ACK UPDATE this is the body
only: those offers do not reach media today, and this change does not make
them. An answer that drops SDES (plaintext) leaves the call without a key to
keep: diago clears its local context, and later bodies come from `LocalSDP()`
as today.

- **Offer** (re-INVITE, or the 2xx to a bodyless one): the body as above with
  the direction asked for (`@sdp.direction`). No fork. The offer opens a
  kept-key exchange, keyed like today's (dialog, CSeq, direction) and holding
  the direction it offered; the answer in the 2xx or ACK settles it as below,
  and a drop, rejection or timeout closes it. An answer with the same
  media settles it: nothing is applied, because nothing changed. An answer
  that continues the media with a new peer key settles it the same way, and
  the transport follows the key (Peer key change). An answer that changes
  media otherwise cannot be followed without a new local key: the step that
  receives the answer fails, naming what changed. Today a refused answer is only
  logged; on this path that would leave the peer on media sipmaid is not using.
- **Answer** to a peer's offer that continues the media: the body as above with the
  RFC 3264 §6.1 reply to the offer's direction (inactive to inactive, sendonly
  to recvonly, recvonly to sendonly, otherwise sendrecv), keeping the offer's
  `m=` count and order and declining its other sections as today. No fork.
- Anything else, or a step whose `@sdp` edits change the media
  (`@sdp.codec`), takes today's fork path, which on an SDES call re-keys; the
  run log says so. That includes an exchange that would widen the direction
  diago itself negotiated: diago keeps a private mode from `RemoteSDP`
  (`media_session.go` 547) and drops writes when it is `recvonly` (1022), and
  only a fork resets it. Calls start `sendrecv`, so kept-key hold and resume
  sit inside it.
- A body the author wrote (`@body`, a multipart part, an `@sdp.crypto` edit) is
  sent as written and changes neither media nor `active`, as an author-written
  body leaves media alone today. A scenario that offers a different key on
  purpose is a negative test of the DUT.

A rejected, dropped or unanswered kept-key exchange changed nothing, so there
is nothing to roll back. `closeExchange` stops calling `LocalSDP()` to advance
the version; `origin` covers that.

### Direction on a kept-key exchange

The running session's mode is not renegotiated, so the call records its own
negotiated direction, as written on the wire:

- On an answer it sends: the direction in that body, the reply above unless the
  step's `@sdp.direction` sets another.
- On an answer it receives: the peer's direction translated to this side (the
  peer's recvonly is this side's sendonly, sendonly is recvonly, inactive is
  inactive), intersected with what this side offered. An answer broader than
  the offer (sendrecv to an inactive offer) fails the step that receives it,
  like any answer RFC 3264 §6.1 does not allow. Sending follows it at the packet path, the one
writer plays and `@media.dtmf` go through, and in the comfort-noise generator,
which writes to the RTP session directly (`comfort_noise.go`) and checks the
same direction: nothing goes out while it is `inactive` or `recvonly`.
RTCP is unaffected, which is what lets SRTCP continue through a hold.

Receiving is gated after observation: while the direction is `inactive` or
`sendonly`, RTP the DUT sends is still seen by the step's collectors
(`ObservingRTPSession` observes before it returns), so a media assertion can
catch it, but it is not handed to recording or echo. `echoRTP` treats a
zero-length read as nothing to echo.

### `@srtp.rekey true`

Today's paths: every offer and answer from `LocalSDP()`, forks as now. Only
`origin` (session ID and version) is new on this path.

### The SRTP checker

The transport rekeys at commit points through `c.wire.follow`. A kept-key
exchange has no commit point; when it commits a new peer key, `negotiate`
moves the checker to it (Peer key change). The fork path keeps calling
`follow`.

### Scope

Media follows INVITE exchanges only, as in the v0.1.48 re-INVITE design: after
the first ACK, UPDATE and PRACK offers still do not reach media (post-ACK
UPDATE answers skip `RemoteSDP`; inbound UPDATE offers open no exchange). Their
bodies come from `active` like every other, so they keep the key too.

### What this change builds

The first cut covers what the PEE hold certs need, re-INVITE hold and
resume in both directions, and leaves the rest of the design for later:

- Built: the setting; `active`, `committed` and `origin`; kept-key offers
  (re-INVITE and the 2xx to a bodyless one) and answers to a peer's
  re-INVITE; every render once RTP is armed comes from `active`, so
  signaling-only re-INVITEs and later UPDATE or PRACK bodies keep the key too;
  `closeExchange` without `LocalSDP()`; the send gate on the packet path and
  the comfort-noise generator; a peer key change on a kept-key exchange.
- Not yet: renders before RTP arms (a 183 and its 2xx, `@sdp.preview`, a
  delayed-offer ACK) still come from `LocalSDP()`; receiving is not gated; a
  changed answer is recorded on the call and reported by the next media step,
  not by the step that receives it.

## Phases

1. `@srtp.rekey` (parser, types, validate, endpoint config); `active`,
   `committed` and `origin` recorded, with table tests on the same-media
   comparison, the direction reply and `origin`.
2. Kept-key renders on every INVITE path (183/2xx, reliable 18x and PRACK,
   preview, re-INVITE offer and answer); a changed answer fails the exchange;
   `closeExchange` without `LocalSDP()`; the fork path's renders carry
   `origin`; sending follows the negotiated direction at the packet path.
3. Loopback and e2e coverage: hold and resume with `srtcp_present` during the
   hold under the kept keys; the same key in a 183 and its 2xx, a preview and
   a delayed-offer ACK; an answer that changes media (the step fails); an
   answer that narrows sendrecv to recvonly; no RTP, DTMF or CN sent while
   held; an `@body` re-INVITE leaves media and `active` alone; a
   rejected kept-key re-INVITE leaves media as it was; a codec-change re-INVITE that re-keys; retransmitted re-INVITE
   commits once; `@srtp.rekey true` still re-keys. README.
4. Release, then PEE: pin bump and `srtcp_present` back in the hold window of
   11411, 11412 and 11418.

## Decisions

<<<<<<< Default
||| claude [recommend] Keep the key by default, re-key on `@srtp.rekey true`. Teams and the SBC in the published trace keep it; re-keying is the case a test asks for.
||| user [edit] An option, defined at the top level of the test.
=======
Keep the key unless the test sets `%% @srtp.rekey true`.
>>>>>>> Default

<<<<<<< Applying a kept-key exchange
||| claude [recommend] Apply the answer to the running session with RemoteSDP.
||| codex [blocker] diago requires a fork for renegotiation and sipmaid's running session takes no RemoteSDP after RTP arms; applying in place races the media goroutines and cannot roll back a rejected exchange.
||| claude [edit] Apply nothing: a kept-key exchange is one whose media is unchanged, so it stays signaling only. Media changes take the fork path and re-key.
=======
A kept-key exchange is signaling only; any media change takes the fork path and re-keys.
>>>>>>> Applying a kept-key exchange

<<<<<<< Media change with the key kept
||| claude [recommend] Fall back to a fork and a new key, logged. Keeping the key across a media change needs a fork that inherits it, which diago v0.32.2 cannot do without a patch.
=======
A re-INVITE that changes media re-keys, logged.
>>>>>>> Media change with the key kept

<<<<<<< o= version
||| codex [gap] Rendering outside LocalSDP leaves diago's private version behind, so a later fork's o= can regress.
||| claude [edit] sipmaid owns the version: every body it writes carries the call's counter.
||| codex [gap] RemoteSDP can replace a fork's session ID; owning the version alone is not enough.
||| claude [edit] sipmaid owns the session ID and the version.
=======
The call's own session ID and counter set o= on every local description.
>>>>>>> o= version

<<<<<<< Answer that changes media
||| claude [recommend] Log it and leave media as it was.
||| codex [blocker] The peer then believes the new answer is active while diago and the checker stay on the old one.
||| claude [edit] Fail the exchange, as a refused answer does today.
=======
A changed answer to a kept-key offer fails the exchange.
>>>>>>> Answer that changes media

<<<<<<< Inbound RTP during a hold
||| codex [blocker] diago's running mode is unchanged, so inbound RTP is still delivered during local sendonly or inactive; gate the read path too.
||| claude [edit] Do not gate reads. sipmaid tests the DUT: RTP the DUT sends against the negotiated direction has to reach the collectors so an assertion can fail on it. Gating would hide that.
||| codex [blocker] Observation and consumption are separable: ObservingRTPSession observes before returning, so gate after it; otherwise recording and echoRTP consume and echo prohibited RTP.
||| claude [edit] Agreed: observed by the collectors, not delivered to recording or echo.
=======
Sending follows the negotiated direction; inbound RTP against it is observed, not consumed.
>>>>>>> Inbound RTP during a hold

<<<<<<< Which description a kept key renders from
||| claude [recommend] The last description written (`sent`).
||| codex [blocker] A written fork offer that is then rejected leaves the running session on its old key; rendering from `sent` advertises a key diago does not hold.
||| claude [edit] Render from `active`, the description the running session negotiated.
=======
Kept-key renders come from `active`.
>>>>>>> Which description a kept key renders from

<<<<<<< Peer that changes its key
||| claude [recommend] Fail the exchange: diago cannot take a new remote key and keep the local one.
||| user [edit] The cert asserts every datagram authenticates under the negotiated key; follow the key parameters.
||| claude [edit] Within diago's public API a read fork could take the key, but diago keeps the RTCP monitor and the stats a report needs per session and unexported. Re-encrypt in the transport with pion/srtp instead.
||| user [edit] OK while it uses the libraries and engages only when the key changes mid-call.
=======
A peer key change on a kept-key exchange is followed: the transport checks under the new key and re-encrypts toward diago's.
>>>>>>> Peer that changes its key
