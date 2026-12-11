# AGENTS.md

## Project

SIP/RTP test framework where each test is a Mermaid sequence diagram in a `.md`
file. Pure Go on `sipgo` (SIP) and `diago` (media). Validates SBC/DUT behavior:
signaling, SDP, TLS, RTP media, plus benchmark load testing. Module
`github.com/46labs/sipmaid`, Go 1.26 minimum, built with 1.27.5. Test syntax (annotations, assertion
keywords, media checks) is documented in `README.md`.

## Architecture

One stage per package:

```mermaid
flowchart LR
  MD[".md Mermaid"] --> P[pkg/parser]
  P --> T[pkg/types AST]
  T --> V[pkg/validate]
  V --> R{Benchmark?}
  R -->|no| RUN[pkg/runner Runner]
  R -->|yes| BR[pkg/runner BenchmarkRunner]
  RUN --> EP[pkg/endpoint]
  BR --> EP
  EP --> REP["pkg/report markdown + --json"]
```

- `pkg/parser`: Mermaid sequenceDiagram (raw or fenced) into `types.TestDefinition`. `%% @key value` and `Note @key value` annotations carry all config.
- `pkg/types`: the AST. `TestDefinition` -> `Participant` + `Step` + optional `Benchmark`. Steps are `Send`, `Response`, or `Media`. No execution logic here.
- `pkg/runner`: sequential per-test executor (`Runner.Run`). One step at a time, stops remaining steps on first failure, still runs dialog cleanup and post-test message audit. `BenchmarkRunner` is the separate concurrent path (CPS rate limit via `golang.org/x/time/rate`, ephemeral endpoints per call via `CallFactory`). Each server participant answers through a `Responder` (`OnNewCall`), judged against the same threshold and reported apart (`BenchmarkResult.Server`): no server call is matched to a client call. Both roles run role-scoped (`SkipForeignSteps`: another role's steps, plays and media assertions are its own) with media as a diagnostic sample (`MediaDiagnostic`); a call's latency is its steps, and it frees its concurrency slot once its dialogs end (`OnCallEnd`), before the audit.
- `pkg/endpoint`: `Endpoint` interface over SIP/media. `Session` is the real implementation, one call on a `Diago` socket; `Diago` embeds the `Session` of its functional call and adds `Start`, `Stop` and the endpoint-wide setters; `Mock` is the test double, reporting zero values where it keeps no state. All three carry compile-time `var _ Endpoint` checks. The runner only knows the interface. `Diago` is split by concern: `diago.go` (type, call registry, accessors, `Stop`), `diago_start.go` (listener, UA, client, TLS), `diago_send.go` (UAC requests, `sendOp`), `diago_respond.go` (UAS responses, `respondOp`), `diago_receive.go` (inbound handlers, re-INVITE classification, expect and match), `diago_body.go` (SDP and multipart bodies), `diago_media.go`, `diago_stir.go`.
- `pkg/dialog`: per-dialog state machine (`Phase` x `Event` table in `state.go`). `@dialog` switches context; `{dialog.name.field}` resolves against it.
- `pkg/assert`: one evaluator per domain (header, sdp, tls, body). `pkg/media` evaluates RTP/RTCP stream checks against collected stats.
- `pkg/sipmime`: multipart body assembly and parsing. Named to avoid shadowing the stdlib `mime` it wraps. `SDPFromBody` is the single extraction point every SDP-consuming site funnels through; a multipart body with zero or 2+ SDP parts yields none by design.
- `pkg/capture`: the pcap writer behind a functional run's per-endpoint captures (`results/<name>/<participant>.pcap`, off with `@capture none`): UDP SIP and plain RTP/RTCP as synthesized UDP packets; SIP over TCP/TLS/WS and SRTP media are not written.
- `pkg/stirshaken`: STIR/SHAKEN (RFC 8224, 8225, 8226): PASSporT signing and verification, the Identity header, certificate fetch, CRLs and TNAuthList.
- `pkg/setup`: `Registry` of named `setup.Func` hooks for DUT provisioning, plan `Check`s, and `Action`s a scenario runs between steps (`@action`, run before the step below it and before its `{var}` resolution; a `@wait` on the step waits after them). `pkg/variables`: `{var}` substitution. `pkg/generate`: benchmark number generation. `pkg/report`: the result types the runner fills (`FunctionalResult`), the console view, markdown, plus the `--json` run report (`run.go`). `pkg/audio`: PCM cross-correlation (best over a half-second lag window; repeated plays scored one by one through an FFT, `plays.go`), Ogg Opus demuxing, and the G.722 encoder and decoder at 8 kHz (`g722.go`). G.722 is ADPCM, so a call keeps one encoder per writer (SSRC) for what it sends and one decoder per received and sent SSRC (`pkg/endpoint/g722.go`, on the call's `rtpPath`), fed every packet in sequence on a session that negotiated G.722 (a late one stays out, as `recordCursor` skips it); `remoteSDP` gives a static or differently cased PT 9 diago's `G722` rtpmap; observers that implement `AudioRTPObserver` and the recorder get the decoded audio.
- `pkg/sdp`: the one SDP reader and rewriter (`Split`/`Join`, `Formats`, `Direction`, `Cryptos`, `ParseOrigin`, `Has`, `EditAudio`, `EditOrigin`, the `Suites` table). Readers accept CRLF or LF, read the first audio section with a port, and take an attribute from that section or, failing that, the session (RFC 8866 §5.13); a payload type counts only when the `m=` line lists it, static types by RFC 3551, names compare in any case. Rewriters edit the audio section only and emit CRLF; `EditCryptos` on a body is the key normalizer and reaches every `a=crypto` line, since diago reads them all. `AudioOnly` keeps a sole declined audio section so an answer keeps the offer's `m=` count. `pkg/sdp/sdptest` holds the shared bodies every package pins its readers against (`-sdptest.update`). diago negotiates one audio section and reads every `a=` line as session-wide, so `applyRemoteSDP` hands it the audio section only; every received description is kept on the call per dialog (the media owner's `inbound`) and an answer declines the other sections of its dialog's offer with port 0 at their offered position, repeating the audio mid. `video=recvonly` adds the browser's receive-only video section to a WebRTC offer (`webrtc.Decorate`).
- `pkg/endpoint` media: one `mediaOwner` goroutine per call runs every change to the call's media session, RTP session and received descriptions; readers load its published `mediaView`. The packet reader and writer ride a stable `rtpPath`, so observers swap in without rebuilding them (`media_owner.go`). A re-INVITE's SDP, or a new dialog's INVITE once RTP is armed, negotiates on a fork of the media session and the owner switches RTP to it at the commit point (`media_exchange.go`, spec `docs/specs/2026-10-14-reinvite-media-update-design.md`).
- `pkg/rtpmux`: the RTP and RTCP `net.PacketConn` pair diago reads over one flow, fed by its owner: the WebRTC ICE conn, or for `rtcp_mux=true` the plain call's RTP socket (`pkg/endpoint/rtptransport.go`). RTCP is told apart by payload type (RFC 5761 §4). The plain mux follows the committed remote description: `applyRemoteSDP`, and a re-INVITE's commit.
- `pkg/webrtc`: the media stack behind `media=webrtc` and `ice=true`. A pion/ice agent over one UDP socket, an RFC 7983 demux that turns the selected pair into the RTP and RTCP `net.PacketConn`s diago expects, and the SDP decoration/validation for ICE, DTLS-SRTP and rtcp-mux. diago keeps RTP, SRTP and RTCP; `pkg/endpoint/webrtc.go` wires the two. An `ice=true` call gets a plain leg (`webrtcLeg.plain`): no DTLS, RTP armed once ICE connects, re-INVITEs fork as on a plain call, and an ICE restart or drop fails the call. Against an `a=ice-lite` peer the full agent controls. WebRTC-side assertions (`srtp=dtls`, `ice=connected`) read endpoint state, not SDP.

Two entry points: `cmd/sipmaid` is a thin cobra CLI with no logic; the root
package `sipmaid` (`sipmaid.go`, `run.go`) is the embeddable API
(`RegisterSetup`, `RegisterCheck`, `Run`) that external Go projects import to
register provisioning hooks and plan checks.

Test plans (spec `docs/specs/2026-10-21-test-plans-design.md`): a `.md` whose
Mermaid block is a `flowchart` (`parser.IsPlan`). `parser.ParsePlan` reads its
`%% @` keys and `@run`/`@check`/`@include` entries, each attached to the node
declared on the line above; `validate.ValidatePlan` splices includes and
validates every scenario; `plan.go` preflights, provisions once, runs entries
with the plan's variables, tears down under `@teardown.timeout`, and writes
`results/plans/<name>.md` (`report.RenderPlan`). `Run` routes named plans
there; a directory argument skips them.

## Setup

```bash
nix develop                     # or direnv allow; pins Go 1.27, golangci-lint, govulncheck, just
go build ./cmd/sipmaid          # produces ./sipmaid (gitignored)
```

Build dependencies from source; do not query system package managers. Bind
servers to `0.0.0.0`.

## Run

```bash
./sipmaid validate tests/*.md   # parse + validate, no execution
./sipmaid run tests/            # run all .md tests in a dir
./sipmaid run --tags smoke t/   # filter by @tags
./sipmaid run tests/plans/example.md   # a plan; needs its hooks registered (embedding binary)
```

Releases: a `v*` tag runs `.github/workflows/release.yml`, GoReleaser
(`.goreleaser.yaml`) building linux/darwin amd64/arm64 archives and the
`ghcr.io/46labs/sipmaid` image (`Dockerfile`, distroless static nonroot by
digest, fed GoReleaser's prebuilt binaries; not a standalone build). CI's
`release-snapshot` job runs `goreleaser check` and `release --snapshot`.
`sipmaid version` prints the ldflags version and commit.

Functional `run` writes a markdown report per test to `results/<name>.md`
(`--results-dir` / `WithResultsDir` moves `results/`).

## Test

```bash
go test ./... -race                              # every test; loopback only, no SIP infra
go test ./pkg/parser/ -run TestParse_Benchmark   # single test
go vet ./...
golangci-lint run                                # .golangci.yml: standard set, the simplification pass's linters, paralleltest and nolintlint
SIPMAID_CORPUS=~/.local/dev/pee/e2e/sip go test . -run TestCorpus   # parse + validate a scenario tree
go test . -run 'TestScenarios|TestReportGolden' -update             # rewrite tests/golden and testdata/report
```

Tests carry no build tags: the loopback call tests (`pkg/endpoint`'s
`newPair`, `pkg/runner`'s `integration_test.go`) run in the one build CI runs.
The few fixed loopback ports sit in a range per package (endpoint
`15078-15079`, runner `15080-15082`); keep them disjoint so `go test ./...`
stays parallel-safe.
`TestPlans` runs `tests/plans/example.md` (with `more.md` included) on
loopback, registering the `example.provision` hook and `example.verify` check;
its scenarios in `tests/plans/scenarios/` take their binds from the plan's
variables, so they run only in a plan.
`TestScenarios` (root package) runs every `tests/*.md` without a DUT through
`Run`, each in parallel with its 15060/15062 binds moved to a free pair of its
own and its reports in its own results dir, and compares the SIP each
endpoint captured with `tests/golden/<scenario>.txt`. Dynamically chosen test
ports come from below the kernel's ephemeral range, so no other process takes
them between probe and bind, and below the compose rtpengine's 30000-30099:
`freeUDPPort` (pkg/endpoint) 20000-24999, `TestScenarios` 25000-29999, the
pkg/runner loopback benchmark tests 17000-17999. Fixed root-package binds sit
in 16090-16285, one test each; new tests allocate instead.

## Code Conventions

### General

- Library-first: prefer existing packages over custom implementations.
- No code without a plan. Investigation and implementation are separate steps.
- Run linters and tests before completing work.

### Git

- Feature branches from main: `feat/`, `fix/`, `chore/`, `hotfix/`
- Never commit to main. Never push without explicit ask.
- Conventional commit prefixes: `feat:`, `fix:`, `docs:`, `test:`, `chore:`, `refactor:`
- Single line, concise, imperative subjects.
- No Co-Authored-By trailers.
- Squash merge preferred.

### Testing

- Great test coverage is a goal, not an afterthought.
- Testcontainers for integration tests where applicable.
- No sleep-based timing in tests.
- Tests call `t.Parallel()` at the top level. A test that must stay serial
  carries `//nolint:paralleltest // <reason>` (`t.Chdir`, `t.Setenv`, a
  mutated package variable; never slowness). `paralleltest` enforces this
  except in the packages `.golangci.yml` lists as predating the rule: remove
  a package once its tests are parallel, and do not add one. A parallel test
  takes ports from its package's allocator and writes reports through
  `WithResultsDir(t.TempDir())`, never `Chdir`. Skill: `go-test-parallel`.

### Go

- `go 1.26.0` in go.mod (PEE `e2e/sip` imports sipmaid and pins 1.26), `toolchain go1.27.5`. The dev shell (`nix develop`, or direnv via `.envrc`) pins Go, golangci-lint and govulncheck.
- Table-driven tests. `Mock`, `Diago` and `Session` satisfy compile-time `var _ Endpoint`.
- New AST fields go in `pkg/types`; no execution logic in that package.
- A fixed loopback port stays in its package's range (see Test); new tests allocate.

## Review Protocol

Specs use a conflict-threaded review format for cross-agent review cycles:

- Git merge conflict syntax with `|||` threaded discussion entries
- Each `|||` line identifies agent and action: `||| agent [action]` (gap, recommend, question, accept, accept-partial, reject, edit)
- Bottom block (between `=======` and `>>>>>>>`) reflects latest agreed state
- Review-state specs use `.review.md` suffix (excluded from conflict-marker lint)
- Only the user resolves conflicts (strips markers, keeps final content)
- Resolved specs get a `## Decisions` section with one-line rationale per key choice

## Reference Files

- When project instructions point to local reference files or folders, resolve relative paths from the file that mentions them first.
- Read only the reference files relevant to the current task. Do not load an entire reference tree by default.
- Treat reference files as supporting context. Validate version-specific behavior against the active project code, config, and installed tool versions.

## Notes

- Specs live in `docs/specs/` and implementation plans in `docs/plans/` (dated filenames). Conflict-marker decision blocks remain in final docs.
- DUT participants (`type=passthrough`) are not controlled. The runner detects an uncontrolled sender/receiver and expects the message at the controlled peer instead of sending it.
- Setup hooks return `variables.Variables`. Keys prefixed `host_override:` become per-target host rewrites; other `{var}` keys resolve into participant fields before endpoints start. `--var key=value` (`WithVars`) sets variables from the command line, over the plan's and the hook's. `--as NAME` (`WithAs`, `TestDefinition.Local`) starts only the named participants; the other controlled ones run elsewhere, reached at their target (else bind), and the runner is role-scoped (`SkipForeignSteps`) as in a benchmark. A step another role receives is judged there (`assertJudge`; identity on a response by its sender, the verifier); a step's actions run with its owner (`stepOwner`: the controlled sender, else the controlled receiver, else the first controlled participant). Validation treats such a split as a benchmark for cross-leg checks, requires an address for each remote participant and `at=` on `@assert.every`, and skips the remote participants' binds for conflicts. A benchmark run without its client (`firstInviteSender`) serves (`runner.Serve`): its `Responder`s answer until the context ends (the CLI cancels it on SIGINT/SIGTERM), `@calls` are answered and ended, or `@duration` since the first INVITE (a ramp: its tiers summed, `serveLimits`), then drains in-flight calls under `@timeout`; the result is the server role's, `ServerOnly`. Teardown runs on an uncancelled context.
- After every test the runner audits each message log once no endpoint has logged a SIP message for `auditQuiet` (`Endpoint.LastMessage`, per call, sent or received), `auditQuietCeiling` at most: every observed SIP message must be accounted for by a step or the test fails, except an inbound 100 Trying beyond those scripted (a transaction sends one by itself, RFC 3261 §17.2.1); the log is matched against the steps by kind (direction, and method or status), and the failure names the messages left over and the steps left unmatched. Then, after the audit and the copy counts, so its BYEs are not counted as the scenario's, it sends BYE on every dialog still up and waits for each BYE's final response (`Endpoint.AwaitFinal`, by the BYE's branch, CSeq and method), `byeFinalCeiling` at most. An in-dialog request whose Call-ID no dialog of the call carries, such as a BYE from a call a previous scenario left on the port, is answered 481 (an ACK is dropped) and logged `Auto`, so neither a step nor the audit sees it. The runner has no settle sleeps; `pkg/runner/wait.go` holds the waits and their bounds.
- Each call's receive pump (`rtp_inbox.go`) is its only RTP reader, from arming to teardown, as a real endpoint reads its socket: it notifies the observer as each packet arrives and queues it only while a consumer (a step's recorder, an echo reader) holds a window (`Endpoint.ReceiveRTP`), discarding it otherwise. Each packet carries its arrival time (the kernel's receive stamp on plain RTP, `rxstamp_*.go`; the demux's read on WebRTC and ICE), so RTP that arrived before a window opened, or before a step's collector was installed, never reaches it however late the pump reads it. Every plain call reads through `rtpTransport` for this; RTCP is told apart on the RTP port only under rtcp-mux.
- Media collectors attach only for media steps with check assertions (or a `dtmf=` property), started before the step and stopped after. The first-200 ms window `no_clipping` and `level_steady` read starts for each participant once its own media is ready (`StartWindow` after its `AwaitMedia` in `awaitMedia`), before playback: an ICE leg can take longer than the window to connect, and a slow leg does not move another's. A plain sender that arms its RTP late (playback retrying `ErrRTPNotInitialized`) can still leave the window empty. A media step that judges its media keeps collecting after the media ends, as RTCP, comfort noise and late RTP have no end signal: `verifyTail` (1 s) with an audio verify, since a last play lands as late as the path and the far end's buffering hold it, else `mediaTail` (200 ms); diagnostic media (a benchmark's sample) keeps `mediaTail`, a step that judges nothing stops at once, and a cancelled run stops waiting.
- In a scenario, `%% @assert.*` lines attach to the step **above** them and `%% @header` lines to the step **below**; an assertion on a `DUT-->>UAC` response evaluates against the UAC's last received message, one on `UAC->>DUT` against the UAC's last sent message, and one on a request between two controlled endpoints against the sender's (the receiver never consumes it).
- The compose DUT (`e2e/`) runs in CI (`.github/workflows/dut.yml`) on changes to `e2e/`, `pkg/`, `cmd/`, `audio/` or the root package; the rtpengine and OpenSIPS images (ghcr.io/46labs, OpenSIPS 3.6 at PEE's commit, with `proto_wss`) are pinned by digest. It serves `wss` on 5063 behind digest auth (realm `sipmaid-dut`, one credential `alice`/`secret`), and picks rtpengine flags by the SDP body: a `UDP/TLS/RTP/SAVPF` body is the browser side. A reply with SDP to an INVITE without one is anchored as the offer, the ACK to that 2xx as the answer, and SDP in any other ACK is stripped (as PEE #1007 does); anchored SDP carries an rtpengine port, 30000-30099. A config change needs `just -f e2e/justfile recreate` (a plain `restart` can leave opensips stopped).
- SDP in an unreliable 18x is a preview (RFC 6337 §3.1.1): early media, no offer/answer state, in both directions (`reliableProvisional`).
- `%% @options.answer`: an out-of-dialog OPTIONS no step claims is answered, or with `none` held unanswered, in the receive handler (`options.go`) and logged `Auto` and `Probe` (no activity for the audit's quiet wait). A step claims the next OPTIONS its controlled receiver gets (`ClaimOptions`, taken in `executeSend` and `executeExpect`); every OPTIONS takes the oldest claim. Answers are listed with the refreshes (`AutoAnswered`) and split by method in the report.
- `%% @session.refresh answer`: a refresh (re-INVITE repeating the committed `o=` id and version, or the same id with a higher version and `sameAudio` media, or a bodyless UPDATE, on an idle confirmed dialog matched by Call-ID and both tags) is classified in the receive handler under `offerMu`, before its own role and ownership change, and answered by `respondTo` (`refresh.go`). It is kept out of `pendingTx`, `incoming` and the request ordinals; it, its 200 and its ACK are logged `Auto` and the audit skips them. `offersOut` counts this side's in-dialog INVITE/UPDATE/PRACK offers until their final response, per call: one media exchange per call.
- A play keeps one schedule (`dtmf_opus.go` `playAudio`, `media.go` `playWAVFollowing`): each frame is due 20 ms after the one before was due, each repeat `@media.playGap` after the one before was due to end, and the RTP clock advances by that schedule (`resumeClock`), so a process stall (`-race` GC) shifts no later frame; frames due before the window's deadline go out late, none due after it. WAV frames go out through `WriteSamples`: diago's `Write` waits on a ticker that drops ticks. `@media.hold` leaves a hold (`hold.go`) looping the play's file on the same schedule, on the writer the play's last frame went out on (none sent, no hold); the call's next send takes the slot through `acquireSend`, which ends it first and keeps a hold started while a send waits from sending, and, on the same writer and only if no other send went first (the hold's `end` is still `sentAt`), continues its stream without the marker. A hold takes `sendMu` only a frame before its first frame is due, so a gap stays free for CN. A hold holds `sendMu` while it sends: end it (`endCallHolds`) before waiting on anything that takes `sendMu`, as `Stop` does before the CN goroutine. `endCallHolds` (BYE, CANCEL, a failed initial INVITE; a sent BYE before it goes out) bumps `holdGen`, which a playback reads when it starts (`holdGeneration`), and turns holds off until the next initial INVITE (`reopenHolds`); `closeHolds` (teardown, `Stop`) turns them off for good. It waits only for a hold that is sending (`running`), so a SIP handler never waits on a hold queued for the slot. A new hold cancels the one it replaces: `endHold` waits for the latest only.
- CN (`cn=true`) is a post-render SDP edit (`withCN`, via `localEdits`), never a diago codec. RTP on a type outside diago's codecs (CN on its own SSRC, say) is reported once per call by the receive pump, not per packet by diago (`diago_log.go` drops that warning), and is written through the media session, since diago's `RTPSession.WriteRTP` keeps its RTCP lock on one. `ssrc_constant` and `rtp_continuous` read sipmaid's own transport (`rtptransport.go`), which `run.go` turns on when a scenario asserts either. `frames_in_order` reads a per-call `media.Frames` the receive pump feeds every packet (`rtp_inbox.go`), on only when a scenario asserts it (`TrackFrames`).
- A `%%` line that is not an `@` annotation is a comment, arrows in it included.
- SDP is parsed through `pkg/sdp`, never by splitting lines in place.
- Do not run compose-DUT timing scenarios (`rtp_continuous`, `onset`) alongside `go test -race ./...`: CPU starvation stalls the whole sipmaid process past the 200ms bound. Playback, DTMF and CN send on absolute due times, so a stall delays their packets rather than dropping them (CN owes none for time a send's audio was due to cover, `sentAt`, and takes no sequence number for it), and that lateness is taken off their arrival (`send_lateness.go`: the sender declares each frame's due time, the transport stamps the write into the run's `SendLedger`, which `run.go` shares across the run's endpoints, and the receiver subtracts it), so `rtp_continuous` and `rtp_max_gap` time the path; `onset` and frames a relay renumbers are not corrected.
- SDP in an ACK settles only the offer its own 2xx carried (`dialog.State.OfferIn2xx`); every ACK-side offer/answer decision checks it. An ACK step between two controlled endpoints ends once the receiver has handled the ACK (`Endpoint.AwaitAck`, keyed by `LastRequestCopy`), its answer applied and RTP armed: the receiver handles it on its own goroutine, and a media step started before then sends on the old codec. A media exchange is keyed by (dialog, CSeq, direction): CSeq numbers count per direction. A message repeated byte for byte is a retransmission: logged with `Retransmit`, it reaches only a `@retransmit` step (a line per copy, above it; `types.OriginalOf` names the step it copies, `retransmit.go` writes and takes copies, `CountCopies`, on only where `TracksCopies`, keeps originals and repeats) and the audit skips it.
