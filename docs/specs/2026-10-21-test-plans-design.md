# Test plans: provision once, run scenarios in order

Status: Implemented in `97ef790` (#47, v0.2.1). v7, 2026-10-21. v7's `@include` reviewed by Codex in 4 rounds (9, 2, 2, 1 findings, all accepted). v1-v5 reviewed by Codex (13, 6, 3, 2 and 1 findings, all accepted; v5's constraint wording fixed in place). v7 adds `@include`. v6 replaces the `sipmaid-plan` block with a Mermaid flowchart and adds named params blocks; its Codex review (5 rounds: 8, 6, 4, 3 and 1 findings; one round-4 item queued to the simplification spec's G list) is applied.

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
- A plan inside a plan with its own provision. `@include` splices a plan's
  entries into the outer plan's provision (section 1); it never provisions.
- Hooks around a scenario (before its call, after its call). A check runs
  between entries and sees what earlier entries left behind; an assertion on a
  scenario's own call stays in that scenario's setup.

## Design

### 1. Plan file

A plan is a `.md` file whose Mermaid block is a `flowchart`; a scenario's is a
`sequenceDiagram`. `parser.IsPlan` and `parser.ParsePlan` take the whole
document and read it with a line-based fence scanner that follows CommonMark
fences: a fence opens on a line starting, after at most three spaces, with
three or more backticks or tildes, and closes on a line of the same character, at least as long, with
nothing else after trimming. Nothing inside an open fence is scanned, so a
plan quoted in a four-backtick block in a plan's prose is text, not a block.
The info string's first word names the block (`mermaid`, `json`); the
comparison is exact and case-sensitive. A block's body is the lines between
its fences, each with up to the opening fence's indentation removed (as
CommonMark does), joined with `\n`. A file is a plan when its first `mermaid`
block's first line that is neither blank nor `%%`, trimmed, starts with
`flowchart` or `graph` (Mermaid's alias). Scenarios keep `extractMermaidBlock`
(`parser.go:46`) unchanged, including raw unfenced `sequenceDiagram` input; a
plan must be fenced.
No scenario in `tests/`, `e2e/tests/` or PEE's `e2e/sip/tests` opens with
anything but `sequenceDiagram`, so no existing file becomes a plan.
Prose around the block is documentation. Mermaid reads every `%%` line as a
comment, so the plan lives in `%% @key value` lines (parsed by the same
`parseAttribute`) and the nodes draw it; the file renders on GitHub as a chart
of the run:

````markdown
# Microsoft Teams Direct Routing certification

```mermaid
flowchart LR
  %% @name microsoft
  %% @setup.run pee.provision
  %% @setup.params teams-trunks
  %% @teardown.timeout 10m

  setup(["Provision<br/>PSTN UDP + Teams TLS"])

  subgraph sig [Signaling]
    direction TB
    opt["11112 OPTIONS"]
    %% @run ../tests/cert-11112-options-responder.md
    xms["11121 X-MS-SBC"]
    %% @run ../tests/cert-11121-x-ms-sbc.md
  end

  subgraph rate [Rating]
    direction TB
    dom["Domestic call"]
    %% @run ../tests/rated-domestic-call.md
    rated{{"Rated report"}}
    %% @check pee.assert {"mode": "assert-rated-report"} after=rated-domestic-call
  end

  teardown(["Teardown"])

  setup --> sig --> rate --> teardown
```

```json teams-trunks
{
  "trunk_groups": [
    {"name": "pstn-udp",  "transport": "udp"},
    {"name": "teams-tls", "transport": "tls", "profile": "teams", "srtp": "sdes"}
  ]
}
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

`@setup.params` and `@teardown.params` take inline JSON (a value starting with
`{`) or the name of a fenced block in the same file whose info string is
`json <name>`. The block's body is the params, so a trunk definition is not
one line. A name with no such block, a name with two, and a body that is not
valid JSON are parse errors. Named blocks are for plan params only; a
scenario's `@setup.params` is unchanged.

Entries, in order:

| Entry | Meaning |
|---|---|
| `%% @run <path>` | A scenario file, relative to the plan file. Functional or benchmark. |
| `%% @check <name> [json] [after=<s>[,<s>]] [tags=<t>[,<t>]]` | A registered check (section 3). `json` is an object, as inline setup params are. |
| `%% @include <path>` | A plan file, relative to this one. Its entries run here, in its order. |

An include splices the included plan's entries in place of the `@include`
line, recursively, as the first step of preflight (section 4): `after=`, tags,
the duplicate-name check and execution all see the flat list. The plan named
on the command line is the top-level plan; it alone provisions. An included
plan, at any depth, contributes entries only. Each of its `@setup.run`,
`@setup.params`, `@teardown.run` and `@teardown.params` must be absent or
equal to the top-level plan's: hook names as strings, params as their bytes
after `json.Compact` (whitespace aside, exact; reordered keys differ), a named
block resolved in the file that holds it. So an included plan cannot run on a
fixture it did not ask for. Its `@name`, `@on_failure` and
`@teardown.timeout` apply only when it runs alone; the top-level plan's
govern. An include attaches to the node above it like any entry; every entry
it splices, at any depth, reports under the top-level plan's `@include` node
(section 5).

Entries run in the order of their `%% @` lines. The edges, subgraphs and node
shapes are the author's picture and do not affect execution; sipmaid reads no
flowchart grammar beyond a node's id. Each entry attaches to the node defined
on the line above it, as a scenario's `@assert` lines attach to the step above
them: the nearest preceding line that is not blank and not `%%`, trimmed, must
start with `^[A-Za-z][A-Za-z0-9_]*(\[|\(|\{|>|@\{)`, and the captured id is
the entry's node; an edge may follow the shape (`A["x"] --> B`). This is the
one restriction on the drawing: a node that owns an entry is declared with a
shape at the start of a line, not bare (`A`) and not only on the right of an
edge. Node ids are case-sensitive, and an entry on lowercase `end` is
rejected because Mermaid reserves it; sipmaid reads no other node, so other
drawing errors are Mermaid's to report when it renders. The report colors the node with the
entry's status (section 5).

Nodes with no entry are decoration, except the reserved ids `setup` and
`teardown`, which take the plan's own status when defined:

| Node | Pass | Fail | Skip |
|---|---|---|---|
| `setup` | setup returned, async job clean | setup error, async error | preflight failed |
| `teardown` | teardown returned nil | error or timeout | setup never succeeded |

"Setup never succeeded" covers a failed setup hook and a failed preflight. A
plan with no `@setup.run` leaves `setup` uncolored; a plan with no teardown
hook (no `@teardown.run`, no setup hook) leaves `teardown` uncolored. An entry
may not attach to `setup` or `teardown`.

`after=` names scenarios by `@name`; each must be an earlier `@run` entry. A
check whose `after=` scenario failed or did not run is reported `skipped` with
the reason.

Tags (`--tags`), decided in preflight: a scenario entry is selected by its
own `@tags`. A check with `after=` is selected when all its `after=` scenarios
are selected. A check without `after=` is selected by its `tags=`; with no
`tags=` it is selected only when no `--tags` filter is given. `after=` and
`tags=` on one check is a parse error. An unselected entry is reported
`skipped` (filtered). A selected check whose `after=` scenario then fails or
is skipped by `on_failure stop` is reported `skipped` with that reason.

Parse errors (`ParsePlan`, the plan file alone): a plan key after the first
entry, an unknown key, a second `mermaid` block, `after=` with `tags=`, an
entry with no node on the line above, an entry on `setup` or `teardown`, two
entries on one node id, an entry on node `end`, a named params block that is
missing, repeated or not valid JSON, a `classDef sipmaid_*` in any
`;`-separated statement outside quotes (reserved for the report, section 5), a plan `@name` that does not match
`^[A-Za-z0-9._-]+$`.

Validation errors (`ValidatePlan`, across files, after includes are
spliced): a `@run` path that is missing or is a plan, an `@include` path that
is missing or is not a plan, an include cycle (a plan that includes itself
through any chain), one plan file included twice anywhere in the include
tree, an included plan with a `@setup.run`, `@setup.params`,
`@teardown.run` or `@teardown.params` that is set and differs from the
top-level plan's (`@teardown.timeout` is not compared), an include that splices no entries, a
parse error in an included plan, a `@run` scenario that
fails `validate.Validate`, a duplicate scenario `@name` within the plan (two
includes that run one scenario included), an `after=` target that is not an
earlier `@run` entry, a plan `@name` already used by an earlier plan in the
run.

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
whose Mermaid block is a `flowchart` is a plan (`parser.IsPlan`). In order:

1. **Preflight**: parse the plan, then each `@include`d plan recursively,
   checking cycles and setup and teardown keys, and splice their entries;
   then parse every `@run` file of the flat list, apply the benchmark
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

Each plan also writes `results/plans/<name>.md`. Scenario names are free text
and write `results/<name>.md` and a capture directory `results/<name>/`
(`run.go:522`, `run.go:582`), so no plan path is safe from every scenario
name. The collision is caught when the report is written: a path this run
already wrote, or one held by a directory, is not overwritten, and a run error
names it. It costs no provision, so preflight does not check it. When the
scenario comes second, its capture directory fails as any capture directory
failure does today, without failing the scenario (`run.go:587`); that predates
plans and is queued in the simplification spec's G list. The file holds
the plan's flowchart as written, with status lines appended rather than any
node rewritten:

```text
  classDef sipmaid_pass fill:#1f6f43,stroke:#2ea043,color:#fff
  classDef sipmaid_fail fill:#8b1e1e,stroke:#f85149,color:#fff
  classDef sipmaid_skip fill:#3d3d3d,stroke:#8b949e,color:#ccc,stroke-dasharray:4 3
  class setup,opt,dom sipmaid_pass
  class xms sipmaid_fail
  class rated sipmaid_skip
```

and below it a table (node, include, source node, ref, status, duration,
reason) with a `setup` row,
one row per entry and a `teardown` row, the statuses of section 1. The
author's `%% @` lines stay in the block; Mermaid ignores them. Nodes without a
status get no class. The table is the authoritative status: the chart is
appended to, not rewritten, so an author's own `style`, `class` or `:::` on a
status node can override its color, and sipmaid does not parse the drawing to
prevent it. The JSON report carries the same statuses (`PlanReport`).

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
    Kind       string `json:"kind"`   // scenario | check
    Ref        string `json:"ref"`    // scenario path, or check name
    Node       string `json:"node"`   // flowchart node id in this plan's chart
    Include    string `json:"include,omitempty"`     // innermost included plan, when spliced
    SourceNode string `json:"source_node,omitempty"` // the entry's node in Include's chart
    Status     string `json:"status"` // passed | failed | skipped
    Reason     string `json:"reason,omitempty"`
    DurationMS int64  `json:"duration_ms"` // entry wall time; 0 when skipped
}
```

and `RunTotals` gains `Checks` (`ran`, `passed`, `failed`, `skipped`), so a
failed check shows in the totals. A spliced entry's `Node` is the top-level
plan's `@include` node and its `Include` the plan file it was written in (the
innermost, for a nested include), and `SourceNode` its node in that file's
chart. A plan file is included at most once per tree (section 1), so `Node`,
`Include` and `SourceNode` identify every spliced entry. `Include`, and `Ref` for a scenario, are
paths relative to the top-level plan's directory, cleaned, with `/`
separators. The chart colors an include node failed when any of its entries
failed, skipped when all were skipped, and passed otherwise; the table lists
each spliced entry. A plan that fails preflight colors no entry or include
node. An entry's `DurationMS` is its wall time in
the plan: from the moment sipmaid starts the entry to the moment it finishes
it, whatever ran in between (a scenario's setup when it has one, the runner,
its teardown when it has one, or a setup failure that ended it), and for a
check the `Check` call. A `ScenarioReport`'s own `DurationMS`
keeps its meaning (the runner's result, `report/run.go:226`); a ramp benchmark
entry is one `PlanEntry` and one `ScenarioReport` per tier (`run.go:397`). A scenario entry that ran also appears in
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

- `pkg/parser`: table tests for the fence scanner (info string match, closing
  fence, `mermaid-extra` not a `mermaid` block), `IsPlan` (`flowchart`,
  `graph`, `sequenceDiagram`, leading `%%` lines) and `ParsePlan`: keys, entry
  order, node attachment in diagrams that also hold `subgraph`, `direction`,
  `end` and edge lines, the node id pattern, inline and named JSON params, and
  each parse error in section 1. A scenario file still parses as before.
- `pkg/validate`: each validation error in section 1, relative path
  resolution, splicing order across nested includes, `after=` into an
  included plan's scenarios, setup and teardown matching against the
  top-level plan through an include that declares none, params equal after
  `json.Compact` and reordered keys rejected, an empty include.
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
  on its start and generator failures; the named params block reaches the
  hook as its body; with includes: one setup and one teardown, `--tags`
  across spliced entries, the top-level `on_failure` governing spliced
  entries, an include preflight failure calling no hook.
- `TestPlans`: runs `tests/plans/*.md` (`TestScenarios` globs `tests/*.md`
  only, `scenarios_test.go:27`); `testdata/report` golden with a `plans`
  section and check totals; a golden of `results/plans/<name>.md` with every
  status on entry, include, `setup` and `teardown` nodes, and a nested
  include's `Node`, `Include` and `SourceNode` in the JSON and the table.

## Phases

1. Types and parser: `types.Plan`, `types.PlanEntry`, `parser.ParsePlan`,
   `parser.IsPlan`, fence scanner, node attachment, named params blocks,
   parse errors.
2. Validation and preflight: `validate.ValidatePlan` and its errors, `@include`
   splicing, path resolution,
   benchmark overrides, tag selection, registry resolution (`setup.Check`,
   `Registry.RegisterCheck` and `GetCheck` land here, as resolution needs
   them).
3. Execution: plan executor in the root package, `sipmaid.RegisterCheck`, per-entry variables, `after=`, `on_failure`, teardown
   bound; context-aware async reads; `runBenchmark` deferred cleanup, async
   and teardown errors; directory skip (it lives in the same `Run` routing).
4. Report: `PlanReport`, check totals, `Finalize`, console, JSON golden,
   `results/plans/<name>.md` with the status-colored flowchart.
5. CLI and docs: `run` and `validate` with plans, `TestPlans`,
   README section, AGENTS.md.

## Decisions

<<<<<<< plan-format
||| claude [recommend] A fenced `sipmaid-plan` block with `%% @` lines: one attribute parser for scenarios and plans, an explicit entry order, and checks expressed on one line. The alternative, a markdown ordered list of links (`1. [Basic call](tests/basic-call.md)`), reads better on GitHub but needs a second syntax for checks and plan config, and a prose list is easy to break by editing.
=======
||| user [edit] v6: the plan is a Mermaid flowchart, so it renders as a chart of the run; the run report colors the same chart by status.
||| claude [accept] Still one attribute parser: `%% @` lines are Mermaid comments, entries attach to the node on the line above, and order comes from the annotations, so sipmaid parses no edges. `flowchart` versus `sequenceDiagram` tells a plan from a scenario with no new fence.
=======
Mermaid `flowchart` block with `%% @` lines; entries attach to the node above; the report appends status classes.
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

<<<<<<< include
||| claude [recommend] `@include` builds a full regression (`sip.md`) from topic plans (`rating.md`, `refer.md`) on one provision without copying their entries. Running both plans in one command provisions twice; copying entries drifts.
||| user [accept] "lets just add include".
||| claude [edit] An included plan contributes entries only; its setup and teardown keys must be absent or equal to the outer plan's, so a fixture mismatch fails preflight instead of running scenarios against the wrong fixture.
=======
||| codex [gap] v7: nested setup matching ambiguous (immediate includer or top level); the validation list dropped "absent"; JSON equality undefined; section 4's preflight did not splice; a nested entry's node and `Include` path undefined; failed or empty includes had no report meaning; the summary implied `@teardown.timeout` must match; Testing missed tags, `on_failure`, no-hook preflight, nesting and coloring.
||| claude [accept] All verified. Matching against the top-level plan; "set and differs"; equality after `json.Compact`; preflight step 1 splices; the top-level `@include` node and the innermost file, paths relative to the top-level plan; an empty include is an error and a preflight failure colors nothing; summary names the four keys; tests added.
||| codex [gap] v7 round 2: the validation list's "setup or teardown key" took in `@teardown.timeout`; spliced entries lost their own node, so two runs of one check with different params read alike.
||| claude [accept] The list names the four keys; `PlanEntry.SourceNode` keeps the entry's node in its own file.
||| codex [gap] v7 round 3: the markdown table lacked `Include` and `SourceNode`; one child included twice under one include gives identical provenance.
||| claude [accept] The table gains both columns; a plan file is included at most once per tree.
=======
`@include` splices a plan's entries; its `@setup.run`, `@setup.params`, `@teardown.run` and `@teardown.params` are absent or equal to the top-level plan's.
>>>>>>> include

<<<<<<< named-params
||| claude [recommend] Trunk definitions (PEE's Teams profile, TLS and SRTP per trunk group) do not fit one `@setup.params` line. A fenced `json <name>` block in the plan file, named by the key, renders as JSON on GitHub and is passed to the hook unchanged. Plans only: a scenario's `@setup.params` keeps its meaning.
=======
`@setup.params <name>` reads a `json <name>` fenced block in the plan file.
>>>>>>> named-params

<<<<<<< v6-review
||| codex [gap] v6: `results/plan-<name>.md` collides with a scenario named `plan-<name>` and with a second plan of one name (`run.go:521`); node id `end` passes the attachment pattern but breaks Mermaid; the node syntax that owns an entry is unspecified (bare `A`, `A@{ shape }`); an entry on `setup`/`teardown` gets two statuses and their colors are undefined on preflight or setup failure; `extractMermaidBlock` matches substrings and returns one body (`parser.go:47`, `parser.go:69`), so it cannot count blocks or find named JSON blocks; `DurationMS` has two readings and a ramp yields several scenario reports (`report/run.go:221`, `run.go:397`); author styling can override status classes; Testing says attachment "through" lines the format skips, and errors are split ambiguously between parser and validate.
||| claude [accept] All verified. v6: `results/plans/<name>.md`, safe `@name`, duplicate plan names rejected; node id pattern with `@{`, `end` rejected; reserved `setup`/`teardown` with a status table; a line-based fence scanner for plans, scenarios unchanged; `DurationMS` is entry wall time; `sipmaid_*` classDefs and author styling on status nodes rejected; errors split into parse and validation lists.
=======
||| codex [gap] v6 round 2: the scanner did not skip fences nested in a longer fence; the node pattern read as forbidding an edge after the shape; teardown coloring without `@setup.run`; named-params and `after=`/`tags=` errors still called validation errors; a scenario `@name plans/foo` writes a plan's report path (`run.go:521`); `DurationMS` bounds when setup or teardown is absent.
||| claude [accept] All verified. CommonMark fence nesting; edges after the shape allowed; teardown colored by hook presence; errors reclassified; plan/scenario report path collisions rejected; `DurationMS` is entry start to finish.
=======
||| codex [gap] v6 round 3: a scenario named `plans/foo.md` takes the plan report path as its capture directory (`run.go:582`); a run-wide collision check cannot run in a plan's preflight; `:::` after an edge belongs to the right-hand node; CommonMark allows three leading spaces before a fence.
||| claude [accept] Verified. The report collision is detected at write time and is a run error, not a preflight check; `:::` is rejected anywhere on an owner's declaring line; fences may be indented up to three spaces.
=======
||| codex [gap] v6 round 4: a scenario capture directory created after the plan report fails silently (`run.go:587`); the `:::` rule misses `X --> entry:::c` and rejects `entry --> deco:::c`; indented fence bodies keep their indentation, so `flowchart` detection fails.
||| claude [accept-partial] Fence bodies are de-indented and detection trims. Styling: sipmaid stops policing author styling; the entries table is authoritative and only `classDef sipmaid_*` is reserved, so no drawing parse is needed. The silent capture-directory failure predates plans; queued to spec G, not fixed here.
=======
||| codex [gap] v6 round 5: `setup` and `teardown` have statuses but no row in the authoritative table.
||| claude [accept] The table gains `setup` and `teardown` rows.
=======
Applied in v6.
>>>>>>> v6-review

<<<<<<< plan-report-review
||| codex [gap] Phase 4 review, 21 rounds: report paths colliding through symlinks, hard links, a dangling link, the --json path and the run's own inputs; lifecycle nodes missed or invented by Mermaid syntax (edge sides and labels, accDescr blocks, edge ids and property maps); reasons lost or borrowed for failed entries; a cancel or failed setup reported as passed or unfiltered.
||| claude [accept-partial] Fixed, each with a test. Two rules replaced path-by-path guards: a plan report replaces only a file that starts with `PlanReportMarker`, never a command-line input or a path this run wrote; setup and teardown are colored only when the chart's node tokens (labels, link text and metadata removed) name them.
||| claude [reject] Round 21: an @include or @run of a generated report that the report would replace. Such an input always fails preflight (its sipmaid_ classDefs are a parse error; a report is not a scenario), and a marked file is sipmaid's own output, so replacing it with the newer report loses nothing an author wrote.
||| claude [edit] 4-band pass: the path-identity guards (symlinks, hard links, --json path, inputs) and the Mermaid tokenizer for lifecycle nodes are removed. Both chased an open-ended set of edge cases; the marker rule already keeps every authored file.
=======
A plan report replaces only a file starting with `PlanReportMarker`, and never one this run wrote. A node, `setup` and `teardown` included, is colored only when its id and a shape open a chart line.
>>>>>>> plan-report-review
