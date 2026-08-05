# Stress scaling to 10k CPS / 200k concurrent

## Goal

Reach **10,000 CPS, ~200,000 concurrent, 1,000,000 total calls/run** against the opensips DUT, **signaling-only, UDP**, on the existing goroutine-per-call engine. Matching/beating SIPp on the same box is a **non-gating baseline** aspiration, not a success gate.

## Success criteria (pass gate)

A tier is "achieved" when, at its target CPS and concurrency, the run holds **≥99% call success** sustained for **≥60s** as a **per-second time series** (not just an aggregate), with the bound attributed to the harness or declared DUT/host-limited. The Phase-2 harness must emit, per second over the steady window: achieved CPS, *successful* CPS, in-flight concurrency, dispatch underdrive, timeouts, retransmits, and UDP drops. Ramp tiers:

| Tier | CPS | Concurrent (≈CPS×hold) | Min pass % | Sustain |
|---|---|---|---|---|
| 1 | 1k | 10k | 99% | 60s |
| 2 | 3k | 30k | 99% | 60s |
| 3 | 5k | 50k | 99% | 60s |
| 4 | 10k | 100k | 99% | 60s |
| 5 | 10k | 200k | 99% | 60s |

(Pass % / sustain are the proposed bar — confirm against the real cert target before Phase 2.)

## The rtpengine problem (read first)

"Signaling-only" describes the harness (we send no RTP); it does **not** mean rtpengine is out of the path. If the opensips bench route invokes rtpengine on the INVITE SDP, rtpengine allocates a relay session + port pair **per call** regardless of whether RTP flows — so at 200k concurrent, rtpengine's session/port budget becomes the wall before sipmaid does, and one media IP cannot represent 200k relays. **Resolution (decided in Phase 0):** unsampled calls send **no-SDP INVITEs** — a free consequence of media gating, since the harness attaches an offer only when `mediaSess != nil` (diago.go:1513) — and the opensips bench DUT gates its three rtpengine calls (`rtpengine_offer` on initial INVITE and re-INVITE, `rtpengine_answer` on reply) on `has_body("application/sdp")` (opensips.cfg lines 89/134/153). No-SDP calls then bypass rtpengine entirely; functional SDP scenarios and the ≤2000 sampled-media subset keep it, unchanged.

## Media-path caveats (Phase-1 review)

The rtpengine bypass keys entirely on SDP presence, so two edge cases stay in-path and are out of scope for signaling-only stress:
- **`@body`-hardcoded SDP on an unsampled call.** Media gating suppresses only the *auto-attached* LocalSDP (gated on `mediaSess != nil`); an explicit `@body` SDP still attaches. Such an INVITE carries SDP, so it engages rtpengine and desyncs a media-less UAC from a media-building UAS. The default bench drives media via `@media` steps (handled by `stripMediaWork`), so it does not hit this — but `@body`-SDP scenarios are incompatible with sampling.
- **Bodyless re-INVITE on a media call.** The re-INVITE `rtpengine_offer` is gated on `has_body`, so a bodyless re-INVITE skips the NAT re-arm. Only relevant to media (sampled) calls that send bodyless re-INVITEs; not the signaling-only path.

## Constraints

- Evolve the goroutine-per-call Runner in place. **No separate FSM/stress executor** — the decision is gated on evidence (below), not assumed. 200k goroutines ≈ 1.6GB stacks (tolerable); the risk is **per-call timers and heap/object shape**, not goroutine count.
- Keep the full `.md` DSL, assertion engine, and `@`-features intact. They live in the shared core, not the goroutine.
- Scope the stress target to **UDP**. TCP/TLS at scale hits a client-side outbound ephemeral-port wall (~28k/dest-IP, one connection per call) out of scope here.
- The endpoint-lock bottleneck is already removed (v0.1.31, per-call `call.mu`).
- Measure-driven: remove the known-structural prerequisites (media socket, per-call timers), then profile to find the *unknown* next bound. Do not speculatively build sharding/role-plans before data.
- **Regression gate:** re-run the e2e functional suite (`just -f e2e/justfile test`, currently 21 scenarios) at the end of every phase.

## Design

The lock is gone, so latency is flat with concurrency. Known-structural walls come out first; then we measure, with an explicit attribution step so we never optimize the wrong process.

**Hard prerequisite — per-call RTP socket + hold semantics.** `initCall` binds a media socket per call whenever `mediaIP != nil` (always set at `Start`), consuming an ephemeral port pair per call and exhausting ~28k/IP far below 200k. Separately, `stripMediaSteps` deletes the whole media step for unsampled calls (99% at the 1% default), so a media-step hold collapses and concurrency (= CPS × hold) never builds. Both change in Phase 1.

**Known-structural — per-call timers.** `waitForPendingTx` spins a per-call 10ms ticker on the UAS setup path; `expectOn` arms a per-call `time.After(timeout)` that leaks a timer until it fires. Both are structural (not "unknown-until-measured") and convert to event-driven waits (signal on `pendingTx` insert; context-cancel + reusable timer) — surgical, within goroutine-per-call. Done in Phase 1 alongside media gating so the ramp measures a clean baseline and pprof timer-heap time (which reads as generic runtime cost) is not the first thing the profile trips over. **This decouples the engine decision from timer removal** (they are no longer sequenced against each other).

**Measurement + attribution.** The ramp harness runs each tier capturing, **per tier and per second**:
- *Harness:* pprof CPU + `runtime/trace` (split runtime vs app), heap objects + GC CPU, scheduler/netpoll latency, mutex/block profiles, RSS, FD count, goroutine count.
- *DUT:* opensips statistics (shm, tm timers, UDP worker load/queues), rtpengine sessions/ports (if in path).
- *Host / kernel net:* conntrack usage, `/proc/net/snmp` `Udp: RcvbufErrors/InErrors`, `softnet_stat`, `ss -u -i` queues, NIC/loopback drops, send-side `ENOBUFS`, per-process CPU.

For one-box attribution to be meaningful, **pin CPU**: harness and DUT on separate cores (taskset/cgroups), fixed `GOMAXPROCS`, IRQ/softirq affinity noted, runs repeatable. Between measurement and any fix, an **attribution gate** decides: is this tier's bound in the harness or the DUT/host? Only harness bounds proceed to a code fix.

**Engine decision gate.** A new engine is justified only if, after the top profiled harness offenders are addressed, pprof/trace still shows Go's timer heap, run-queue/scheduler latency, GC CPU, heap-object churn, netpoll, or mutex/block contention dominating — judged on that full metric set, not goroutine count alone.

**Fix candidates (Phase 3, gated on data):** single UDP reader → SO_REUSEPORT reader shards; `Runner`-per-inbound-call → compiled UAC/UAS role plans reusing send/expect/assert; sipgo per-call TX state + RFC timers (Timer B lingers 32s) → bounded/pooled; per-call footprint (100-slot channel, maps) → pooling / smaller queue. **Parity-preserving lever** (only if send-path binds): pre-render SIP templates for hot flows while running every RECEIVED message through the full assertion engine.

## Phase plan

0. **Pre-flight + deps.** Decide the rtpengine question (no-SDP INVITE vs bench route bypass). Stand up: opensips stats/MI access, rtpengine control stats + port-range config, root/sysctl for host tuning, a reproducible host-tuning + CPU-pinning script, pprof/`runtime/trace` capture wiring, and a load-report artifact that stores each tier's per-second time series + attribution evidence. Raise `nofile`/`ip_local_port_range`/`nf_conntrack_max` enough to avoid artificial early failures; record baseline DUT capacity as the attribution reference. Not tuning-to-target.
1. **Media gating + hold preservation + timer conversion.** Bind media only for sampled calls. Unsampled calls follow the Phase-0 rtpengine decision: **no-SDP (late-offer) INVITEs** when bypassing rtpengine via late offer, or an SDP offer only if a verified bench opensips route skips rtpengine — never a plain SDP offer that leaves rtpengine in-path. Hard-cap concurrent sampled media at **2000** (1% of 200k), skipping the sample rather than blocking on cap-hit. Preserve hold by making `stripMediaSteps` replace a stripped media step with a same-duration no-RTP wait (**runner-side, benchmark.go — no DSL change**). Convert `waitForPendingTx`/`expectOn` per-call timers to event-driven. Regression gate: e2e green.
2. **Instrumented ramp harness.** The ramp (tiers above) with the full per-tier/per-second harness + DUT + host-network instrumentation and CPU pinning. Establishes the baseline and names each tier's bound. Log any coverage caps (no silent truncation). Regression gate: e2e green.
3. **Attribute, then fix the top harness-side offender.** Apply the attribution gate; for a harness bound, fix the top profiled offender (reader sharding / role-plan / footprint). One offender per commit, re-profile after each. Regression gate: e2e green.
4. **Iterate to target + final OS tuning.** Repeat measure→attribute→fix until the tier table holds; apply remaining socket-buffer/port-range/conntrack tuning last.

Deferred until measurement proves they bind: full event-loop FSM, custom SIP parser, all-call RTP, per-call media isolation (observer/CN/RTCP — separate follow-up from v0.1.31).

## Decisions

- **rtpengine must be out of the signaling-stress path** (no-SDP INVITE or bench route bypass), else it is the named DUT wall — decided in Phase 0.
- **No new engine** unless the broadened evidence gate says otherwise. Risk is per-call timers + heap shape, not goroutine count. Timer conversion is Phase 1, decoupled from the engine decision.
- **UDP-only stress target.** TCP/TLS outbound-port wall out of scope.
- **Hold preservation is runner-side** (`stripMediaSteps` preserves duration), not a new DSL wait step.
- **Attribution requires CPU pinning** (harness vs DUT on separate cores) and a UDP-drop/kernel-net instrumentation set, not just conntrack + per-process CPU.
- **Pass gate is a per-second steady-state time series**, not an aggregate. The
  per-second series itself (achieved/successful CPS, in-flight, transport
  failures) ships now and exposes the steady-state window. The *automated*
  PASS/FAIL verdict drawn from it is a deferred follow-up with an explicit,
  committed policy — proposed: **≥95% of seconds hold target CPS+concurrency at
  ≥threshold success with no >2s contiguous gap below target.** Rationale: the
  throughput signal is inherently jittery (semaphore-gated dispatch, hold-lagged
  completions), so distinguishing jitter from a real dip is a *policy* choice,
  not a provably-correct function; any single rule has a counterexample. Until
  the policy lands, "sustained" is judged from the shipped series by eye or an
  external script.
- **"Beat SIPp" is a non-gating baseline**, not a success criterion.
- **Media gating + timer conversion are Phase 1** (known-structural); sharding/role-plans are Phase 3 (data-gated).
- **Per-call media isolation stays deferred.**
