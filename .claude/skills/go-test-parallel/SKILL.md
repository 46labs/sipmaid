---
name: go-test-parallel
description: Rules for running sipmaid's Go tests in parallel. Covers the t.Parallel() rule and how paralleltest and nolintlint enforce it, the shrink-only package exclusion list in .golangci.yml, when and how a test opts out, what a parallel test must not share (ports, working directory, results/, package variables, environment), the port ranges and allocator each package owns, and how to stress-check timing assertions under parallel load. Use whenever writing or changing a Go test or a test helper, binding a port in a test, adding a scenario under tests/, converting a package off the exclusion list, speeding up a slow test package, or reviewing a PR that does any of these.
---

# Parallel Go tests

The suite takes as long as its slowest package, since `go test ./...` already
runs packages concurrently. Tests within a package ran one at a time: the
root package took 210 s, 126 s of it real-time media that 32 idle cores could
have overlapped (`docs/plans/2026-11-10-parallel-tests.md`).

## The rule

Every top-level test calls `t.Parallel()` first. Subtests are the test's
choice (`ignore-missing-subtests`). A subtest that shares nothing with its
siblings should call it too.

A test that must stay serial says why, on the line above `func`:

```go
//nolint:paralleltest // mutates rampSettle
func TestRunRamp_AllTiersRun(t *testing.T) {
```

`nolintlint` rejects a `//nolint` without a linter name or without a reason.
Valid reasons: `t.Chdir`, `t.Setenv`, `testing.AllocsPerRun` (panics in a
parallel test), mutating a package variable (a test seam production code
reads, the default logger). A slow test or a flaky test is not a reason; fix
the test instead.

## Enforcement

`.golangci.yml` enables `paralleltest` and `nolintlint`. Packages from before
the rule are listed in its `linters.exclusions` path pattern. The list only
shrinks:

- A package leaves the list once its tests call `t.Parallel()` or carry the
  opt-out above. Remove its line in the same PR.
- Never add a package. A new package starts parallel.
- A package on the list is not exempt from the rule for new tests. Write new
  tests parallel there too.

## What a parallel test must not share

| Shared thing | Do instead |
|---|---|
| A fixed port another test binds | The package's allocator (below), one port per participant |
| The working directory (`os.Chdir`, `t.Chdir`) | `WithResultsDir(t.TempDir())`; pass absolute paths (`audioFile`) |
| The repo's `results/` | `WithResultsDir(t.TempDir())` |
| A package variable (`rampSettle`) | Inject it: a field or option the test sets on its own value. Until then, opt out. |
| The environment (`t.Setenv`) | Pass the value in. `t.Setenv` panics after `t.Parallel()`. |
| A registry (`setup.Registry`) | `setup.NewRegistry()` per test, never the package `registry` |

Shared and already safe: diago binds RTP to kernel ephemeral ports;
`declared` (`pkg/endpoint/send_lateness.go`) is keyed by random SSRC; a
`Mock` endpoint binds nothing, so a `bind=` in its scenario text is just
text.

## Ports

Each package owns a range, so concurrently running package processes never
collide. Dynamically chosen ports sit below the kernel's ephemeral range
(32768+), so no implicit `:0` bind takes one between probe and bind, and
below the compose rtpengine's 30000-30099.

| Package | Allocator | Range |
|---|---|---|
| `pkg/endpoint` | `freeUDPPort`, `freeTCPPort` (`test_ports_test.go`) | 20000-24999 |
| root | `freeUDPAddr` (`scenarios_test.go`) | 25000-29999 |
| `pkg/runner` | `loopbackAddr` (`benchmark_loopback_test.go`) | 17000-17999 |

Fixed ports: `pkg/endpoint` 15078-15079, `pkg/runner` 15080-15082, root
16090-16285 (one test each). New tests take
ports from the allocator and add no fixed ports.

An allocator holds a mutex and remembers every port it handed out in this
process. Without that, two parallel tests can probe the same port free.

A fixed port in a helper is shared by every test that calls the helper.
Before converting, grep the helpers too, not just the `Test` functions:
`actionScenario` bound 16264/16265 for three tests, which collided once
they ran in parallel. A helper takes `t` and allocates.

To wait for another side to bind a port, read the socket table
(`udpBound`, `serve_test.go`). Never probe by binding the port yourself: the
probe holds it for a moment, and a bind that lands in that moment fails.
`TestRun_AsServeStop` failed this way under the full suite's load.

The JSON run report bounds each message to its first line and 160 runes
(`report.OneLine`). A message that echoes a temp-dir path gets cut off, so
assert its prefix, or the console line, which is whole.

## Timers

A test that waits on a timer shortens the timer for the test. It never
sleeps a fixed duration, and it does not mutate a shared variable to do it
(see above). Waits sipmaid cannot shorten: diago's RTCP interval is a fixed
5 s (`media/rtp_session.go`, unexported), so `rtcp_*` assertions need media
that long. Parallelism is what hides that cost.

## Timing assertions under load

`rtp_continuous`, `rtp_max_gap`, `onset` and an audio verify window judge
wall-clock timing. Parallel tests cost them little: a scenario uses well
under 1 s of CPU across its media. The send-lateness ledger
(`send_lateness.go`) also takes a stalled sender's delay off arrival times.
Still, stress them at CI's size (ubuntu-24.04, 4 vCPU) before converting or
adding one:

```bash
GOMAXPROCS=4 go test . -race -count=10 -run TestScenarios
```

If one flakes, move it to a serial top-level test carrying
`//nolint:paralleltest // <reason>`, as `TestComparePlaysLongWindowIsFast`
(`pkg/audio/plays_test.go`) does. Do not loosen its bound. A subtest without
`t.Parallel()` does not isolate it: Go releases the package's parallel tests
once the serial top-level tests are done, and a serial subtest of a parallel
parent runs alongside all of them.

A sender-side test judges timing against the schedule, not against the wall
time between two writes. The process running the test can stall, since other
packages run alongside it, and a stall writes one frame late and the next on
time. Record each frame's declared due time (`declaredDue`, read inside the
write) and assert spacing and the RTP clock between due times. Bound each
packet's write against its own due time both ways (`assertSentOnTime`,
`send_lateness_test.go`): never early, and never more than `sendCeiling`
(250 ms) late, which a stall stays under and a pacer that drifts or runs
slow crosses within one play. Without the ceiling, a pacer writing every
frame late passes. A lower bound measured from the play's start is
stall-safe as it is.

## Converting a package

1. Find the blockers: `grep -n 'Chdir\|Setenv\|127.0.0.1:1' <pkg>/*_test.go`,
   plus package variables assigned in tests.
2. Fix each one as in the table above; opt out only where the table says
   so.
3. Add `t.Parallel()` to every top-level test, and to subtests that share
   nothing.
4. Remove the package's line from `.golangci.yml`.
5. Verify, and record the package's before and after wall time in the
   commit.

## Verify

```bash
golangci-lint run                              # CI's v2.14.0, built with Go 1.27
go test ./<pkg> -race -count=3
taskset -c 0-3 go test ./... -race -parallel 32   # as CI runs it
```

The golangci-lint must be built with Go 1.27 or later. One built with 1.26
refuses the module's 1.27.3 toolchain. Use the dev shell's, or
`go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0`.
