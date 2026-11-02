# Benchmark throughput: 10k CPS on one host

## Goal

A loopback benchmark (UAC and UAS in one sipmaid process, 3 s hold, 1% media
sample) passes at 10,000 CPS and 40,000 concurrent calls on a 16-core host,
with the default Go GC settings.

## Baseline (v0.2.13, 2026-11-01)

| CPS | Concurrent | Pass | Peak UDP drops/s |
|---|---|---|---|
| 4,000 | 16,000 | 100% | 1,122 |
| 8,000 | 32,000 | 100% | 1,914 |
| 10,000 | 40,000 | 90.6% | 5,480 |
| 10,000, `GOGC=400 GOMEMLIMIT=40GiB` | 40,000 | 99.1% | 4,318 |

Every 10k failure is a lost message: "timeout waiting for status 200" at the
UAC, "timeout waiting for ACK" at the UAS. The process averaged 2 of 16
cores. GC took 22% of CPU and RSS reached 10 GB at 32k concurrent.

## Causes

0. **Dispatch burst.** The rate limiter's bucket held `cps` tokens, so each
   run (each ramp tier) started `cps` calls at once: 10,000 INVITEs in an
   instant and 20,000 calls in flight at t=1 s. Cold 10k runs on main pass
   52-53%.
1. **Socket receive buffer.** sipgo reads each UDP listener on one
   goroutine and parses each message inline. sipmaid opens the listener with
   `net.ListenPacket` and never sets `SO_RCVBUF`, so the kernel default
   (208 KB, a few hundred messages) is all that absorbs a stall of that
   goroutine. A GC pause overflows it.
2. **Per-call allocation.** By bytes allocated: the call's 100-slot
   `incoming` channel (`newCall`, 12.5%); a header map built for every sent
   and received message whether or not an assertion reads it
   (`captureLastReceivedOn`, `captureLastSent`, 12.4%); a copy of the
   scenario per call (`stripMediaWork`, 4.2%).
3. **Call removal scans every gate.** `removeCall` walks `inviteFinals`,
   which holds a gate per INVITE until its call ends, so each call's removal
   costs O(concurrent calls): 4.7% of CPU at 40k concurrent, growing with it.

## Design

### 1. Pacing and receive buffer

The limiter's burst is 10 ms of calls (`max(1, cps/100)`).

`openListener` sets the UDP listener's read buffer to 8 MiB. Linux caps the
request at `net.core.rmem_max` without error, so the endpoint reads back the
size it got (`SO_RCVBUF`) and logs a warning naming the sysctl when it is
below the request. No new annotation.

### 2. Allocation

- `incoming`: calls created per benchmark call (`initCall`: `OpenCall` and
  `serverCreateCall`) get a 16-slot channel. The functional call keeps 100.
  A benchmark call carries a handful of messages; a full channel blocks the
  sender (a sipgo handler goroutine), not the socket reader.
- Header maps are built when read. The call keeps the last sent and received
  message; `LastHeaders`/`LastSentHeaders` and the assertion paths build the
  map on first read and keep it. A message is not mutated after it is
  captured (checked per capture site in the phase).
- `stripMediaWork` runs once per run: `BenchmarkRunner` and `Responder`
  keep the stripped definition and hand it to `runRole`.

### 3. Call removal

`inviteFinals` becomes `map[callID]map[cseq]*inviteGate`. `removeCall`
deletes the call's entry; lookups and inserts index by Call-ID first.

## Out of scope

Parallel parsing in sipgo (upstream), `SO_REUSEPORT` sharding, splitting UAC
and UAS across processes, `@media.sample 0`, the achieved-CPS denominator.

## Phases

1. Pacing and receive buffer: 10 ms limiter burst; set and read back
   `SO_RCVBUF`, warn when capped. Cold 10k, default GC, two runs each:
   main 52%/53%, buffer only 79%/51%, pacing only 98%/55%, both 100%/100%
   with no UDP drops.
2. Gate map keyed by Call-ID; `removeCall` O(1).
3. Allocation: `incoming` 16 slots on benchmark calls, strip once per
   runner and responder. Allocation per call fell 7.7%, peak RSS 15.4 to
   13.1 GB; GC's CPU share did not move measurably. Lazy header maps are
   deferred: `captureLastSent` runs before the request is written, so a map
   built on read would show what the send path changes afterward.
4. Measure: the baseline ramp with default GC passes every tier, 500 to
   10,000 CPS, with no UDP drops; at 10k, 8,225 achieved and 31,723
   concurrent (CPS × 3 s hold; on main the burst pinned it at the limit).
   `removeCall` is gone from the profile. Compose DUT 47/47; DUT
   `ramp-udp` passes all tiers. README benchmark section gains the pacing,
   receive buffer and `rmem_max` notes.

## Decisions

- One host, default GC, as the target: tuning flags would hide the
  allocation cost the benchmark pays on every host.
- No sipgo fork: the read loop stays as sipgo has it.
