# Test plans: provision once, run scenarios in order

Status: Draft v5, 2026-10-21. v1-v5 reviewed by Codex (13, 6, 3, 2 and 1 findings, all accepted; v5's constraint wording fixed in place).

## Goal

Run many scenarios against one provisioned environment. A plan is a markdown
file that names a setup hook, an ordered list of scenarios and checks, and a
teardown. The plan's setup runs once, every entry runs in document order, and
teardown runs once at the end.

sipmaid shares nothing between scenarios today: each runs its own `@setup.run`
and teardown (`run.go:260`, `run.go:679`). PEE's hook caches its fixture (TLS
config, zones, trunk groups) per process (`e2e/sip/setup.go:593`), but its
justfile starts one `sip-test` process per scenario (`justfile:1126`), so every
scenario of a suite authenticates, discovers the location and provisions the
fixture again. PEE's verify scenarios assert an earlier scenario's CDR, report
or recording through a setup `mode` and place a call of their own only so
sipmaid has a SIP flow to run; the order they depend on lives in the justfile's
file lists.

## Constraints

- A scenario keeps running on its own. A plan references scenario files; it
  does not change their syntax or meaning.
- No change to existing annotations, the `setup.Func` interface, or a run with
  no plan in it, except the fixes to the scenario async read and the benchmark
  teardown and async paths (section 4), which apply to every run.
- Everything a plan needs is checked before its setup runs: files exist, parse
  and validate; every hook and check is registered; every `after=` target is
  an earlier entry. A typo does not cost a provision.
- Plan teardown runs whenever plan setup succeeded, including after a failed
  entry, `on_failure stop`, or a cancelled context.
- sipmaid only. The PEE adoption follows the tag, as for every sipmaid change.

## Non-goals

- Environment lifecycle (Coder VM, Kind). The cluster must exist before plan
  setup can authenticate against it; PEE's justfile owns bring-up.
- Parallel entries. A plan is sequential; the benchmark path is the concurrent
  one.
- Nested plans.
- Hooks around a scenario (before its call, after its call). A check runs
  between entries and sees what earlier entries left behind; an assertion on a
  scenario's own call stays in that scenario's setup.

## Design

### 1. Plan file

A plan is a `.md` file with exactly one fenced block whose info string is
`sipmaid-plan`. Prose around it is documentation and is ignored. Inside the
block, lines use the scenario annotation syntax (`%% @key value`, parsed by the
same `parseAttribute`):

````markdown
# PEE SIP regression

```sipmaid-plan
%% @name pee-sip
%% @setup.run pee.provision
%% @setup.params {"location": "dallas"}
%% @on_failure continue

%% @run ../tests/basic-call.md
%% @run ../tests/rated-domestic-call.md
%% @check pee.assert {"mode": "assert-rated-report"} after=rated-domestic-call
%% @check pee.assert {"mode": "assert-notification-contacts"} tags=emergency
%% @run ../tests/reinvite-media-count.md
```
````

Plan-level keys, before the first entry:

| Key | Meaning |
|---|---|
| `@name` | Plan name; defaults to the file's base name. |
| `@setup.run`, `@setup.params` | One `setup.Func`, run once before the first entry. |
| `@teardown.run`, `@teardown.params` | As for a scenario; default is the setup hook's `Teardown`. |
| `@teardown.timeout` | Bound on plan teardown (Go duration). Default `5m`. |
| `@on_failure` | `continue` (default) or `stop`: after a failed entry, skip the rest. Teardown runs either way. |

Entries, in order:

| Entry | Meaning |
|---|---|
| `%% @run <path>` | A scenario file, relative to the plan file. Functional or benchmark. |
| `%% @check <name> [json] [after=<s>[,<s>]] [tags=<t>[,<t>]]` | A registered check (section 3). |

`after=` names scenarios by `@name`; each must be an earlier `@run` entry. A
check whose `after=` scenario failed or did not run is reported `skipped` with
the reason.

Tags (`--tags`), decided in preflight: a scenario entry is selected by its
own `@tags`. A check with `after=` is selected when all its `after=` scenarios
are selected. A check without `after=` is selected by its `tags=`; with no
`tags=` it is selected only when no `--tags` filter is given. `after=` and
`tags=` on one check is a validation error. An unselected entry is reported
`skipped` (filtered). A selected check whose `after=` scenario then fails or
is skipped by `on_failure stop` is reported `skipped` with that reason.

Validation errors: a plan key after the first entry, an unknown key, a second
`sipmaid-plan` block, a `@run` of a plan file, a duplicate scenario `@name`
within the plan, an `after=` target that is not an earlier `@run` entry,
`after=` with `tags=`.

### 2. Variables

Plan setup returns `*setup.SetupResult` like a scenario's. Its `Vars` are the
plan variables. They are never mutated after setup returns. For each entry
sipmaid builds a fresh set: a copy of the plan variables, then, for a scenario
with its own `@setup.run`, that hook's variables merged on top (scenario keys
win). A nil set on either side counts as empty. The result resolves into the
participants and `host_override:` keys as `run.go:279` and `run.go:569` do now.
A check receives its own copy of the plan variables.

A scenario's `@setup.run` hook is called with `Setup` as today. A hook that
needs the plan's state across both levels registers one instance under both
names, so the instance carries it. PEE's `PEESetup` does this already: its
fixture, token, IDs and baseline live on the receiver (`setup.go:55`), and the
checks read receiver state such as `caleaOrderID` (`setup.go:5235`).

Plan setup's `AsyncJobResult`, if set, is read after the last entry, in a
`select` with the run's context: a result fails the plan when it is an error,
and a cancelled context records `async job: cancelled` instead of waiting.
Either goes to `PlanReport.AsyncError`, and teardown follows in both cases.

### 3. Checks

A check is a named assertion with no SIP flow, run between entries:

```go
// Check asserts state that earlier plan entries produced (a CDR, a report, a
// recording). It returns nil when the assertion holds.
type Check interface {
    Check(ctx context.Context, params json.RawMessage, vars *variables.Variables) error
}
```

Registered beside setup hooks: `sipmaid.RegisterCheck(name, c)` and
`Registry.RegisterCheck` / `Registry.GetCheck`, a separate name space from
setup hooks.

A check fits an assertion over artifacts an earlier entry left: a CDR, a
report row, a recording, a PCAP export. An assertion that must watch a call as
it happens (subscribe before it, sign its INVITE, match its DNIS) stays a
scenario setup mode.

### 4. Execution

`Run` receives paths as today. `collectFiles` reads each named file; a file
with a `sipmaid-plan` block is a plan. In order:

1. **Preflight**: parse the plan and every `@run` file, apply the benchmark
   overrides (`applyBenchmarkOverrides`, as `run.go:208` does before
   validation), validate (`validate.Validate`), apply tag selection, and
   resolve every hook and check name in the registry. Any error fails the plan
   with no hook called; its phase is `preflight` and the errors go to
   `PlanReport.Error`.
2. **Setup**: plan `@setup.run`. On error no entry runs and the plan's phase
   is `setup`.
3. **Entries** in order. A scenario entry runs through `runFunctional` /
   `runBenchmark` with its variable set (section 2). A check entry calls
   `Check`. `on_failure stop` marks the entries after the first failure
   `skipped`.
4. **Teardown**: plan teardown on its own goroutine with a context derived
   from `context.WithoutCancel(ctx)` with the `@teardown.timeout` deadline, so
   an interrupted run still releases what it provisioned. sipmaid waits for
   the hook to return or for the deadline, whichever is first; a hook that
   ignores its context is abandoned at the deadline and reported
   (`teardown timed out after 5m`). A teardown error or timeout fails the plan
   (`PlanReport.TeardownError`). After a timeout the hook may still be running
   against shared state, so the run starts nothing more: every later plan and
   scenario in the run is reported skipped (`previous plan teardown still
   running`).

`runBenchmark` today never reads its setup's `AsyncJobResult` and only prints a
teardown error (`run.go:296`, `run.go:426`), so a benchmark passes through
both; and its endpoint-start and number-generator failures return before
teardown (`run.go:354`, `run.go:375`), leaking the shared sockets and what
setup provisioned. Phase 3 defers the endpoint stop and the scenario teardown
right after setup succeeds, so every exit runs them, and brings the rest in
line with `runFunctional` (`run.go:525`, `run.go:541`): the async error fails
the scenario, a teardown error is a run error. Both paths read a scenario's
`AsyncJobResult` in a `select` with the run's context, as the plan does
(section 2), so a cancelled run reaches endpoint cleanup, scenario teardown
and plan teardown instead of blocking on a channel that never sends
(`run.go:525` receives unconditionally today). This applies inside and outside
plans, and closes the simplification spec's queued item (benchmark error
paths without teardown).

A directory argument skips plan files with a printed line
(`— plan.md: skipped (plan; name it to run)`), so a directory that holds a
plan and its scenarios does not run each scenario twice. A plan runs when named.
Several plans and plain scenarios may be named in one run; each plan is
independent, except that a plan teardown timeout ends the run (step 4).

`sipmaid validate plan.md` runs preflight without the registry check, which
needs the embedding binary's hooks.

### 5. Report

The console prints a plan header, each entry's line as now (checks get the same
`✓`/`✗`/`—` form), and a plan summary line. The markdown report per scenario
is unchanged.

`RunReport` (`pkg/report/run.go`) gains:

```go
Plans []PlanReport `json:"plans,omitempty"`

type PlanReport struct {
    Path          string      `json:"path"`
    Name          string      `json:"name"`
    Phase         string      `json:"phase"` // preflight | setup | complete
    Passed        bool        `json:"passed"`
    Error         string      `json:"error,omitempty"` // preflight errors
    SetupError    string      `json:"setup_error,omitempty"`
    AsyncError    string      `json:"async_error,omitempty"`
    TeardownError string      `json:"teardown_error,omitempty"`
    Entries       []PlanEntry `json:"entries"`
}

type PlanEntry struct {
    Kind   string `json:"kind"`   // scenario | check
    Ref    string `json:"ref"`    // scenario path, or check name
    Status string `json:"status"` // passed | failed | skipped
    Reason string `json:"reason,omitempty"`
}
```

and `RunTotals` gains `Checks` (`ran`, `passed`, `failed`, `skipped`), so a
failed check shows in the totals. A scenario entry that ran also appears in
`Scenarios` with a new `Plan` field (plan name), and scenario totals count it
as today; a selected scenario entry that `on_failure stop` skipped counts in
`selected` only, which is the existing "cut short" signature. Skipped entries
of either kind appear only in `PlanReport.Entries`, never in `Scenarios`.

The root `phase` keeps its meaning (`setup` when nothing ran and a setup
failed): a plan setup failure is also recorded with `AddSetupError`, and
`Finalize` tests `Ran + Checks.Ran == 0` with a setup error. A plan's own setup
death is its `PlanReport.Phase`, which holds in a run that also ran other
scenarios.

A plan passes when preflight, setup, every selected entry, the async job and
teardown pass, and at least one entry ran; a check skipped because its
`after=` scenario failed adds no failure of its own (the scenario's failure
already counts). `Finalize` changes its positive-work test from `Ran > 0` to
`Ran + Checks.Ran > 0`, and fails the run on any failed check or failed plan,
so a tag filter that selects only a passing check passes and one that selects
nothing still fails.

### 6. Embedded API

- `sipmaid.RegisterCheck(name string, c setup.Check)`.
- `setup.Check` as above.
- `sipmaid.Run` accepts plan paths with no new option.

## PEE adoption (follow-up, not this spec)

- Register the existing `PEESetup` instance as the plan hook; its fixture
  cache then lasts the whole plan. Scenario `@setup.run pee.provision` lines
  keep their params (`softphone`, `tg_bypass_media`, `codec-*-ingress`,
  `refer-*`) and run against the same instance.
- `Teardown` returns the trunk-group restore error instead of logging it
  (`setup.go:1927`), so a failed restore fails the plan.
- Move the modes that read an earlier scenario's artifacts (rated report and
  cost, PCAP export and export by leg, CALEA, number tags, route
  block/allow/tag, rate modes, dial, applications, emergency, notification
  contacts, TG CPS after a bench) to checks; their verify scenarios become
  `@check` entries. `assert-ingress-zone`, `assert-live-calls*` and
  `assert-stir-*` observe their own scenario's call and stay setup modes.
- Replace the `just e2e <target>` functional file lists with plan files. Bench
  targets keep file lists: `CALLDUR` rewrites each scenario's `%% @media` line
  (`justfile:1167`).

## Testing

- `pkg/parser`: table tests for `ParsePlan`: keys, entry order, `after=` and
  `tags=` forms, JSON params with spaces, each validation error in section 1.
- `pkg/validate`: plan validation, relative path resolution, nested plan,
  duplicate scenario names, forward `after=`.
- Root package, mock registry, loopback scenarios from `tests/`:
  setup once and teardown once across N entries; entry order; plan variables
  reach participants with no scenario hook; scenario variables win the merge
  and do not leak into the next entry; `after=` skip on a failed scenario;
  tag selection of scenarios and checks; `on_failure stop`; plan setup failure
  runs no entry and sets the plan phase; teardown after cancellation and on
  timeout, including a hook that ignores its context, after which later plans
  and scenarios are skipped; plan async error, and cancellation while waiting
  on it; root phase `setup` for a run whose only plan fails setup;
  preflight failure calls no hook and sets the plan phase; benchmark overrides
  in preflight; directory skip; a check-only selection passes; skipped entries
  stay out of `Scenarios`; cancellation while a scenario waits on its async
  job; benchmark async and teardown errors, and teardown
  on its start and generator failures.
- `TestPlans`: runs `tests/plans/*.md` (`TestScenarios` globs `tests/*.md`
  only, `scenarios_test.go:27`); `testdata/report` golden with a `plans`
  section and check totals.

## Phases

1. Types and parser: `types.Plan`, `types.PlanEntry`, `parser.ParsePlan`,
   `parser.IsPlan`.
2. Validation and preflight: `validate.ValidatePlan`, path resolution,
   benchmark overrides, tag selection, registry resolution.
3. Execution: plan executor in the root package, `setup.Check`,
   `RegisterCheck`, per-entry variables, `after=`, `on_failure`, teardown
   bound; context-aware async reads; `runBenchmark` deferred cleanup, async
   and teardown errors.
4. Report: `PlanReport`, check totals, `Finalize`, console, JSON golden.
5. CLI and docs: `run` and `validate` with plans, directory skip, `TestPlans`,
   README section, AGENTS.md.

## Decisions

<<<<<<< plan-format
||| claude [recommend] A fenced `sipmaid-plan` block with `%% @` lines: one attribute parser for scenarios and plans, an explicit entry order, and checks expressed on one line. The alternative, a markdown ordered list of links (`1. [Basic call](tests/basic-call.md)`), reads better on GitHub but needs a second syntax for checks and plan config, and a prose list is easy to break by editing.
=======
Fenced `sipmaid-plan` block with `%% @` lines.
>>>>>>> plan-format

<<<<<<< plan-vars-to-hooks
||| claude [recommend] v1: optional `setup.FuncInPlan` interface passing plan variables to scenario hooks.
||| codex [gap] PEE's state is the `PEESetup` receiver, not variables (`setup.go:55`, `setup.go:5235`); two registrations of `NewPEESetup()` re-provision and lose the producer's state. Its fixture is already cached per process (`setup.go:593`), so `FuncInPlan` is not what yields the provisioning win.
||| claude [edit] Verified. v2 drops `FuncInPlan`: plan variables reach participants and checks; hook state shared across levels lives on one registered instance.
=======
No new hook interface. Plan variables resolve into participants and go to checks; a hook shares state across plan and scenario by registering one instance under both names.
>>>>>>> plan-vars-to-hooks

<<<<<<< checks-scope
||| codex [gap] `assert-ingress-zone` (`setup.go:1703`), `assert-live-calls*` (`setup.go:1716`) and `assert-stir-*` (`setup.go:1816`) observe their own scenario's call; a post-entry check cannot.
||| claude [accept] Verified. Checks are for prior artifacts; around-scenario hooks are a non-goal; the adoption list names which modes move.
=======
Checks assert prior artifacts only.
>>>>>>> checks-scope

<<<<<<< teardown-bound
||| claude [recommend] v1: fixed 60 s plan teardown bound.
||| codex [gap] PEE restores trunk groups sequentially, each wait up to 60 s (`setup.go:4397`, `setup.go:4997`), and its `Teardown` returns nil on a failed restore (`setup.go:1927`).
||| claude [edit] `@teardown.timeout`, default 5m; a timeout or error fails the plan. The nil return is PEE's to fix (adoption list).
=======
`@teardown.timeout`, default 5m.
>>>>>>> teardown-bound

<<<<<<< v1-report-and-preflight
||| codex [gap] v1: `after=` allowed forward references (false green); `Merge` mutates its receiver (`variables.go:66`), leaking scenario variables into later entries; checks bypassed `--tags`; failed checks left `totals.failed` at 0 (`run.go:172` in report); root `phase` cannot carry a later plan's setup death (`run.go:185` in report); no field for the plan async error; preflight skipped benchmark overrides (`run.go:208`); `runBenchmark` ignores async and teardown errors (`run.go:296`, `run.go:426`); `TestScenarios` globs `tests/*.md` only; `CALLDUR` rewrites scenario files.
||| claude [accept] All verified. v2: backward-only `after=`, a fresh variable set per entry, check tag selection, check totals, per-plan phase, `AsyncError`, overrides in preflight, the benchmark fix in phase 3, `TestPlans`, bench targets keep file lists.
=======
Applied in v2.
>>>>>>> v1-report-and-preflight

<<<<<<< v2-review
||| codex [gap] v2: a context deadline cannot stop a hook that ignores it (`run.go:703`); benchmark start and generator failures return before teardown (`run.go:354`, `run.go:375`); `Finalize` needs `Ran > 0` (`report/run.go:190`), so a check-only selection fails; `after=` with `tags=` composes ambiguously and "ran" is not decidable in preflight; no place for a preflight failure; `ScenarioReport` has only `Passed` (`report/run.go:76`), so skipped entries there count as failures.
||| claude [accept] All verified. v3: teardown on a goroutine with a hard deadline; deferred benchmark cleanup; `Ran + Checks.Ran > 0`; `after=` with `tags=` rejected and selection decided in preflight; phase `preflight` with `Error`; skipped entries only in `PlanReport.Entries`.
=======
Applied in v3.
>>>>>>> v2-review

<<<<<<< v3-review
||| codex [gap] v3: an abandoned teardown keeps running against a shared hook instance while a later plan sets up; the unconditional async receive (`run.go:525`) can block before teardown; a run whose only plan fails setup reports root phase `complete` (`report/run.go:185`).
||| claude [accept] Verified. v4: a teardown timeout ends the run (later work skipped); the async read selects on the context; plan setup failures also go to `AddSetupError` and the phase test counts checks.
=======
Applied in v4.
>>>>>>> v3-review

<<<<<<< v4-review
||| codex [gap] v4: scenario async receives (`run.go:525`) still block a cancelled run before teardown; "each plan is independent" contradicts the teardown-timeout stop.
||| claude [accept] v5: context-aware async reads in both scenario paths; independence qualified.
=======
Applied in v5.
>>>>>>> v4-review

<<<<<<< directory-plans
||| claude [recommend] Directory arguments skip plan files and print the skip; plans run when named. Running both would run each scenario once in the plan and once standalone.
=======
Directory arguments skip plans.
>>>>>>> directory-plans
