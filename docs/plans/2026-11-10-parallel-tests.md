# Parallel tests

**Date:** 2026-11-10
**Status:** Done (phases 0-6).
**Branch:** `chore/parallel-tests`

## Goal

`go test ./... -race` finishes in about 30 s instead of 210 s. Packages
already run concurrently, so the suite takes as long as its slowest package.
That is the root package, followed by `pkg/runner` and `pkg/audio`. None of
the three calls `t.Parallel()`.

## Profile (2026-11-10, 32 cores, go1.27.3)

| Package | Wall `-race` | Wall without | CPU (user+sys) `-race` | Bound by |
|---|---|---|---|---|
| root | 210 s | 207 s | 14 s | real-time media, run one test at a time |
| `pkg/runner` | 23 s | 21 s | 4 s | 0.1-0.5 s runner waits on `Mock`s, run one test at a time |
| `pkg/audio` | 14 s | 2 s | 14 s | race instrumentation of the correlation and FFT loops |

- `TestScenarios`: 139 s. 126 s of it is media steps playing in real time
  (1.5-2 s WAVs, `playCount` 3-4). About 70 s comes from RTCP: diago
  hard-codes its report interval at 5 s (`media/rtp_session.go:158`,
  unexported), so a scenario asserting RTCP keeps media running 6.8-13.4 s.
  Runner overhead is about 0.1 s per scenario (`auditQuiet`).
- Other root tests: 68 s. `TestRun_RTCPRoundTripOneWay` (15.5 s) waits out
  `roundTripCeiling`; `TestRun_ICEPlainRTP` (12.5 s) checks round trips on
  two steps.
- `pkg/audio` code starts no goroutines, so `-race` checks nothing and costs
  12 s. Running its tests in parallel spreads that CPU over the cores.

Collected with `go test -json` timings, `-cpuprofile`, `/usr/bin/time`, and
the per-step durations in `results/<name>.md`.

## Approach, taken from PEE

PEE (`CLAUDE.md` Go conventions, `controller/.golangci.yml`,
`.claude/skills/go-test-tags`) uses:

1. **The rule:** every top-level test calls `t.Parallel()`. A test that must
   stay serial says why: `//nolint:paralleltest // <reason>`.
2. **Enforcement:** `paralleltest` with `ignore-missing-subtests: true`
   (subtests are the test's choice), plus `nolintlint` with
   `require-explanation` and `require-specific`, so every opt-out names its
   reason.
3. **A shrink-only exclusion list:** packages from before the rule are listed
   in `.golangci.yml`. An entry is removed once its package complies, and none
   is added.
4. **Shorter timers:** a test that waits on a timer sets the timer shorter in
   the test, never a fixed sleep (`fast` in `bus_test.go`).
5. **Unshared fixtures:** a test that builds its own fixture shares nothing
   with the others, so the package takes about as long as its slowest test
   (`opensipscfg`: 14.5 s to 3.9 s).

PEE also has `race`/`!race` file pairs. They are not needed here: `pkg/audio`
gets fast by running in parallel, not by skipping work under `-race`.

## What blocks parallelism today

| Blocker | Where | Fix |
|---|---|---|
| `os.Chdir` into a temp dir, so `Run` writes `results/` there | `readReportCtx`, `runIn` and ~15 direct calls in `run_test.go`, `plan_run_test.go` | `WithResultsDir(t.TempDir())`; pass absolute paths. Outside the results dir, `Run` resolves nothing against the cwd (plan includes resolve against the plan file, `plan.go:53`). |
| `t.Chdir` | `corpus_test.go` (`TestCorpus`, needs `SIPMAID_CORPUS`) | stays serial: `//nolint:paralleltest // t.Chdir` |
| One port pair for every scenario | `TestScenarios` (one `strings.Replacer` built before the loop) | a pair per subtest |
| 15060/15062 bound directly | `TestRun_AsSplitCancel`, `planScenario` | the allocator |
| An allocator whose taken-set is passed in by the caller | `freeUDPAddr(t, used)` | a package-level mutex and taken-set, like `loopbackAddr` in `pkg/runner` |
| Writes under the repo's `results/` | `TestScenarios`, `as_test.go`, `plans_test.go`, `serve_test.go` | `WithResultsDir(t.TempDir())`; `TestScenarios` reads captures from there |
| Package variable mutated by tests | `rampSettle` (`ramp_test.go`, two tests) | stay serial: `//nolint:paralleltest // mutates rampSettle` |

Already safe to share: `setup` registries are per test; `declared`
(`send_lateness.go`) is keyed by random SSRC; diago takes RTP ports from the
kernel's ephemeral range; `pkg/runner`'s `loopbackAddr` already guards its
taken-set with a mutex; the 22 other fixed root ports (16xxx) each belong to
one test.

## Phases

Each phase ends with `golangci-lint run` and `go test ./... -race` green, and
the wall times recorded in the commit message.

### 0. Lint rule

- `.golangci.yml`: enable `paralleltest` (`ignore-missing-subtests: true`)
  and `nolintlint` (`require-explanation`, `require-specific`).
- Exclusion list: every package except `pkg/capture`, which is already fully
  parallel. Comment as in PEE: remove a package once it complies, add none.
- Fix any existing `//nolint` that `nolintlint` flags.

### 1. Skill and conventions

- `AGENTS.md`, Testing section: the rule, as in PEE's Go conventions, and
  the port-range table.
- `.claude/skills/go-test-parallel/SKILL.md`: when to opt out; port ranges
  and allocators per package; `WithResultsDir`, never `Chdir`; inject timers
  rather than mutate package variables; how to verify (below). The trigger
  covers writing a test, changing a test helper, adding a port, and a slow
  package.

### 2. Root package (210 s to ~20 s)

- Allocator: `freeUDPAddr(t)` with a package-level mutex and taken-set,
  range 25000-29999 as today.
- `TestScenarios`: `t.Parallel()` on the test and on each subtest. Each
  subtest takes its own two ports and builds its own replacer and its own
  results dir.
- `readReportCtx`, `runIn` and the direct `Chdir` sites switch to
  `WithResultsDir`. Relative arguments become absolute.
- `TestRun_AsSplitCancel` and `planScenario` take ports from the allocator.
- `t.Parallel()` on every top-level test; `TestCorpus` opts out with a reason.
- Remove `.` from the exclusion list.
- Check that nothing writes to the repo's `results/` any more (`git status`
  after a run; `results/` is gitignored, so list it).
- `-update` keeps working: each subtest writes its own golden file.

Result (2026-11-10, `-race`): 210 s to 16.9 s on 32 cores, three runs.
On 4 pinned CPUs (`taskset -c 0-3`, CI's size) about 55 s, because
`-parallel` defaults to `GOMAXPROCS`; with `-parallel 32`, 16.4 s. Five runs
at each setting on 4 CPUs had no failures. The tests wait on media rather
than compute, so CI passes `-parallel 32` (`ci.yml`, both test steps).

Deviations: `TestRunResultsDir` keeps `t.Chdir`, since its subject is the
cwd-relative results dir; plan tests that echoed relative paths now expect
dir-prefixed ones (`runInDir`); `actionScenario` bound fixed ports for three
tests and now allocates; `awaitBound` probed by binding the port it waited
on, which failed `TestRun_AsServeStop` once under the full suite, and now
reads `/proc/net/udp` (`udpBound`, with its own test).

The full `go test ./... -race` goes from about 210 s to 23.8 s (three runs).
`pkg/runner` (about 23 s) is now the critical path.

### 3. `pkg/endpoint` under `-tags integration` (100 s to ~6 s)

CI runs `go test -tags integration ./... -race` (`ci.yml:56`). There
`pkg/endpoint` takes 100 s and is the suite's critical path; the default
build hides it (6.1 s), because the slow tests are integration-tagged
loopback calls (`newPair`, no real infra).

Profile (2026-11-10, 32 cores, `go test ./pkg/endpoint/... -race -count=1
-tags integration`, `-json` timings):

| | Wall | CPU (user+sys) |
|---|---|---|
| `-tags integration` | 100.8 s | 8.8 s |
| default build | 6.7 s | 4.0 s |

- 363 top-level tests; 13 call `t.Parallel()`. Their elapsed times sum to
  102 s, so the package runs one test at a time.
- Bound by real-time media, not CPU: 25 tests take 95 s, 17 take 5.7 s,
  the other 321 take 1.2 s together.
- Serial subtests are most of it. `TestPlayRepeats` (20.7 s) runs six
  playback subtests of 2.0-5.0 s. `TestNewDialogAfterHold`,
  `TestNewDialogDelayedOffer` and `TestBodylessReInviteChangesCodec` (8.3 s
  each) run two 4.1 s subtests (UAC/UAS, offerer/answerer).
- The rest are single calls with 2-4 s of media: `TestKeptKeyFollowsPeerKey`
  (4.2 s), `TestNewDialogDelayedOfferForked`, `TestNewDialogCodecChange`,
  `TestNewDialogAnswerDirection` (4.1 s), and 13 tests of 2.0-2.4 s (DTMF,
  CN across a commit, WebRTC loopback, re-INVITE address and codec moves).
- Floor once parallel: the longest subtest, `TestPlayRepeats/a re-INVITE in
  a gap` (5.0 s). 8.8 s of CPU spread over 4 cores adds about 2 s.

Ports are already safe: `newPair` takes them from `freeUDPPort`/`freeTCPPort`
(mutex and taken-set, 20000-24999). The fixed 15078/15079 belong to one test
(`diago_listener_addr_test.go`).

| Blocker | Where | Fix |
|---|---|---|
| Test seams production code reads on every call | `retransmitHooks`, `inviteGateHooks` (`diago_send.go:50,56`), set by `diago_retransmit_test.go:201`, `diago_wss_test.go:276` | stay serial: `//nolint:paralleltest // sets retransmitHooks` (`inviteGateHooks`). Serial top-level tests finish before parallel ones start, so no parallel call runs the hook. |
| Process-wide logger swapped to capture output | `slog.SetDefault`, `log.SetOutput` (`diago_log_test.go:19,59`, `rtp_pump_test.go:152`) | stay serial: `//nolint:paralleltest // swaps the default logger`. Parallel tests would also write into the captured buffer. |
| Package cache reset | `certCache = sync.Map{}` (`tls_test.go:79`) | drop the reset; the subtests' hosts (10.0.0.1, 10.0.0.2) belong to this test alone, so the cache-hit check holds without it. Opt out (`mutates certCache`) only if another test generates a cert for those hosts. |
| Parent context cancelled before parallel subtests run | `TestPlayRepeats` builds one `ctx` with `defer cancel()` for all six subtests | each subtest builds its own `ctx`, as `TestNewDialogAfterHold` already does. |

Steps:

- `t.Parallel()` on every top-level test, integration-tagged files included,
  except the opt-outs above.
- `t.Parallel()` on the subtests of `TestPlayRepeats`,
  `TestNewDialogAfterHold`, `TestNewDialogDelayedOffer` and
  `TestBodylessReInviteChangesCodec`, and on any other subtests that build
  their own pair.
- The linter does not read integration-tagged files (`run.build-tags` is
  unset), so check them once by hand:
  `golangci-lint run --build-tags integration ./pkg/endpoint/...`.
- Stress the timing tests at CI's size before committing:
  `GOMAXPROCS=4 go test ./pkg/endpoint/ -race -tags integration -count=5
  -run 'TestPlayRepeats|TestPlayWAV|TestCNStallIsNotAGap|TestBurstKeepsWriterClock|TestComfortNoiseAcrossCommit|TestDiagoSendDTMF'`.
  A flake becomes a serial top-level test (`//nolint:paralleltest` with its
  reason), never a looser bound; a serial subtest of a parallel test still
  runs alongside the package's other parallel tests.
- Remove `pkg/endpoint` from the exclusion list.

Result (2026-11-10, `-race -tags integration`): 100.8 s to 7.1-7.3 s on 32
cores, three runs; the default build 6.1 s to 3.2 s. On 4 pinned CPUs
(`taskset -c 0-3`) about 29 s with the default `-parallel`, 7.2-8.9 s with
`-parallel 32`; five runs each, no failures. The timing stress above,
`-count=10` on 4 CPUs with `-parallel 32`, had no failures.

345 top-level tests gained `t.Parallel()`; six opt out: the three logger
swaps, the two hook setters, and `TestRTPInboxCopiesForAWindowOnly`, since
`testing.AllocsPerRun` panics in a parallel test. Subtests also run in
parallel in `TestNewDialogAnswerDirection`, `TestKeptKeyFollowsPeerKey`,
`TestDiagoWebRTCVideoDeclined`, `TestStopReleasesListener` and
`TestAnswerWithNoCommonCodec`. `TestCNStallIsNotAGap` and
`TestDiagoCSeqInference` keep serial subtests: they share one context or
pair, and take 1.3 s and 0.5 s. `golangci-lint run` and
`golangci-lint run --build-tags integration ./pkg/endpoint/...`: 0 issues.

`go test -tags integration ./... -race` now waits on `pkg/runner` (23 s), as
the default build does.

### 4. `pkg/runner` (23 s to ~4 s)

- `t.Parallel()` on every top-level test; the two `rampSettle` tests opt out.
- The 15060/15062 in `integration_v2_test.go` and
  `stir_identity_e2e_test.go` are scenario text for `Mock`s; nothing binds
  them.
- The `//go:build integration` files (fixed 15080-15082) stay serial; the
  linter reads them only if `integration` is in `run.build-tags`, which is
  not planned.
- Remove `pkg/runner`.

Result (2026-11-10, `-race`): 23.2 s to 4.5-4.7 s on 32 cores, three runs,
either build; about 5 s on 4 or 2 pinned CPUs with `-parallel 32`. 115
tests gained `t.Parallel()`; the two `rampSettle` tests opt out, and both
tests in `integration_test.go` carry an opt-out naming the 15080/15082 they
share, though the linter does not read that file. `-count=10` on 2 CPUs had
no failures.

Found on the way, in `pkg/endpoint`: under the whole suite at CI's size
(`taskset -c 0-3` and `0-1`, `-parallel 32`), three playback tests failed:
`TestPlayWAVBurst`, `TestPlayRepeats` and `TestBurstKeepsWriterClock`. Each
compared the wall times of two consecutive writes, which a CPU-starved
process moves while the schedule does not. They now judge spacing and the
RTP clock between the due times the sender declares for each frame
(`declaredDue`, the value the send ledger reads), and check that no packet
goes out before it is due. The new checks are stricter: spacing is exactly
20 ms between due times, where it was under 35 ms between writes. After
that, the full suite (`-tags integration`, `-parallel 32`) ran three times
on each of 4 and 2 pinned CPUs with no failures: about 19 s on 4 CPUs, 36 s
on 2.

`go test ./... -race` on 32 cores: 17.6 s. The root package (17 s) and
`pkg/audio` (14 s) are now the slowest.

### 5. `pkg/audio` (14 s to ~5 s under `-race`)

- `t.Parallel()` on top-level tests and on `TestComparePlays`'s subtests.
- Remove `pkg/audio`.

Result (2026-11-10, `-race`): 14.7 s to 5.7-6.3 s on 32 cores, three runs;
8.9 s on 4 pinned CPUs and 12.5 s on 2 with `-parallel 32`, three runs each,
no failures. Every top-level test and every subtest runs in parallel.
`TestCompareGeneratedTone` (3.9 s) looped over nine phase and lead cases in
one test and now runs them as subtests. `TestComparePlays`'s subtests shared
one `rand.Rand`, which is not safe for concurrent use; each now draws from
its own source with the same seed.

One opt-out: `a long window is fast` bounded `ComparePlays` on a 120-play
window at 10 s of wall clock, about 3 s on its own. Running in parallel
on 2 CPUs, sharing them with the other subtests, it took 9.1-10.7 s. It is
now `TestComparePlaysLongWindowIsFast`, a serial top-level test
(`//nolint:paralleltest // times CPU work against the wall clock`), and
finishes before the parallel tests start: 3.0 s on 2 CPUs. A serial
subtest would not have helped, since its parent runs alongside the other
top-level tests.

`go test ./... -race` on 32 cores: 17.6 s, as before; the root package
(17 s) sets it. `go test -tags integration ./... -race -parallel 32` on 4
pinned CPUs: 17.7 s, three runs, no failures.

### 6. Drop the `integration` build tag

The `-tags integration` build was a superset of the default one, so CI's
second test step reran every untagged test under a second race build. Its
only exclusion was `pkg/runner/integration_v2_test.go` (`//go:build
!integration`): three `Mock` tests that bind nothing. None of the tagged
tests needs SIP infra: `pkg/endpoint`'s are loopback pairs (`newPair`),
`pkg/runner`'s bind 127.0.0.1:15080/15082. And the linter never read the
tagged files, since `run.build-tags` was unset.

- The build line is gone from all 42 files: 40 in `pkg/endpoint` and
  `pkg/runner/integration_test.go` (`integration`), and
  `pkg/runner/integration_v2_test.go` (`!integration`). File names keep
  their `integration` wording.
- `ci.yml`: one test step, `go test ./... -race -parallel 32`.
- `AGENTS.md`, the `go-test-parallel` skill: no tag; the fixed ports are per
  package.

Result (2026-11-10): one build holds both former sets (`pkg/endpoint` 363
tests, `pkg/runner` both `TestRunnerDiago*` and the three `TestV2*`).
`golangci-lint run` reads every file: 0 issues. `go test ./... -race
-parallel 32`: 17.6-18.2 s on 32 cores, 17.7 s on 4 pinned CPUs, three runs
each, no failures. CI's test job runs one race build of the suite where it
ran two.

## Verification

```bash
go test ./... -race                                     # baseline 210 s
taskset -c 0-3 go test ./... -race -parallel 32        # CI's command and shape: ubuntu-24.04 (4 vCPU public repo, 2 private)
GOMAXPROCS=4 go test . -race -count=10 -run TestScenarios
go test . -race -count=10 -run 'TestRun_(RTPMaxGap|DTMFMaxGap|SSRCConstant)'
golangci-lint run
```

The timing checks are what parallel load can break: `rtp_continuous`,
`rtp_max_gap`, `onset`, and `media-play-count`'s verify window. Under
`-race`, 42 scenarios use about 7 s of CPU over 139 s, so contention should
be low, and the send-lateness ledger already corrects a stalled sender. If
the 4-core stress run flakes, the affected scenarios run from a serial
top-level test (`//nolint:paralleltest`, each with its reason), never with a
looser bound.

## Out of scope

- **The remaining packages on the exclusion list.** They are pure and take
  about 1 s each, so converting them gains no time. They stay listed; new
  tests in them are parallel anyway (`go-test-parallel`), and a package
  leaves the list whenever someone converts it.
- **diago's 5 s RTCP interval.** It is about 70 s of scenario time, but it
  only shortens the critical path once phase 2 lands. It needs an option
  upstream in diago, since `rtcpTicker` is unexported.
- **`roundTripCeiling` as a `Runner` option.** After phase 2,
  `TestRun_RTCPRoundTripOneWay` (15.5 s) is the root package's critical path.
  A test-set ceiling of 6 s, one diago interval plus margin, would save about
  9 s. Worth doing only if the 15 s floor matters after phases 2-5.

## Decisions

- Parallelism over shortening the media: the time is real-time playback and
  RTCP, which the scenarios exist to exercise.
- PEE's lint rule and shrink-only exclusion list, so converted packages
  cannot regress.
- `WithResultsDir` instead of `Chdir`: `t.Chdir` and `t.Parallel` cannot
  coexist, and the option already exists.
- No `race`/`!race` split for `pkg/audio`: running in parallel recovers the
  time without lowering coverage.
- Serial opt-outs name their reason in the `nolint` comment.
- CI passes `-parallel 32`: the default, `GOMAXPROCS`, caps a package at
  the runner's core count, while its tests wait on media, not CPU.
- The pure packages stay on the exclusion list: at about 1 s each, there is
  no time to gain.
- No `integration` build tag: every test runs on loopback, so one build
  covers the suite and the linter reads every file.
