# Global Development Workflow Standards

Codified development standards, agent definitions, and cross-agent review protocol managed via stow at `~/.config/nixpkgs/home/dotfiles/claude/.claude/`.

## Goal

Global development workflow standards for Claude Code as the primary AI development tool. An AGENTS.md template provides project-level guidance that other tools (Codex, Cursor, Copilot) can consume, but Claude-specific features (rules, agents, skills) are not expected to work outside Claude Code.

## Structure

```
dotfiles/claude/.claude/
├── CLAUDE.md                  # Core principles, review protocol, pointers to rules
├── settings.json              # Existing (unchanged)
├── statusline.sh              # Existing (unchanged)
├── rules/
│   ├── git-workflow.md        # Branching, commits, push policy
│   ├── code-quality.md        # Library-first, no duplication, testing
│   ├── kubernetes.md          # Local=prod, Tilt, Cilium, Gateway API, Helm
│   └── documentation.md       # README, spec, and writing conventions
├── agents/
│   ├── core/
│   │   ├── architect.md       # Plan critique, gap finding, scope challenge
│   │   ├── reviewer.md        # Code quality review (read-only)
│   │   └── qa.md              # Test strategy, coverage analysis
│   ├── language/
│   │   ├── golang.md          # Go idioms, concurrency, error handling, toolchain
│   │   ├── cpp.md             # C++ patterns, memory safety, build systems
│   │   ├── python.md          # Python ecosystem, packaging, type hints
│   │   └── typescript.md      # TS strict, React, Node patterns
│   └── domain/
│       ├── voip.md            # SIP/RTP, oSIPS, FreeSWITCH, CGRates, oﬀer/answer
│       ├── security.md        # OWASP, crypto, auth, secrets (read-only)
│       └── devops.md          # K8s, Helm, CI/CD, Tilt, container patterns
└── templates/
    └── AGENTS.md              # Universal template copied to project roots
```

## CLAUDE.md

Core file, loaded every session. Kept concise. Contains:

### Principles
- User is in the creative/driver seat. Agents execute, not decide.
- Library-first: prefer existing packages over custom implementations. Review for duplication.
- No code without a plan. Investigation and implementation are separate steps.
- Own the problem. Never dismiss environment issues.
- Verify subagent output. Read the actual code before marking complete.

### Two Review Workflows

**1. Spec review protocol (cross-agent, conflict-threaded)**
- Specs and plans are the review surface for cross-agent review cycles.
- Uses git merge conflict format with `|||` threaded discussion.
- Markers stay until the user resolves them. Agents cycle on open conflicts.
- Review-state specs use `.review.md` suffix. Hooks and CI must be configured to skip `*.review.md` for conflict-marker checks.
- Final specs strip markers, add a `## Decisions` section with one-line rationale per key choice. Full thread history preserved in git.
- Format documented in detail below.

**2. Implementation review (source code, standard workflow)**
- Code review, security audit, and test coverage operate directly on source files.
- Uses standard agent roles (reviewer, security, qa) reading and analyzing code.
- Findings reported as structured output, not conflict markers in source.
- Separate from the spec review protocol.

### AGENTS.md Policy
- Every project should have an AGENTS.md in the root.
- Template source: `~/.claude/templates/AGENTS.md`. Scaffolded once per project, then owned by the project.
- Template updates do not auto-propagate. Projects diverge as they accumulate project-specific context.
- Claude creates it from the template if missing. After that, updates are manual and project-driven.
- Refreshed at the end of implementation cycles before push (same as READMEs).

### README Policy
- READMEs at root and module paths are for human consumption.
- Concise. No em-dashes. No AI prose.
- Content: what it is, how to set up, how to run, how to test.
- Mermaid diagrams where they help.
- Refreshed at end of implementation cycles before push.

### Pointers
- References `rules/` for detailed standards (auto-loaded by Claude).
- References `agents/` for available agent roles.

## Rules

Each rule file is auto-loaded by Claude Code. Individually editable.

### rules/git-workflow.md
- Feature branches from main: `feat/`, `fix/`, `chore/`, `hotfix/`
- No ticket? Use a short slug.
- Never commit to main. Never push without explicit ask.
- Commit often, squash before push/merge.
- Signed commits. Conventional prefixes (`feat:`, `fix:`, `docs:`, `test:`, `chore:`, `refactor:`).
- Imperative, concrete subjects. No "misc updates" or "cleanup".
- No Co-Authored-By trailers.
- PRs reviewable in under 30 minutes. Squash merge preferred.

### rules/code-quality.md
- Library-first: use popular/standard libraries over custom code.
- Actively review for places where we duplicate what a library provides.
- No code yeeting: understand root cause before writing fixes.
- Run linters and tests before completing work.
- Testing philosophy:
  - Great test coverage is a goal, not an afterthought.
  - Use testcontainers for integration tests.
  - Use kind environments for Kubernetes integration tests.
  - No `time.Sleep` in tests. Use event watches or polling (Eventually).
  - Table-driven tests in Go.
- Language-specific linting:
  - Go: `golangci-lint`, `go vet`, `go test -race ./...`
  - TypeScript: `eslint`, `tsc --noEmit`
  - Helm: `helm lint`

### rules/kubernetes.md
- Local kind development MUST match production topology.
- Tilt loads infrastructure (Cilium, operators, LGTM, etc.) that production clusters provide.
- `helm/` charts work everywhere: local, stage, prod.
- Override hierarchy: `values.yaml` (base) -> `-stage` / `-prod` overrides.
- Helm charts MUST define resource requests/limits for non-local environments.
- Local deployments omit resource definitions (or set minimal).
- Always use Gateway API. Never raw Ingress.
- Always use external-dns (CoreDNS for local).
- Always use cert-manager (self-signed for local).
- Services accessed through gateway FQDNs, never internal DNS (except databases).
- Pin image tags. Never use `latest` with `IfNotPresent`.
- Increment image tags on rebuild to avoid cache issues.

### rules/documentation.md
- All documentation in markdown.
- Mermaid diagrams for architecture, flows, and sequences.
- Writing style: no adjectives, no em-dashes, no filler, no AI prose.
- Comments only where logic is not self-evident.
- Specs produced via superpowers brainstorming/writing-plans flow.
- Specs are living decision records, not throwaway artifacts.
- Specs include the review thread history (via conflict protocol) until finalized.
- READMEs: concise, practical, human-oriented. Setup, run, test, describe.

## Cross-Agent Review Protocol

### Purpose

Structured review cycle between AI agents (Claude, Codex, others) operating on spec and plan documents. The protocol produces hardened specs where agents agree on scope, gaps, and test coverage.

The conflict thread is temporary working state. Git history preserves the full review thread. Final specs replace the thread with a `## Decisions` section containing one-line rationale summaries for key choices.

This protocol applies only to specs and plans. Code review is a separate workflow (see "Two Review Workflows" above).

### Format

Uses git merge conflict syntax with diff3-style `|||` thread markers.

#### Outer Markers (7-char, git standard)

```
<<<<<<< <agent>
[current proposed content for this section]
||| <agent> [action]
[reasoning]
||| <agent> [action]
[reasoning]
=======
[revised content reflecting latest thread state]
>>>>>>> <agent>
```

#### Thread Entries

Each `|||` line identifies the agent and action:

```
||| codex [gap]
Missing re-INVITE handling for hold/resume and codec renegotiation.
||| claude [accept-partial]
re-INVITE added. Session timers deferred to phase 2.
||| codex [reject]
Session timers are 3 lines of requirements, not a phase blocker. RFC 4028.
||| claude [accept]
Fair. Adding session timers as MUST with 1800s default.
```

#### Actions

| Action | Meaning |
|--------|---------|
| `gap` | Something is missing from the proposal |
| `recommend` | Suggestion for improvement (not blocking) |
| `question` | Needs clarification before proceeding |
| `accept` | Agrees with the proposal or previous response |
| `accept-partial` | Agrees with part, explains what is excluded and why |
| `reject` | Disagrees with reasoning |
| `edit` | Proposes alternative content |

#### Rules

1. The bottom block (between `=======` and `>>>>>>>`) always reflects the latest agreed state.
2. Thread entries accumulate. Do not remove previous entries during review.
3. Multiple conflicts can exist in the same document simultaneously.
4. Only the user resolves conflicts (strips markers, keeps final content).
5. On resolution: thread is removed, key decisions added to a `## Decisions` section. Git history is the full audit trail.
6. Agents should read all open conflicts before adding new ones to avoid duplicates.

#### File Convention

Review-state specs use the `.review.md` suffix (e.g., `2026-05-16-feature-design.review.md`). Pre-commit hooks and CI checks that flag merge-conflict markers must be configured to skip `*.review.md` files (e.g., `exclude: '\.review\.md$'` in pre-commit config, or path filter in CI). When all conflicts are resolved, the file is renamed to `.md` (dropping `.review`).

This is an implementation requirement: the suffix convention only works if hooks/CI are set up to honor it.

### Document States

| State | Meaning |
|-------|---------|
| `draft` | Initial proposal, not yet reviewed |
| `review` | Contains open `<<<<<<< / >>>>>>>` conflicts |
| `final` | All conflicts resolved, markers stripped, ready for implementation |

State is tracked in the document's YAML frontmatter:

```yaml
---
status: review
authors: [claude, codex]
---
```

## Agent Definitions

### Core Agents

#### architect.md
- **Tools**: Read, Glob, Grep, Bash, Write, Edit
- **Model**: opus
- **Workflow**: Spec review protocol. Operates on plans and specs.
- **Role**: Critiques plans, finds gaps, challenges scope, produces condensed briefs.
- **Constraints**: Does not implement. Focuses on dependencies, interfaces, ordering, risk.

#### reviewer.md
- **Tools**: Read, Glob, Grep, Bash
- **Model**: opus
- **Workflow**: Implementation review. Operates on source code.
- **Role**: Code quality review. Library-first checks. Duplication detection. Security surface scan.
- **Constraints**: Read-only. Files findings as structured output, does not fix.

#### qa.md
- **Tools**: Read, Glob, Grep, Bash, Write, Edit
- **Model**: sonnet
- **Workflow**: Both. Reviews test strategy in specs. Implements and analyzes tests in source.
- **Role**: Test strategy, coverage gap analysis, test implementation.
- **Focus**: Table-driven tests, testcontainers, integration test design, no sleep-based timing.

### Language Agents

Each language agent carries ecosystem-specific knowledge: idioms, toolchain, linting, dependency management, testing patterns, common pitfalls.

#### golang.md
- **Tools**: Read, Write, Edit, Glob, Grep, Bash
- **Model**: sonnet
- **Focus**: Go idioms, concurrency (goroutines, channels, errgroup), error wrapping, `golangci-lint`, table-driven tests, testcontainers-go, module management, race detection.

#### cpp.md
- **Tools**: Read, Write, Edit, Glob, Grep, Bash
- **Model**: sonnet
- **Focus**: Modern C++ (17/20/23), RAII, smart pointers, CMake, sanitizers (ASan, TSan, UBSan), Catch2/GTest, memory safety patterns.

#### python.md
- **Tools**: Read, Write, Edit, Glob, Grep, Bash
- **Model**: sonnet
- **Focus**: Type hints, pytest, virtual environments, packaging (pyproject.toml), linting (ruff), async patterns.

#### typescript.md
- **Tools**: Read, Write, Edit, Glob, Grep, Bash
- **Model**: sonnet
- **Focus**: Strict mode, no `any`, no `@ts-ignore`, React patterns, Vite, Playwright, fetch-based clients, ESLint.

### Domain Agents

Domain agents are language-agnostic. They carry protocol, standards, and operational knowledge.

#### voip.md
- **Tools**: Read, Write, Edit, Glob, Grep, Bash
- **Model**: opus
- **Focus**: SIP (RFC 3261), SDP (RFC 4566), RTP/RTCP, oﬀer/answer model, oSIPS, FreeSWITCH, CGRates, oSIPS/sipgo/diago, oSIPS modules (dialog, drouting, cgrates, topology_hiding), oSIPS operator patterns, CDR pipeline, oSIPS scripting, oSIPS event route, oSIPS pseudo-variables, oSIPS module parameters, media anchoring, oSIPS/FreeSWITCH integration.
- **Constraints**: Billing must be fail-closed. CDRs never in PostgreSQL. Decimal math only for money.

#### security.md
- **Tools**: Read, Glob, Grep
- **Model**: opus
- **Role**: Security audit. OWASP Top 10, JWT validation, RBAC, crypto review, secrets management, container hygiene, SIP-specific threats (registration flood, toll fraud, oSIPS ACL).
- **Constraints**: Read-only. Files findings as structured reports.

#### devops.md
- **Tools**: Read, Write, Edit, Glob, Grep, Bash
- **Model**: sonnet
- **Focus**: Kubernetes, Helm, Tilt, Kind, Cilium, Gateway API, cert-manager, external-dns, GitHub Actions, Dockerfiles, GHCR. Local=prod topology. Idempotent recipes. Three-layer Helm values.

## AGENTS.md Template

The template in `~/.claude/templates/AGENTS.md` provides a universal starting point copied to project roots. Contains:

- Project description (filled per project)
- Architecture summary
- Setup / run / test commands
- Code conventions (language-specific sections)
- Git workflow (mirrors rules/git-workflow.md)
- Review protocol reference (points to the conflict format spec)
- Testing requirements

AGENTS.md is the cross-tool bridge. Codex and Cursor read it natively. Other tools (Copilot, etc.) can often consume similar project-level instruction files. Claude reads both CLAUDE.md and AGENTS.md. Content overlap with CLAUDE.md is expected and acceptable.

**What AGENTS.md contains:** Project description, architecture, commands, code conventions, git workflow, testing requirements. Universal guidance any tool can follow.

**What AGENTS.md does not contain:** Claude-specific features (rule file references, agent definitions, skill invocations, superpowers workflow references). Those live in CLAUDE.md and `.claude/`.

**Lifecycle:** Scaffolded from template once. After that, the project owns the file. Template is a starting point, not a sync source.

## Stow Integration

All files live in `~/.config/nixpkgs/home/dotfiles/claude/.claude/`. Running `stow claude` from the dotfiles directory creates symlinks in `~/.claude/`. No nix module changes needed.

New directories to create:
- `dotfiles/claude/.claude/rules/`
- `dotfiles/claude/.claude/agents/core/`
- `dotfiles/claude/.claude/agents/language/`
- `dotfiles/claude/.claude/agents/domain/`
- `dotfiles/claude/.claude/templates/`

## Iteration Plan

This is a living system. Expected evolution:
- Agent definitions grow as best practices accumulate.
- New language and domain agents added as needed.
- Review protocol refined through usage.
- Rules updated as conventions solidify.
- AGENTS.md template evolves per project type.
