# AGENTS.md

## Project

SIP/RTP test framework where each test is a Mermaid sequence diagram in a `.md`
file. Pure Go on `sipgo` (SIP) and `diago` (media). Validates SBC/DUT behavior:
signaling, SDP, TLS, RTP media, plus benchmark load testing. Module
`github.com/46labs/sipmaid`, Go 1.25. Test syntax (annotations, assertion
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
- `pkg/runner`: sequential per-test executor (`Runner.Run`). One step at a time, stops remaining steps on first failure, still runs dialog cleanup and post-test message audit. `BenchmarkRunner` is the separate concurrent path (CPS rate limit via `golang.org/x/time/rate`, ephemeral endpoints per call via `CallFactory`).
- `pkg/endpoint`: `Endpoint` interface over SIP/media. `Diago` is real, `Mock` is the test double; both have compile-time `var _ Endpoint` checks. The runner only knows the interface.
- `pkg/dialog`: per-dialog state machine (`Phase` x `Event` table in `state.go`). `@dialog` switches context; `{dialog.name.field}` resolves against it.
- `pkg/assert`: one evaluator per domain (header, sdp, tls, body). `pkg/media` evaluates RTP/RTCP stream checks against collected stats.
- `pkg/sipmime`: multipart body assembly and parsing. Named to avoid shadowing the stdlib `mime` it wraps. `SDPFromBody` is the single extraction point every SDP-consuming site funnels through; a multipart body with zero or 2+ SDP parts yields none by design.
- `pkg/setup`: `Registry` of named `setup.Func` hooks for DUT provisioning. `pkg/variables`: `{var}` substitution. `pkg/generate`: benchmark number generation. `pkg/report`: markdown, plus the `--json` run report (`run.go`). `pkg/audio`: PCM cross-correlation (best over a half-second lag window) and Ogg Opus demuxing.
- `pkg/sdp`: splits a description into media sections. diago negotiates one audio section and reads every `a=` line as session-wide, so `applyRemoteSDP` hands it the audio section only; every received description is kept on the call per dialog (`inboundSDP`) and an answer declines the other sections of its dialog's offer with port 0 at their offered position, repeating the audio mid. `video=recvonly` adds the browser's receive-only video section to a WebRTC offer (`webrtc.Decorate`).
- `pkg/webrtc`: the media stack behind `media=webrtc`. A pion/ice agent over one UDP socket, an RFC 7983 demux that turns the selected pair into the RTP and RTCP `net.PacketConn`s diago expects, and the SDP decoration/validation for ICE, DTLS-SRTP and rtcp-mux. diago keeps RTP, SRTP and RTCP; `pkg/endpoint/webrtc.go` wires the two. WebRTC-side assertions (`srtp=dtls`, `ice=connected`) read endpoint state, not SDP.

Two entry points: `cmd/sipmaid` is a thin cobra CLI with no logic; the root
package `sipmaid` (`sipmaid.go`, `run.go`) is the embeddable API
(`RegisterSetup`, `Run`) that external Go projects import to register
provisioning hooks.

## Setup

```bash
go build ./cmd/sipmaid          # produces ./sipmaid (gitignored)
```

Build dependencies from source; do not query system package managers. Bind
servers to `0.0.0.0`; the reachable host is `10.77.77.227`.

## Run

```bash
./sipmaid validate tests/*.md   # parse + validate, no execution
./sipmaid run tests/            # run all .md tests in a dir
./sipmaid run --tags smoke t/   # filter by @tags
```

Functional `run` writes a markdown report per test to `results/<name>.md`.

## Test

```bash
go test ./... -race                              # unit + loopback-bound runner tests
go test ./pkg/parser/ -run TestParse_Benchmark   # single test
go test -tags integration ./...                  # integration; needs real SIP infra
go vet ./...
golangci-lint run                                # no .golangci.yml; defaults
```

Integration tests carry `//go:build integration` and are excluded from the
default run. `pkg/runner/integration_v2_test.go` is the inverse (`//go:build
!integration`), running only in the default build. Each integration test
package owns a disjoint loopback port range (endpoint `15070-15096`, runner
`15080-15082`); keep them disjoint so `go test ./...` stays parallel-safe.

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

### Go

- Go 1.25, module `github.com/46labs/sipmaid`.
- Table-driven tests. `Mock` and `Diago` both satisfy compile-time `var _ Endpoint`.
- New AST fields go in `pkg/types`; no execution logic in that package.
- Integration tests use fixed loopback ports — keep package ranges disjoint (see Test).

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
- Setup hooks return `variables.Variables`. Keys prefixed `host_override:` become per-target host rewrites; other `{var}` keys resolve into participant fields before endpoints start.
- After every test the runner sends BYE from every controlled endpoint and audits each message log: every observed SIP message must be accounted for by a step or the test fails.
- Media collectors attach only for media steps with check assertions (or a `dtmf=` property), started before the step and stopped after.
- In a scenario, `%% @assert.*` lines attach to the step **above** them and `%% @header` lines to the step **below**; an assertion on a `DUT-->>UAC` response evaluates against the UAC's last received message, one on `UAC->>DUT` against the UAC's last sent message.
- The compose DUT (`e2e/`) builds OpenSIPS from a pinned commit with `proto_wss`, serves `wss` on 5063 behind digest auth (realm `sipmaid-dut`, one credential `alice`/`secret`), and picks rtpengine flags by the SDP body: a `UDP/TLS/RTP/SAVPF` body is the browser side. Rebuild the image after touching `e2e/opensips/Dockerfile`; a config change only needs `docker compose restart opensips`.
