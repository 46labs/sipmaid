# Sipmaid Design Spec

A Go-native SIP/RTP test framework where tests are defined as Mermaid sequence diagrams. Tests run in CI pipelines or as production canaries. The Mermaid diagram is the single source of truth — every arrow is an assertion, every attribute is a contract.

## Stack

- **Signaling + Media:** emiago/diago (built on emiago/sipgo + emiago/media)
  - Pure Go SIP stack (RFC 3261, UDP/TCP/TLS/WS)
  - WAV playback into RTP streams
  - Stereo WAV recording (both call sides)
  - DTMF send/receive (RFC 4733)
  - Codecs: PCMU, PCMA, Opus
- **Audio Verification (Phase 1):** Basic PCM cross-correlation in pure Go
- **Audio Verification (Phase 2):** Perceptual quality scoring (MOS), deferred
- **No SIPp** for functional tests — SIPp is only relevant as an optional load testing tool

## Target Users

Developers and QA engineers who understand SIP/RTP flows. The Mermaid diagrams are not abstracting away SIP complexity — they make flows visual while preserving full control over headers, response codes, media parameters, and timing.

## Architecture

### Library-First

Sipmaid is a Go library with a CLI runner. The core is a library so users can also write Go tests that use sipmaid programmatically for complex scenarios.

### Package Layout

```
sipmaid/
  cmd/sipmaid/           # CLI entry point (run, validate, list)
  pkg/
    parser/              # Mermaid parser → test definition AST
    runner/              # Orchestrates test execution via diago
    endpoint/            # Wraps diago for UAC/UAS endpoint lifecycle
    audio/               # PCM comparison, WAV I/O
    setup/               # Setup/teardown interface + function registry
    report/              # Test results, JUnit XML, JSON output
    variables/           # Variable resolution ({trunk_id}, {local_ip}, etc.)
  tests/                 # Example .md test definitions
  fixtures/              # Reusable setup/teardown .md fixtures
  audio/                 # Reference audio files
```

### CLI Commands

| Command | Description |
|---------|-------------|
| `sipmaid run test.md` | Execute a single test |
| `sipmaid run tests/` | Execute all tests in a directory |
| `sipmaid run -tags smoke tests/` | Filter by tags |
| `sipmaid validate test.md` | Parse and validate without executing |
| `sipmaid list tests/` | List tests with names, tags, descriptions |
| `sipmaid report -format junit` | Output format for CI integration |

## Test Definition Format

A test is a single `.md` file containing one Mermaid sequence diagram. Everything — config, flow, metadata — lives inside the `mermaid` code block.

### Metadata Syntax

- Lines starting with `%% @` are parsed as test attributes
- `@keyword.subkey value` — dot notation for namespacing
- Known `@keyword` = parsed as a test attribute by the framework
- Unknown `@keyword` = rendered/passed through (future extensibility)
- Metadata works in both `%% ` comments (invisible in rendered diagram) and `Note` blocks (visible in rendered diagram) — the author chooses visibility per attribute
- Both are parsed identically by the framework
- Stacked lines before a message arrow all belong to that arrow

### Built-in Keywords

| Keyword | Scope | Description |
|---------|-------|-------------|
| `@name` | test | Test identifier |
| `@description` | test | Human-readable description |
| `@tags` | test | Comma-separated tags for filtering |
| `@timeout` | test or step | Default or per-step timeout |
| `@participant.<name>` | test | Participant config (bind, transport, type) |
| `@media.codec` | test | Default codec |
| `@media` | step | Media instruction (direction, duration) |
| `@media.play` | step | Audio file to play |
| `@media.verify` | step | Which sides to verify (uac, uas, both) |
| `@header` | step | SIP header to set/assert |
| `@body` | step | SIP body type or content |
| `@setup.run` | test | Go setup function reference |
| `@setup.params` | test | JSON params for setup function |
| `@teardown.run` | test | Go teardown function reference |
| `@setup` | test | Reference to a fixture `.md` file |
| `@teardown` | test | Reference to a fixture `.md` file |

### Parser Rules

1. Attributes before `participant` declarations are test-level config
2. Attributes before a message arrow (`->>`, `-->>`) belong to that message
3. `Note` blocks containing `@keyword` are parsed identically to `%%` comments but render visually
4. `Note` blocks without `@` are descriptive only — not parsed
5. Every message in the diagram is an assertion — if the actual flow deviates, the test fails
6. The parser does not limit which SIP methods or response codes are valid — if the author writes it, the runner executes/expects it
7. Header assertions are opt-in: only headers specified via `@header` are checked. The runner does not fail on headers the test didn't assert (DUTs legitimately modify Via, Contact, Record-Route, etc.)
8. Message-level assertions check: method/response code matches, direction matches, and any explicitly asserted headers/body match

### Example Test

```
```mermaid
sequenceDiagram
  %% @name basic-call-with-media
  %% @description Validates basic INVITE flow with bidirectional audio through DUT
  %% @tags smoke, media
  %% @timeout 30s
  %% @participant.UAC bind=0.0.0.0:5060 transport=udp
  %% @participant.UAS bind=0.0.0.0:5062 transport=udp
  %% @participant.DUT type=passthrough target=10.0.0.1:5060
  %% @media.codec PCMU
  %% @media.sample_rate 8000
  %% @setup.run provisioning.CreateTrunk
  %% @setup.params {"name":"test-trunk","ip":"10.0.0.1"}
  %% @teardown.run provisioning.DeleteTrunk

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From: <sip:alice@example.com>
  UAC->>DUT: INVITE
  DUT->>UAS: INVITE

  UAS-->>DUT: 100 Trying
  DUT-->>UAC: 100 Trying

  UAS-->>DUT: 180 Ringing
  DUT-->>UAC: 180 Ringing

  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK

  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 5s
  %% @media.play audio/reference.wav
  %% @media.verify both
  Note over UAC,UAS: RTP Media (5s)

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
```

## Execution Model

### Core Flow

```
CLI receives .md file(s)
  → Parser extracts test definition (config, participants, steps, attributes)
  → Runner resolves variables, calls setup functions
  → Runner creates diago endpoints for each participant
  → Runner executes steps sequentially:
      For each step:
        → Send SIP message (or expect one) with configured headers/body
        → Wait for expected response within timeout
        → If media step: start RTP send/receive via diago
        → Compare actual vs expected — any deviation = fail
  → Runner calls teardown functions
  → Reporter outputs results (pass/fail per step, timing, audio match)
```

### Arrow Semantics

- `UAC->>DUT: INVITE` — UAC sends INVITE to DUT. Runner calls `UAC.Send(INVITE)` then `DUT.Expect(INVITE)` (if DUT is observed) or just sends (if DUT is passthrough)
- `DUT->>UAS: INVITE` — DUT forwards to UAS. Since DUT is not controlled by sipmaid, runner calls `UAS.Expect(INVITE)` only
- `UAS->>DUT: 200 OK` — UAS sends 200 OK. Runner calls `UAS.Send(200 OK)`
- `DUT->>UAC: 200 OK` — runner calls `UAC.Expect(200 OK)`
- `-->>` (dashed) indicates provisional/informational responses — same execution behavior, marked as provisional in the AST

**Key distinction:** For endpoints sipmaid controls (UAC, UAS), it actively sends. For the DUT, sipmaid only observes — it expects messages to arrive from/through the DUT but doesn't control what the DUT does.

### SIP Message Support

The parser does not restrict which SIP methods or response codes are valid. All standard methods are supported: INVITE, ACK, BYE, CANCEL, REGISTER, OPTIONS, REFER, NOTIFY, SUBSCRIBE, UPDATE, PRACK, INFO, MESSAGE, PUBLISH. Any response code (1xx through 6xx) is valid. Re-INVITEs, early media (183), and any other SIP flow the author can draw are executable.

### Timeout Cascade

1. **Test-level** `@timeout 30s` — overall test deadline
2. **Step-level** `@timeout 5s` — max wait for this specific step
3. If no step timeout, a configurable default applies
4. If the test-level timeout expires, all remaining steps fail immediately
5. Timeouts are cumulative — a step that takes 4s of its 5s budget doesn't affect the next step's budget, but does count toward the test-level deadline

### Media Execution

1. Both endpoints start RTP based on SDP negotiated during INVITE/200 exchange
2. If `@media.play` specified — the designated endpoint plays the WAV file via diago
3. If `@media.verify` specified — the receiving endpoint(s) record to temp WAV files
4. Media runs for the specified duration
5. After media completes, audio comparison runs if verification was requested
6. Result includes match score and pass/fail against threshold
7. Media direction is opt-in — not every test requires media. Only steps with `@media` attributes trigger RTP

### Variable Resolution

Variables use `{name}` syntax and resolve at runtime:

- **From setup functions:** `{trunk_id}`, `{extension}` — returned by Go setup code
- **From endpoints:** `{UAC.local_ip}`, `{UAS.local_port}` — populated when endpoints bind
- **From previous steps:** `{call_id}` — captured from SIP headers during execution
- **Built-in:** `{timestamp}`, `{random}` — utility values

### Failure Modes

| Failure | Behavior |
|---------|----------|
| Unexpected message received | Fail the step, log what was received vs expected |
| Timeout waiting for message | Fail the step, continue to teardown |
| Wrong response code | Fail (expected 200, got 486) |
| Wrong headers | Fail if `@header` assertions don't match |
| No RTP when expected | Fail the media step |
| Audio mismatch below threshold | Fail with comparison score |
| Setup function error | Fail entire test before flow starts |
| DUT unreachable | Fail with connection error |

On any step failure, the runner continues to teardown (cleanup must always run) but marks remaining flow steps as skipped.

## Key Interfaces

### Setup/Teardown

```go
type SetupFunc interface {
    Setup(ctx context.Context, params json.RawMessage) (Variables, error)
    Teardown(ctx context.Context) error
}
```

Authors register setup functions with the runner:

```go
setup.Register("provisioning.CreateTrunk", &myTrunkSetup{})
```

### Endpoint

```go
type Endpoint interface {
    Start(ctx context.Context, cfg ParticipantConfig) error
    Send(msg SIPMessage) error
    Expect(msg SIPMessage, timeout time.Duration) (SIPMessage, error)
    PlayAudio(file string) error
    RecordAudio(file string) error
    Stop() error
}
```

### Test Result

```go
type StepResult struct {
    Step        int
    Expected    string
    Actual      string
    Passed      bool
    Duration    time.Duration
    AudioMatch  *AudioResult
    Error       error
}
```

## Output & CI Integration

### Console Output

```
=== RUN   basic-call-with-media
  ✓ Step 1:  UAC -> DUT: INVITE (23ms)
  ✓ Step 2:  DUT -> UAS: INVITE (45ms)
  ✓ Step 3:  UAS -> DUT: 100 Trying (2ms)
  ✓ Step 4:  DUT -> UAC: 100 Trying (3ms)
  ✓ Step 5:  UAS -> DUT: 180 Ringing (5ms)
  ✓ Step 6:  DUT -> UAC: 180 Ringing (7ms)
  ✓ Step 7:  UAS -> DUT: 200 OK (12ms)
  ✓ Step 8:  DUT -> UAC: 200 OK (15ms)
  ✓ Step 9:  UAC -> DUT: ACK (1ms)
  ✓ Step 10: DUT -> UAS: ACK (3ms)
  ✓ Step 11: RTP Media 5s [audio match: 0.94] (5002ms)
  ✓ Step 12: UAC -> DUT: BYE (1ms)
  ✓ Step 13: DUT -> UAS: BYE (4ms)
  ✓ Step 14: UAS -> DUT: 200 OK (2ms)
  ✓ Step 15: DUT -> UAC: 200 OK (3ms)
--- PASS  basic-call-with-media (5.12s)
```

### Machine-Readable Formats

- **JUnit XML** — for CI pipeline integration (Jenkins, GitHub Actions, GitLab CI)
- **JSON** — structured results with per-step detail, timing, audio scores

## Phased Delivery

| Phase | Scope |
|-------|-------|
| **1 — Core** | Mermaid parser, runner, diago endpoint management, basic two-party + DUT flows, pass/fail on signaling, CLI `run`/`validate` |
| **2 — Media** | RTP playback/recording via diago, basic PCM audio comparison, `@media` attributes |
| **3 — Reporting** | JUnit XML, JSON output, `--format` flag, exit codes for CI |
| **4 — Variables & Setup** | Variable resolution, setup/teardown interface, Go function registry |
| **5 — Advanced Flows** | Fixtures (`@setup`/`@teardown` referencing .md files), tag filtering, parallel test execution, negative tests |
| **6 — Audio Quality** | MOS scoring, perceptual comparison, quality thresholds |

## Design Decisions Log

| Decision | Choice | Rationale |
|----------|--------|-----------|
| SIP/RTP stack | diago/sipgo (pure Go) | SIPp can't record audio; PJSUA has no Go bindings. Diago provides native Go SIP + RTP + WAV playback/recording |
| Test format | Mermaid inside .md files | Visual, version-controllable, renders in GitHub/IDEs, single source of truth |
| Config location | All inside Mermaid block | Single block, single syntax, single parser |
| Metadata syntax | `@keyword` in `%%` comments or `Note` blocks | Author controls visibility; `%%` = invisible, `Note` = visible; both parsed identically |
| Multiple attributes | Stacked lines | Each `@keyword` on its own line, all before an arrow belong to that arrow |
| Assertion model | Fully explicit | Diagram is the contract. No implied behavior. Every arrow must happen in order |
| DUT setup/teardown | Go code only | API provisioning is too complex for Mermaid annotations. Go gives full power |
| Architecture | Library-first with CLI | CLI for QA/pipelines, library for programmatic Go tests |
| Audio verification | Layered — basic PCM first | Phase 1: pure Go PCM comparison. Phase 2: perceptual quality scoring |
| Multi-party | UAC + UAS + DUT from start | DUT is a passthrough participant. N-party support designed in but UAC+UAS+DUT is the primary topology |
