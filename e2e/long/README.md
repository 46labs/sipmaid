# e2e Long-Running Scenarios

Scenarios that take minutes rather than seconds. Same opensips + rtpengine DUT
as `e2e/tests/`, kept in a separate lane so a normal `just -f e2e/justfile test`
stays fast.

```
just -f e2e/justfile long                    # every scenario here
just -f e2e/justfile long tls-long-dialog.md # one scenario
```

## Scenarios

| File | Holds | Verifies |
|---|---|---|
| `tls-long-dialog.md` | 5m | A TLS dialog survives five minutes of total silence — no RTP, no SIP — and the BYE still goes through. |

## The wait primitive

There is no `@wait`/`@sleep` annotation. A media step carrying a duration but no
`@media.play` degrades to a plain timed wait with no RTP (`runner.go`: "No
playback, just wait for duration"), so `%% @media sendrecv 5m` is how a scenario
holds a dialog idle. That only works *inside* a dialog — there is currently no
way to express an idle gap between two calls, which is why the connection-reuse
case below is not expressible as a scenario yet.

## What this lane does and does not prove

`tls-long-dialog.md` exercises **our** side: no harness timer, transaction
cleanup, or connection bookkeeping may tear the trunk down under a long call.
That is worth guarding — it is the class of bug that produced the ~5%
`dut-srtp-passthrough` BYE flake.

It does **not** prove the trunk survives a proxy that recycles connections,
because this DUT no longer recycles: `tcp_connection_lifetime=3600` in
`e2e/opensips/opensips.cfg`. Against a DUT that never closes anything, an idle
test passes by construction.

The Teams-realistic case is the opposite one — *the proxy closes an idle
connection underneath us; do we recover on the next request?* Reproducing that
deterministically needs a DUT instance with a deliberately short
`tcp_connection_lifetime` (the setting is global per opensips instance, so it
means a second instance on its own ports, not a second socket). That is not
built. Until it is, the recovery path is only covered incidentally, and sipgo's
behavior there has a known sharp edge: on read-loop EOF it calls
`TCPConnection.Close()`, which force-zeroes the refcount and kills the socket
even while in-flight transactions still hold references to it.
