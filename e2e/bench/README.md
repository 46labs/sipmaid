# e2e Benchmark Scenarios

Load scenarios driven against the same opensips + rtpengine DUT as `e2e/tests/`.
They are **not** part of the smoke suite: `just -f e2e/justfile test` globs
`e2e/tests/` only, so nothing here runs on a normal e2e pass. Run them with:

```
just -f e2e/justfile bench              # every scenario in this directory
just -f e2e/justfile bench ramp-udp.md  # one scenario
```

Each `%% @tier cps= concurrency= duration=` line is one load level. `RunRamp`
runs tiers in sequence **on the same shared endpoints**, settles 5s between
them, and stops at the first tier that fails — that tier is the wall. A tier
must both clear its success threshold and actually generate ≥90% of its
requested dispatch (`rampLoadFraction`), so a tier the harness could not drive
reports FAIL rather than a false pass.

The `%% @media sendrecv 3s` hold is what makes concurrency real. Unsampled
calls run through `stripMediaWork`, which drops the RTP work but **preserves
the hold duration** — so in-flight settles at roughly CPS × 3s. Remove the hold
and every call completes instantly, `concurrency=` becomes decorative, and the
run measures signaling round-trips instead of held dialogs.

None of these scenarios sets `@media.sample`, so they run at the built-in 1%
default: a handful of calls per tier do real RTP, the rest are signaling-only.
That is not currently a choice — **media sampling cannot be disabled from the
DSL**. `@media.sample 0` is indistinguishable from the annotation being absent
and falls back to the 1% default (`benchmark.go`), while the runner's documented
off-switch (a negative value) is rejected by validation as out of range
(`validate.go`). Worth fixing before the CPS targets climb: at 10k CPS, 1% is
100 media sockets a second, which runs straight into the eager-RTP-bind ceiling.

## Scenarios

| File | Transport | Purpose | Expected |
|---|---|---|---|
| `ramp-udp.md` | UDP | 20→40→80 CPS. The control: proves the DUT and harness hold load when connection reuse is not in play. | passes |
| `ramp-tls.md` | TLS | 10→20→40 CPS. The TLS load target. | passes |
| `tls-conn-carryover.md` | TLS | Two identical 20 CPS tiers. Regression gate for the connection-carryover bug below. | passes |

## Regression gate: TLS connection carryover

`tls-conn-carryover.md` exists because TLS load used to collapse at the second
tier, 100% failed, every call reporting:

```
| Category | Count | Detail |
|----------|-------|--------|
| sip | 179 | 179 × send failed: conn 127.0.0.1:5061 write err=use of closed network connection |
```

The scenario runs two *identical* 20 CPS tiers on purpose: identical load with
opposite outcomes proves the variable is the connection, not a load ceiling.

The cause was in the DUT config, not the harness. `tcp_connection_lifetime` was
set to `1`, so opensips tore down every TCP/TLS connection after one second — a
workaround for a stale-connection problem that `819cd92` had already fixed
properly. sipgo keeps one reused client connection per destination
(`connectionReuse` defaults true), so a trunk that dies every second means any
tier after the first writes into a closed socket. The same one-second lifetime
also expired connections mid-dialog underneath the 3s media hold, which is what
produced the intermittent ~5% `dut-srtp-passthrough` BYE flake.

If this scenario ever fails at tier 2 again, check `tcp_connection_lifetime` in
`e2e/opensips/opensips.cfg` first.

UDP is unaffected: connectionless, nothing to tear down.
