# Standalone binary: releases, `--as`, `--var`

## Goal

Ship `sipmaid` as a downloadable binary, like sipp or voip_perf, that runs a
scenario's UAC and UAS together or on separate hosts. One `.md` serves both
layouts. Functional and benchmark runs split the same way.

```bash
sipmaid run bench.md                                   # both sides, one process
sipmaid run bench.md --as UAS --var uas=10.0.0.5       # host B
sipmaid run bench.md --as UAC --var uas=10.0.0.5 --cps 10000   # host A
```

## Constraints

- No new scenario syntax. `--as` and `--var` are CLI flags with matching
  `RunOption`s (`WithAs`, `WithVars`) on the embeddable API.
- Builds stay pure Go (`CGO_ENABLED=0`); linux and darwin cross-build today.
- Out of scope: command hooks (setup, teardown, `@action`, `@check` without an
  embedding binary), several hosts per role with merged reports, allocation
  cuts past 10k CPS.

## Design

### `--var key=value`

Repeatable. Sets `{key}` for the run. Applied in `runSetup` after the plan's
and the setup hook's variables, so the command line wins. Participants
resolve and re-validate as they do for hook variables today
(`resolveParticipants`, `rejectResolved`). A scenario with no setup hook
resolves too: today it resolves only when a hook or plan supplies variables.

### `--as NAME[,NAME...]`

Names the participants this process runs. Every other controlled participant
becomes remote: its type is set to passthrough before validation, keeping its
`bind`/`target` as its address. Everything downstream already handles a
passthrough participant:

- No endpoint is started for it (`runFunctional`, `runBenchmark`).
- A step it sends is expected at the local receiver; a step it receives is
  sent and not expected (`runner.go` passthrough paths).
- Validation rejects checks that need it controlled (`onset`,
  `rtcp_passthrough`, `rtcp_terminated`).
- A remote participant needs a reachable address, so a scenario meant to
  split gives it `target={var}:port`. Its own process binds `bind=` and
  ignores `target`.

The runner is role-scoped (`SkipForeignSteps`), as the benchmark already is,
so steps between two remote participants are skipped, not judged. The audit
covers only local endpoints. Each process writes its own reports; the run
report's `dialogs` carry Call-IDs to join the two sides.

A name that is not a controlled participant is an error. No `--as` runs every
controlled participant, as today.

### Benchmark: server only

`--as` without the INVITE sender (`firstInviteSender`) leaves no client to
dispatch calls. The process serves instead: it starts the server endpoints
with their `Responder`s and stops at the first of:

- SIGINT/SIGTERM,
- `@calls` (or `--calls`) calls answered and ended,
- `@duration` (or `--duration`) elapsed since the first INVITE, then in-flight
  calls ended, bounded by the scenario timeout.

It reports the existing server section (`BenchmarkResult.Server`) against
`@pass.threshold`. A ramp (`@tier` lines) is served as one run, as the
server cannot see tier boundaries; it stops on the sum of the tiers'
durations.

### Functional: waiting for the peer

A UAS-only functional run waits on its first expected step under that step's
timeout, as it does against a DUT today. The UAS process starts first, or the
step carries a `@timeout` long enough to cover the UAC's start.

### Releases

- `.goreleaser.yaml`: `cmd/sipmaid`, linux and darwin, amd64 and arm64,
  `CGO_ENABLED=0`, tar.gz archives, `checksums.txt`, version from the tag via
  ldflags.
- Container image `ghcr.io/46labs/sipmaid:<version>`, linux amd64 and arm64
  under one manifest, built by GoReleaser from the same binaries. Base
  `gcr.io/distroless/static-debian12:nonroot`, pinned by digest; runs as
  non-root, entrypoint `sipmaid`, `WORKDIR /work` for mounted scenarios and
  audio. SIP and RTP need `--network host` (or published UDP ranges): the
  endpoint advertises the address it binds.
  `docker run --network host -v "$PWD:/work" ghcr.io/46labs/sipmaid run bench.md --as UAS`
- `.github/workflows/release.yml`: on a `v*` tag push, run GoReleaser to
  publish the GitHub Release and push the image. Actions pinned by commit SHA;
  `packages: write` for GHCR.
- `sipmaid version` prints the version (`dev` for a local build).
- `goreleaser` added to the flake dev shell; `goreleaser check` in CI.
- README: install from a release, and a split-host example.

## Testing

- Parser/CLI: `--var` parsing (`k=v`, repeated, `=` in value, missing `=`).
- `WithAs`: unknown name rejected; remote participant without a reachable
  address rejected; `onset` across a split rejected.
- Loopback split, functional: two `Run` calls in one test process
  (`--as UAS`, `--as UAC`) on free ports from the `TestScenarios` range; both
  pass, and each report lists only its own side's steps as run.
- Loopback split, benchmark: UAS serve and UAC dispatch, a few hundred calls;
  both pass; the UAS stops on `@calls`.
- Release: `goreleaser check` and `goreleaser release --snapshot --clean` in CI, which builds the binaries and the image without publishing.

## Phases

1. `--var` / `WithVars`, resolving without a setup hook.
2. `--as` / `WithAs` for functional runs and the benchmark client side.
3. Benchmark server-only serve mode and its stop rules.
4. GoReleaser, container image, release workflow, `sipmaid version`, README.

## Decisions

- One scenario file for every layout: `--as` marks the rest remote rather
  than a second file per side.
- Remote = passthrough: reuses the DUT code paths and validation instead of a
  new participant state.
- Command-line variables win over plan and hook variables: the operator's
  flag is the most specific input.
- Functional and benchmark split the same way (user, 2026-11-04).
- Container image ships with the binaries; no Windows build (user,
  2026-11-04).
- Distroless static base: sipmaid needs no shell or libc, and the image has
  no package manager to patch.
