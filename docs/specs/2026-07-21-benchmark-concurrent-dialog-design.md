# Concurrent-Dialog Endpoint for Benchmarking Design

**Date:** 2026-07-21
**Status:** Approved for implementation (v3; two codex design rounds + codex phasing review). Executing on `feat/benchmark-concurrent-dialog` per `rules/implementation-flow.md`.
**Parent:** `docs/superpowers/plans/2026-05-16-benchmark-runner.md`, `docs/superpowers/specs/2026-05-14-sipmaid-v2-design.md` (Benchmark mode)
**Motivation:** Replace the SIPp docker load path in `../pee/e2e` (`just e2e bench [cps] [calls]`, scenarios `default_uac.xml` / `default_uas.xml`) with sipmaid's native benchmark runner. The runner exists but cannot place concurrent calls against a DUT: it rebinds each participant's fixed port per call and collides.

## Decision Record

<<<<<<< context
The benchmark runner (`pkg/runner/benchmark.go`) ships CPS rate limiting, concurrency cap, ramp, per-call duration, media sampling, latency percentiles, failure categories, markdown report, and setup/teardown wiring (`run.go:112-216`). It is unusable against a real SBC.

Reproduced (`sipmaid run` on a UAC/UAS bench, `@cps 5 @concurrency 5`):
```
diago "UAC": ListenAndServe error: listen udp 127.0.0.1:15060: bind: address already in use
Total Calls: 19 (success: 15, failed: 4)   Failures: runner 4
```

Root cause chain:
1. `run.go` `callFactory` creates a fresh `Diago` endpoint per call; `Stop()` closes the socket (`diago.go:3870`); the next call rebinds the same fixed participant port. Overlapping calls collide.
2. Fixed ports are required so the DUT routes to UAS. The `:0` fallback only triggers on empty bind, which a DUT cannot route to.
3. The endpoint is single-active-dialog: `dialog.Manager` keys dialogs by name with one `m.active` pointer (`manager.go:108-127`). The inbound request-receipt handler reads `dialogs.Active()` (`diago.go:843`); the emit-side helpers do too (`sendRequest` 1288, `sendCancel` 1920, `nextCSeq` 4116), so the single global active pointer pollutes both the receive and the send paths. Existing multi-dialog support (transfer, fork) is scripted-sequential, switched by `@dialog` / `ep.SetDialog` (`runner.go:133`), not concurrent demux.
4. Call-scoped state lives on the endpoint struct, spanning the whole message-matching, assertion, and media surface, not just a few fields: the `incoming` channel + stash used by `Expect` (`diago.go:80`, not concurrent-safe), `msgLog` + post-test audit (`diago.go:95`; `runner.go:331,350`), `lastHeaders`/`lastBody`/sticky SDP/STIR identity (`diago.go:102,113,162`), one `mediaSess`/`rtpSess` (`diago.go:733`), RTP observer / RTCP handler / recording slot (`diago.go:145,175,3748`), `pendingTx` keyed by method (`diago.go:86,844`), and TLS handshake state (`diago.go:152,772`). Two concurrent calls corrupt each other across all of it.
=======
Direction chosen through brainstorming (2026-07-21):

- **Concurrency model: shared endpoint, many dialogs — NOT a pool of single-dialog endpoints.** A port pool (bind N endpoints once, one call each, reuse) was considered and rejected: it caps concurrency at pool size and scales the single-threaded unit horizontally rather than making the core concurrent. Direction: "we are obviously going to want to scale out goroutines on a not-single-threaded core."
- **State model: per-dialog state with a concurrent-safe registry — NOT an actor/channel receive loop.** sipgo already spawns a handler goroutine per inbound transaction, and the benchmark already runs a goroutine per call. Concurrency exists at both ends for free. Each dialog is independent state with no shared aggregate to serialize, so a single-consumer actor loop is unjustified overhead. Partition state by call; guard only the registry map.
- **Unification: refactor `Diago` so both paths share one model — NOT a second endpoint implementation.** The functional/cert path creates one call context per participant (behavior-preserving); the benchmark creates N. `@dialog foo` becomes a named entry in the same registry the benchmark fills concurrently. This makes the load path the battle-tested path instead of a less-exercised parallel path.
||||||| codex review v1
Verified against the codebase (3 claims independently re-checked by Claude: 843 is inbound-receipt while 1288/1920/4116 are emit-side Active() reads; `incoming chan` diago.go:80 and stash are endpoint-global; `msgLog`/`lastHeaders`/`lastBody`/sticky SDP are endpoint-global fields).

BLOCKER 1 (UAS first-INVITE demux undefined, diago.go:843,893): spec says drop unknown inbound, but a DUT may rewrite Call-ID; UAS learns Call-ID only at INVITE receipt. First UAS INVITE is unmatched or races onto a wrong pre-opened call.
BLOCKER 2 (`Expect` endpoint-global, diago.go:80,671,3262,3656): one `incoming` channel + one stash; stash path explicitly not concurrent-safe. Call A consumes/stashes call B's response.
BLOCKER 3 (`msgLog`/audit endpoint-global, diago.go:95,3897; runner.go:331,350; benchmark.go:221): shared endpoint + per-call Runner makes each call audit all calls' messages. False unexpected-message failures.
BLOCKER 4 (assertion context endpoint-global: `lastHeaders`/`lastBody`/sticky SDP/STIR, diago.go:102,113,162; runner.go:200,1096): header/body/SDP/identity assertions read another call's last message.
HIGH (fork routing, diago.go:3491,3496; manager.go:255): not "to-tag generally" — UAC-side uses From-tag, branch-zero pinned via `forkRootState`; BYE/REFER/NOTIFY on forked branches can misroute.
HIGH (Manager reverse index, manager.go:27; state.go:537,796,843): cannot be a no-behavior-change step unless scan-based or updated on every identity mutation; stale index misses dialogs after tag/early-dialog/final capture.
HIGH (RTP observer/RTCP handler/recording endpoint-global, diago.go:145,175,3748; capture.go:328; runner.go:147): overlapping sampled media calls clobber each other's collectors / stop the wrong recorder.
HIGH (TLS connection-scoped, diago.go:772,795; runner.go:1114): `VerifyConnection` fires before Call-ID known; can't attribute per-call TLS without a connection->call map.
HIGH (CLI precedence, run.go:88,95; validate.go:181; cmd/sipmaid/run.go:21): validation runs first and requires positive duration; overriding only before `BenchmarkRunner.Run` means `--calls` can't make `@duration` optional.
HIGH (7-step migration not independently green, endpoint.go:34,88; runner.go:153,1114): moving media/TLS to Call before the Session API needs endpoint-level shims or it compile-breaks.
MEDIUM (citation mischaracterization, diago.go:843,1288,1920,4116): only 843 is inbound; 1288 sendRequest, 1920 sendCancel, 4116 nextCSeq.
MEDIUM (`pendingTx` method-within-call still ambiguous, diago.go:86,844,3199,3214): overlapping same-method server transactions in one call answer through the wrong tx.
MEDIUM (sipgo not read-only, transaction_layer.go:27,132,293): sipgo transaction stores mutate concurrently (internally locked); "shared fields read-only during run" is false.
MEDIUM (duration is dispatch-window, benchmark.go:120,158,163): `@duration`+`@calls` can drain past duration; `@calls`-only relies on per-call timeouts.
LOW (open question #2 stale, diago.go:295,1101,3004): `inviteAckKey` already carries `localTag`/2xx To-tag.
LOW (pcap endpoint-global, diago.go:135; capture/writer.go:54,127): shared-endpoint capture interleaves calls unless the report model accepts it.
=======
v2 response.

Accepted (inventory was under-scoped). The correct scope: the entire message-matching, assertion, and media-collection surface on `Diago` is endpoint-global single-call state and moves to `Call`. Endpoint keeps only: socket, UserAgent, Client, Server, TLS server config, and the registry. See the revised State inventory table.

BLOCKER 1 resolution — client-created vs server-created calls + autonomous UAS responder. Calls are not pre-opened with a null identity. A UAC call is *client-created*: identity minted when we send the INVITE, registered at send. A UAS call is *server-created*: the endpoint accepts any inbound initial INVITE, builds a `Call` from the identity present at receipt (Call-ID + tags), and registers it — the DUT's Call-ID rewrite is a non-issue because the UAS keys on what it actually received. The benchmark's per-call goroutine drives only the UAC leg; the UAS endpoint runs an autonomous responder derived from the UAS-side steps (answer, media, respond to BYE), exactly like SIPp's standalone `default_uas.xml`. sipmaid measures the UAC end-to-end view, so no UAC<->UAS correlation is tracked. Functional path is unchanged: one call, one Runner drives both legs sequentially, no correlation problem. This also resolves BLOCKER 2 — each `Call` owns its own inbound queue; the receive path routes each `incomingMsg` to the owning `Call` by identity, so there is no shared `incoming` channel across calls.

BLOCKER 3/4 accepted — `msgLog`+audit and `lastHeaders`/`lastBody`/sticky SDP/STIR move to `Call`; per-call audit iterates only that call's log; assertions read that call's last message.

HIGH TLS accepted and scoped: TLS handshake state is connection-scoped and fires before Call-ID. The pee bench path is UDP (no connection). Per-call TLS assertions under load are a non-goal; cert TLS assertions stay on the functional path. A connection->call map is added only if per-call TLS attribution is later required.

HIGH fork routing accepted: the identity index is role/direction-aware (local vs remote tag) and defers to the existing `forkRootState`/`EnsureBranch`/`Promote` for forked branches rather than replacing them. The index resolves initial-dialog demux; fork branch discrimination stays in `Manager` as-is. Claim "fork generalizes to to-tag" withdrawn.

HIGH Manager index accepted: the reverse index is maintained by `Manager` on every identity mutation (`Track`, tag capture, promote), not a bolt-on. Step 1 is "add the index + maintain it," explicitly with behavior tests, not "no behavior change."

HIGH CLI precedence fixed: overrides apply to the parsed `TestDefinition` before validation; the benchmark validation rule accepts a positive `@calls` as a valid stop condition in place of `@duration`.

HIGH migration reordered with shims: (1) introduce `Call` as a 1:1 container the endpoint delegates to (endpoint methods operate on the single current `Call`; `Endpoint` interface unchanged); (2) move state groups into `Call`, still 1:1, cert-green each; (3) add registry + server-created UAS calls + per-call inbound queues, functional path opens exactly one client call; (4) inbound routing by identity; (5) benchmark opens N client calls + autonomous UAS responder; (6) `@calls`/duration/CLI. Endpoint retains thin delegating methods as compatibility shims throughout.

MEDIUM accepted: root-cause #3 reworded (843 inbound; 1288/1920/4116 emit-side, which shows the global active pointer pollutes both receive and emit paths). `pendingTx` keyed per-`Call` by (method, CSeq). sipgo characterization corrected: its transaction layer is internally locked and safe for concurrent transactions; the unsafe state is the sipmaid wrapper. Duration semantics defined below.

LOW accepted: open question #2 removed (`inviteAckKey` already carries the To-tag). pcap stays endpoint-global for v2; shared-endpoint benchmark capture is interleaved-by-design, documented, not per-call.
||||||| codex review v2 (verification of v2 responses)
Verdict: v2 resolved the concepts but under-specified mechanisms; two net-new lifecycle blockers. Not blocker-clear.

FAILS 1 (autonomous UAS execution model): the Runner drives BOTH legs sequentially over `td.Steps` (`runner.go:103,119`) and emits controlled responses itself (`runner.go:454`); benchmark workers run `New(td,eps).Run` over both legs (`benchmark.go:221`). There is no autonomous responder to "derive" — it is a new execution model. Server-created calls also don't compose with the name-keyed `Manager`/fork state without the registry layer, and concurrent inbound INVITEs collide on method-keyed `pendingTx` (`diago.go:844`).
FAILS 2 (E4 not actually solved): `incomingMsg` carries no call identity (`diago.go:58`); producers push to the global `d.incoming` (`diago.go:1064,1120,1863,1970`); `Expect` pops first, then `matchMsg` resolves Call-ID/branch after dequeue (`diago.go:3262,3352,3487`). Inbound responses are pre-routed by Via branch via `txObservers` (`diago.go:235,266`), not dialog identity; tagless responses need that transaction fallback. v2 says it "lands E4" without specifying the partial-identity/transaction mechanism.
PARTIAL 3 (identity index): a full (Call-ID, local, remote) lookup misses first-tagged fork responses before `EnsureBranch` creates the branch; UAS role is set only on `EventInviteReceived` (`state.go:1075`), after the handler already picked `originDialog`. Index must be call-level and defer intra-call tag/branch to existing machinery.
FAILS 4 (migration facade): `Endpoint` is method-only (`endpoint.go:29`) but tests read internals directly — `d.incoming` (`diago_cseq_test.go:47`, `diago_fork_match_test.go:107`), `d.pendingMsgs` (`diago_cseq_test.go:89`), `d.dialogs` (`:236`), `d.mediaSess` (`diago_integration_test.go:206,259`). Moving fields breaks compilation unless shims or test rewrites are in each step.
PARTIAL 5 (CLI): hook belongs between `run.go:88` parse and `:95` validate; rule is at `validate.go:181`. Plumbing absent: no flags beyond `--tags`, no `BenchmarkConfig.Calls`, no parser `calls`; relaxing validation alone is unsafe without the `WithTimeout(ctx,0)` guard (`benchmark.go:120`).
NET-NEW BLOCKER: autonomous UAS server-created call lifecycle/GC missing — if the DUT never sends BYE, UAS calls/media/tx/registry entries live until endpoint shutdown.
NET-NEW HIGH: registry remove/close races undesigned beyond "mutex or sync.Map"; inbound BYE/ACK/late responses need a per-call terminal/refcount lifecycle.
NET-NEW MEDIUM: per-call media port budget needs a cap/preflight or explicit failure, else high concurrency measures local UDP exhaustion, not DUT behavior.
=======
v3 response.

Accepted; v2 was concept-right, mechanism-light. v3 names the mechanisms and adds the lifecycle/race design. The refactor is confirmed large and concurrency-critical; the E4 demux and Call lifecycle are prototyped under `-race` before the full migration.

1. Autonomous UAS execution model (FAILS 1). The benchmark splits into two roles, matching SIPp's separate UAC/UAS scenarios. A `ResponderPolicy` is compiled from the UAS-side steps (the messages the UAS is scripted to send: 100/18x/200, media, 200-to-BYE). The shared UAS endpoint registers the policy; each inbound initial INVITE server-creates a `Call` and runs the policy autonomously (answer -> media -> respond to in-dialog BYE), with no UAC-goroutine coupling. The per-call UAC goroutine runs the existing Runner over UAC-side steps only. The functional path is unchanged: one Runner drives both legs (one call, no concurrency).

2. E4 demux mechanism (FAILS 2). Demux-before-enqueue uses two routers because responses and requests carry different identity: responses route by Via branch through the existing `txObservers` (each client transaction is owned by the `Call` that created it, so a tagless 100/18x/2xx reaches the owning `Call`); requests route by Call-ID to the owning `Call`, and an unmatched initial INVITE server-creates one. `incomingMsg` gains an owning-`Call` reference set at routing time; each `Call` has its own queue; `Expect` pops from the `Call` queue, not `d.incoming`. Intra-call fork branch/tag discrimination stays in `matchMsg`/`EnsureBranch` after dequeue. This is the E4 the forking spec deferred; v3 owns it with the transaction-branch (responses) + Call-ID (requests) mechanism named.

3. Identity index is call-level (PARTIAL 3). `ByMessage` keys at Call-ID granularity; first-tagged fork responses resolve to the owning `Call` and defer to `EnsureBranch` for the branch. UAS initial-INVITE demux keys on Call-ID at receipt; role/branch is established by the existing `EventInviteReceived` transition on the server-created `Call`'s State.

4. Migration facade + tests (FAILS 4). Every step that moves a field either keeps a field shim/accessor on `Diago` delegating to the current `Call`, or bundles the mechanical rewrite of the internal-poking tests (`diago_cseq_test.go`, `diago_fork_match_test.go`, `diago_integration_test.go`) in the same commit. No step is "green" without those tests compiling. The migration list now names them.

5. CLI/stop-condition (PARTIAL 5). Confirmed consistent with Component 5, which already specifies `BenchmarkConfig.Calls`, parser `case "calls"`, and the `WithTimeout(ctx,0)` guard. v3 adds only the missing flag wiring and pins the override hook between `run.go:88` and `:95`.

6. Call lifecycle / GC (NET-NEW BLOCKER). Every `Call` has a bounded lifetime: removed on BYE completion; an idle reaper reaps on last-activity TTL (max of the call-duration budget and an idle grace); a hard cap bounds live UAS calls. Prevents unbounded growth when the DUT never sends BYE. UAC calls are closed by their runner on completion/timeout.

7. Registry teardown races (NET-NEW HIGH). The registry is not just a thread-safe map; each `Call` has a terminal state and refcount. Removal is two-phase: mark terminal (stop accepting new routes), then remove once in-flight routing drains. A late BYE/ACK/response after terminal is dropped with a debug log, never routed to a freed `Call`.

8. Media port budget (NET-NEW MEDIUM). Preflight caps concurrency against available UDP ephemeral ports (2 per call); exceeding it fails the run fast with `FailCategoryRunner` and a clear message, so results reflect DUT behavior, not local exhaustion. Replaces the former open question.
>>>>>>> v3

## Goal and scope

Let one shared UAC endpoint and one shared UAS endpoint carry N concurrent dialogs, so the benchmark runner places real load through a DUT over UDP, TCP, and TLS uniformly. Fold in the two smaller SIPp parity items: a call-count stop condition and CLI overrides for cps/calls/duration.

**In scope:**
- Extract call-scoped state off the `Diago` endpoint into a per-call context.
- Inbound demux by dialog identity (Call-ID + tags), layered over — not replacing — the existing fork branch routing (`forkRootState`/`EnsureBranch`/`Promote`), and role/direction-aware for the local-vs-remote-tag discriminator.
- A per-call session handle the runner drives, replacing the global active-dialog pointer.
- Migrate the functional/cert path onto the same model, behavior-preserving.
- `@calls N` count-stop; `@duration` optional when `@calls` set; `--cps` / `--calls` / `--duration` CLI overrides.

**Non-goals:**
- Distributed / multi-host load generation.
- Changing the assertion, media-analysis, or report formats.
- SIPp-identical transport tuning knobs (`-max_retrans`, `-recv_timeout`); sipgo/diago own retransmit and timeouts.
- TLS/media assertions under load beyond the existing 1% sampling.

## Architecture

`Diago` today conflates two lifetimes. Split them.

```mermaid
flowchart TB
  subgraph EP["Endpoint (shared, one per participant)"]
    UA["sipgo UserAgent"]
    CL["sipgo Client"]
    SV["sipgo Server + socket"]
    REG["Call registry<br/>(identity -> Call, name -> Call)"]
  end
  subgraph C1["Call (per dialog)"]
    D1["dialog.State"]
    M1["mediaSess / rtpSess"]
    T1["pendingTx (this call)"]
    TL1["TLS handshake state"]
  end
  subgraph C2["Call (per dialog)"]
    D2["dialog.State"]
    M2["mediaSess / rtpSess"]
    T2["pendingTx (this call)"]
    TL2["TLS handshake state"]
  end
  SV -->|"inbound msg -> resolve by Call-ID+tag"| REG
  REG --> C1
  REG --> C2
```

- **Endpoint** owns the socket, UserAgent, Client, Server (sipgo, internally locked and concurrent-transaction-safe), TLS server config, and the call registry. Created once at `Start`; its own fields are set at `Start` and not reassigned during the run.
- **Call** owns one dialog's state and its entire message-matching / assertion / media surface. Created when a call starts (client-created on send, or server-created on inbound initial INVITE), removed when it ends.
- **Registry** maps inbound messages to the owning Call by identity.

### State inventory

Codex review v1 established the inventory is not a few fields but the whole per-call surface. Endpoint keeps only shared infrastructure; everything call-scoped moves to `Call`.

| State | Today | Target |
|---|---|---|
| socket, UA, Client, Server, TLS server config | endpoint | endpoint (unchanged; sipgo tx layer is concurrent-safe) |
| `incoming` channel + stash (`Expect`) (`diago.go:80`) | endpoint, single-call, not concurrent-safe | per-Call inbound queue |
| `msgLog` + post-test audit (`diago.go:95`; `runner.go:331,350`) | endpoint, single-call | per-Call log; audit iterates only that call |
| `lastHeaders` / `lastBody` (`diago.go:103,104`) | endpoint, single-call | move to Call |
| sticky local/remote negotiated SDP (`diago.go:113,115`) | endpoint, single-call | move to Call |
| STIR identity state (`diago.go:162`) | endpoint, single-call | move to Call |
| RTP observer / RTCP handler / recording slot (`diago.go:145,175,3748`) | endpoint, single-call | move to Call |
| `mediaSess` / `rtpSess` (`diago.go:733`) | endpoint, single | move to Call (per-call RTP ports) |
| `pendingTx` (keyed by **method**) (`diago.go:86`) | endpoint, single-call | per-Call, keyed by (method, CSeq) |
| `pendingInvites` (keyed by `*State`) | endpoint, per-dialog | move to Call |
| `inviteAckRouting` (Call-ID+CSeq+To-tag, already) | endpoint, per-call | move to Call |
| TLS handshake state (`diago.go:152,772`) | endpoint, single | connection-scoped; see TLS note |
| pcap writer (`diago.go:135`) | endpoint, concurrent-safe | stays endpoint-global for v2 (interleaved capture, documented) |
| dialog map / `active` pointer | `Manager` on endpoint | registry; drop global `active` |

Media is the largest mechanical change (~15 `d.mediaSess` sites, `diago.go:1510,2775,3673,3809,3837,...`). Each concurrent call allocates its own RTP/RTCP ports; expected for load.

**TLS note:** TLS handshake state is connection-scoped, and `VerifyConnection` fires before any SIP Call-ID exists (`diago.go:772`), so it does not move cleanly to `Call`. The pee bench path is UDP (no connection). Per-call TLS assertions under load are a non-goal; cert TLS assertions stay on the functional path. A connection->call map is added only if per-call TLS attribution is later required.

## Components

### 1. Dialog identity index (`pkg/dialog/manager.go`)

Add a reverse index resolving an inbound message to a dialog State:

- `ByMessage(callID string, localTag, remoteTag string) (*State, bool)` — resolve the initial-dialog State by identity, role/direction-aware (which tag is local vs remote depends on UAC/UAS role), maintained by `Manager` on every identity mutation (`Track`, tag capture, `Promote`) so the index never goes stale.
- The name-keyed map (`dialogs[name]`) stays for scripted `@dialog` reference. Identity index and name index coexist; both point at the same `*State`.

The index resolves initial-dialog demux only. Fork branch discrimination is unchanged: forked branches on one Call-ID stay routed by the existing `forkRootState` / `EnsureBranch` / `Promote` machinery (`manager.go:104,201,255`), which the index defers to. The earlier v1 claim that fork "generalizes to to-tag" is withdrawn.

### 2. Call context extraction (`pkg/endpoint/diago.go`)

Introduce a `call` struct holding the per-dialog fields above. The endpoint holds `registry` of calls. Inbound handlers (`blockingHandler`, response handler, OnAck, OnBye) resolve the owning call by identity instead of reading `dialogs.Active()`, then operate on that call's state.

`Stop()` no longer closes the socket per call. Call teardown removes the call from the registry and closes only that call's media session. Endpoint `Close()` (new) tears down the socket at end of run.

### 3. Client-created vs server-created calls, and the UAS responder

A call is never pre-opened with a null identity (the flaw codex BLOCKER 1 exposed: a pre-opened UAS session has no Call-ID to key on, and a DUT may rewrite the Call-ID before the leg reaches UAS).

- **Client-created call (UAC leg):** identity is minted when we send the initial INVITE and registered at send. Each inbound response resolves to it by identity.
- **Server-created call (UAS leg):** the endpoint accepts any inbound initial INVITE, builds a `Call` from the identity present at receipt (Call-ID + tags), and registers it. The DUT's Call-ID rewrite is a non-issue because the UAS keys on what it actually received.

The runner drives calls through a per-call session handle instead of a global active dialog: `Session.Send`, `Session.Expect`, `Session.Media`, `Session.Close`. Each `Session` owns its own inbound queue.

**Inbound demux mechanism (E4).** Codex review v2 established that "route by identity before enqueue" is not achievable directly, because `incomingMsg` carries no identity today (`diago.go:58`), producers push to the global `d.incoming` (`diago.go:1064,1120,1863,1970`), and responses are pre-routed by Via branch through `txObservers` (`diago.go:235,266`), not dialog tags — a tagless 100/18x has no To-tag to key on. v3 routes with two paths, both before enqueue:

- **Responses → by Via branch** via the existing `txObservers`: each client transaction is owned by the `Call` that created it, so any response (including tagless provisionals) reaches the owning `Call`'s queue.
- **Requests → by Call-ID** to the owning `Call`; an unmatched **initial INVITE** server-creates a `Call` from the received identity (the UAS path); an unmatched in-dialog request is dropped.

`incomingMsg` gains an owning-`Call` reference set at routing time; `Expect` pops from the `Call` queue, not `d.incoming`. Intra-call fork branch/tag discrimination stays in `matchMsg`/`EnsureBranch` after dequeue. This is the true concurrent `Expect` (E4) the forking spec deferred; v3 owns it.

**Benchmark execution model — two roles (SIPp-shaped).** The per-call goroutine drives only the UAC leg (client-created), running the existing Runner over the UAC-side steps. The UAS side is **not** driven by that goroutine: the Runner today drives both legs in lockstep (`runner.go:103,119,454`), so an autonomous UAS is a new execution role, not a derivation. v3 compiles a `ResponderPolicy` from the UAS-side steps (the messages the UAS is scripted to send: 100/18x/200, media, 200-to-BYE); the shared UAS endpoint registers it and, on each inbound initial INVITE, server-creates a `Call` and runs the policy autonomously. sipmaid measures the UAC end-to-end view, so no UAC<->UAS correlation is tracked, matching SIPp's standalone `default_uas.xml` — the topology pee already runs.

**Functional path:** unchanged. One call, one `Runner` drives both legs sequentially (`@dialog foo` selects a named session); no correlation problem because there is exactly one call in flight, and no `ResponderPolicy` (the Runner scripts the UAS directly).

### 4. Concurrency and race model

- Endpoint shared fields: set at `Start`, not reassigned during run. The sipgo Client/Server transaction layer mutates internally but is its own concurrency-safe store (`transaction_layer.go:27,132,293`), safe for concurrent transactions from many calls.
- Registry: not merely a thread-safe map. Each `Call` has a terminal state and a refcount. **Two-phase teardown:** mark terminal (stop accepting new routes), then remove once in-flight routing drains. A late BYE/ACK/response arriving after terminal is dropped with a debug log, never routed to a freed `Call` (the route-after-close race codex review v2 raised).
- **Call lifecycle / GC.** Every `Call` has a bounded lifetime: UAC calls close on runner completion/timeout; server-created UAS calls close on BYE completion, and an idle reaper reaps them on a last-activity TTL (max of the call-duration budget and an idle grace) with a hard cap on live UAS calls — so a DUT that never sends BYE cannot leak calls/media/tx/registry entries.
- Per-call state: owned by one call. Cross-call concurrency touches disjoint state, so no new shared aggregate. Within a call, concurrency degree is unchanged from today (runner goroutine vs. inbound handler goroutine), already synchronized by `State.identityMu`.

Net: partition state by call; guard the registry and the per-call terminal lifecycle. Consistent with "design around race conditions from the start; one goroutine/owner per state" — no retrofit of locks onto shared aggregates because the aggregate is removed.

### 5. Benchmark stop conditions (`pkg/types`, `pkg/parser`, `pkg/runner/benchmark.go`)

- Add `BenchmarkConfig.Calls int` and parser `case "calls"`.
- `@duration` becomes optional when `@calls` is set. Today `Run` does `context.WithTimeout(ctx, bc.Duration)`, so a zero duration exits immediately (`benchmark.go:120`). Guard: if `Calls > 0` and `Duration == 0`, run until `Calls` calls have completed with no wall-clock deadline; if both set, whichever comes first; if only `Duration`, unchanged.
- Stop semantics: stop dispatching after `Calls` dispatches, then drain in-flight (existing semaphore drain, `benchmark.go:163-167`).

### 6. CLI overrides (`cmd/sipmaid/run.go`, `run.go`)

Add `--cps`, `--calls`, `--duration` flags. When set, they override the matching `BenchmarkConfig` fields on the parsed `TestDefinition` **before validation** (`validate.go:181`), not just before `BenchmarkRunner.Run` — otherwise validation rejects the spec before the override lands. The benchmark validation rule is relaxed so a positive `@calls` (from file or `--calls`) satisfies the stop-condition requirement in place of `@duration`. Mirrors `just e2e bench [cps] [calls]`. `--tags` stays.

## Data flow: one concurrent call

```mermaid
sequenceDiagram
  participant BR as BenchmarkRunner
  participant UAC as UAC endpoint (shared)
  participant DUT
  participant UAS as UAS endpoint (shared)
  BR->>UAC: OpenCall -> client Call A (identity minted at send)
  Note over UAS: autonomous responder; no pre-opened call
  UAC->>DUT: INVITE (Call-ID cid-A)
  DUT->>UAS: INVITE (Call-ID cid-A')
  Note over UAS: initial INVITE server-creates Call B from cid-A'
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  Note over UAC: registry resolves cid-A -> Session A
  UAC->>DUT: ACK
  DUT->>UAS: ACK
  BR->>UAC: Call A.Close (remove from registry)
  Note over UAS: Call B closes on BYE completion
```

## Error handling

- Call open failure (media port exhaustion) → `FailCategoryRunner`, existing categorization (`benchmark.go:267`).
- Inbound **initial INVITE** with no matching call → server-create a UAS Call from its identity and register it (the autonomous responder path).
- Inbound **in-dialog** message with no matching call in the registry → drop with a debug log; do not fall back to a global active dialog (the fallback is the bug being removed).
- Registry leak guard: every opened call is closed in a deferred path even on failure.

## Phase plan

Executed per `rules/implementation-flow.md`: isolated worktree on `feat/benchmark-concurrent-dialog`, each phase implemented then gated by a Codex `review --uncommitted` pass + user approval before one signed commit. The cert suite (`go test ./...`, and `-tags integration` where relevant) stays green at every committed phase. The fork/transfer/PRACK cert tests route through `Active()` / `SetDialog` and are the regression surface.

Order and rationale reflect the codex phasing review (2026-07-28): parity lands first (independent of concurrency); the throwaway E4 spike is not its own reviewed phase (its proof is the committed `-race` tests gating phase 5); server-created UAS calls cannot land without their lifecycle/teardown, so those merge.

0. **Spec baseline.** Commit this spec (design already codex-reviewed twice). Code untouched.
1. **`@calls` + CLI overrides.** `BenchmarkConfig.Calls`, parser `case "calls"`, validation accepts a positive `@calls` as a stop condition, `--cps/--calls/--duration` applied pre-validation, and the `WithTimeout(ctx,0)` guard. No endpoint changes. Cert invariant: duration-only benches unchanged; calls-only validates and drains.
2. **`Call` shell + `Manager.ByMessage` index.** Single-current-call facade the endpoint delegates to; identity index maintained on every mutation. Behavior-preserving; creates the compile boundary for later field moves. Cert invariant: `Endpoint` interface stable; internal-poking tests still compile.
3. **Extract non-media call state.** Move `incoming`/stash, `msgLog`/audit, `lastHeaders`/`lastBody`, sticky SDP/STIR, `pendingTx`, `pendingInvites`, ACK routing into `Call`, still 1:1, each field with its shim or test-rewrite. Cert invariant: sequential Runner audit/assertions byte-equivalent. Sub-commit by group for review size.
4. **Extract media call state.** Move `mediaSess`/`rtpSess`, RTP observer, RTCP handlers, recording behind current-call shims. Cert invariant: existing RTP/SRTP/capture tests pass.
5. **Registry + E4 demux + lifecycle (highest risk).** Per-call registry, per-call queues, response routing by Via branch (`txObservers`), request routing by Call-ID, server-created initial-INVITE UAS calls, two-phase terminal teardown + refcount, GC reaper. **Commit-evidence gate:** `-race` clean, cert suite green, registry route/remove race tests, two concurrent fixed-port dialogs with distinct Call-IDs, tagless-response routing via Via branch, live-call count returns to zero after BYE + reaper. Inline, high-attention.
6. **Shared benchmark + autonomous UAS.** Replace the per-call endpoint factory with shared endpoints + session open; split the UAC worker flow from the UAS `ResponderPolicy`; media-port preflight; concurrent bench integration tests. First product behavior change and the first "concurrent calls through a DUT works" milestone. Cert invariant: no `bind: address already in use`; exact `@calls`; existing mock benchmark tests pass.

### Phase 5 routing design (codex-vetted 2026-07-30)

Central decision: **per-call `dialog.Manager`, endpoint Call-ID→call-context registry.** One shared Manager cannot hold N concurrent calls — dialogs are name-keyed (`"default"`) and fork maps (`forkRootState`, `primaryTag`) are keyed by parent name, so concurrent calls collide (`manager.go:27,32`). So `dialogs` moves into `call`; the endpoint owns a registry for call-level routing. Two-level routing: endpoint resolves the owning call by identity, then the call's Manager + `ByMessage`/fork machinery resolve the dialog/branch (fork resolution stays inside the owning call — `ByMessage` already includes pinned `forkRootState` post-`Promote`).

Guardrails codex flagged (all must hold to stay cert-green):
- **Initial-INVITE reuses `currentCall` in the 1:1/functional path — never server-create a second call.** At receipt the UAS dialog carries its own generated Call-ID (`state.go:870`), so `ByMessage` will not match, and `pendingTx` is `currentCall`-keyed (`diago.go:2680,3176`) — server-creating a second call there polls the wrong `pendingTx` and breaks response sending. Server-create only for genuinely new inbound calls (benchmark UAS with no registered Call-ID).
- **Registry is Call-ID → call *context*, not 1:1.** A transfer scenario owns multiple Call-IDs in one call context (runner CSeq pairing is dialog-name scoped, cleanup iterates all dialogs — `runner.go:81,959`); each Call-ID the context's Manager owns registers to that context. Benchmark templates are single-dialog (documented constraint); the functional path keeps multi-dialog.
- **Producer sites capture the owning call, not global `currentCall`/`incoming`** (ACK `diago.go:1046,1064,1082`; response `1735,1825`; CANCEL `1928,1932`).
- **Responses stay branch-routed via `txObservers`** (primary); Call-ID only as fallback/direct-tx — routing all responses by Call-ID loses the transaction-origin context `EnsureBranch`/`Promote` need. Responses are already call-scoped once the observer closure captures the owning call.
- **A call-scoped `Session` handle** is required so the runner drives a specific call; endpoint-level `Send`/`Expect`/`SetDialog`/`DialogManager` assume one active call (`diago.go:3850`).
- Per-call state still to move (beyond Phase 3 + Phase 4 media): the `incoming`/`pendingMsgs` matcher queue and the `dialogs` Manager (both test-poked — bundle test rewrites).

**Test-poking caveat (phases 3–4):** package tests read `Diago` internals directly (`d.incoming` `diago_cseq_test.go:47`, `diago_fork_match_test.go:107`; `d.pendingMsgs` `diago_cseq_test.go:89`; `d.dialogs` `:236`; `d.mediaSess` `diago_integration_test.go:206,259`), so no field move is "green" without a field-level shim or the mechanical test rewrite in the same commit — the `Endpoint` interface facade alone does not keep tests compiling.

**Dependency on deferred forking work:** the per-call inbound-queue demux is the concrete form of true concurrent `Expect` (E4), which the forking spec (`docs/specs/2026-05-27-forking-design.md`) explicitly deferred on the grounds that serialized `Expect` sufficed for scripted tests. Concurrent benchmarking removes that assumption, so this design lands E4 — the largest implementation surface and highest residual risk (phase 5).

## Testing

- Unit: `Manager.ByMessage` resolution including fork branch tag disambiguation; per-call `pendingTx` isolation; registry insert/lookup/remove under `-race`.
- Integration (default build, loopback): two concurrent dialogs on one shared UAC + one shared UAS, distinct Call-IDs, assert no cross-talk (BYE for call A does not tear down call B). Port range disjoint from existing suites (`endpoint 15070-15096`, `runner 15080-15082`).
- Integration (bench): shared-endpoint run at `@cps`/`@concurrency` with `@calls`, assert zero `bind: address already in use`, achieved CPS within tolerance, and `Calls` total.
- Regression: full cert suite green after each migration step.
- `go test -race ./...` required.

## Open questions

1. Session API surface: a distinct `Session` type vs. threading a call handle through the existing `Endpoint` methods. Which minimizes churn against `pkg/runner` and the `endpoint.Endpoint` interface / `Mock`?
2. Does the functional path keep `SetDialog` name-switching as sugar over the session registry, or is it fully replaced by named sessions?

(Former media-port-budget question is resolved: v3 preflights concurrency against the UDP ephemeral range, 2 ports/call, failing fast with `FailCategoryRunner` — see concurrency section. Former `inviteAckRouting` To-tag question is closed: `inviteAckKey` already carries the To-tag.)

(Former question #2 — landing the `inviteAckRouting` To-tag rekey — is closed: `inviteAckKey` already carries `localTag`/the 2xx To-tag, per the codex review v1 block above.)
