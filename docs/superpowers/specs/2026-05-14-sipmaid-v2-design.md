# Sipmaid v2 Design

Multi-dialog SIP testing engine with assertion framework, media analysis, and benchmark mode.

## Context

Sipmaid is a reusable SIP testing framework that executes test scenarios defined as Mermaid sequence diagrams. Tests are Markdown files with annotated Mermaid blocks. Sipmaid parses the diagram, provisions infrastructure via setup hooks, creates SIP endpoints backed by diago (a Go SIP media framework built on sipgo), and executes the message flow step-by-step against a device under test.

Current state (v0.1.x): single-dialog UAC/DUT/UAS topology, TLS, SDES-SRTP, RTP playback/recording, audio comparison, message audit. Built on diago v0.28.0 (sipgo, pion/rtp, pion/srtp, pion/rtcp).

This design evolves sipmaid to support multi-dialog calls, a reusable assertion framework, media analysis, and high-throughput benchmark mode. The primary driver is Microsoft Teams Direct Routing SBC certification (70+ test cases), but the architecture generalizes to Webex, Zoom Phone, WhatsApp, and any SIP interop or load testing.

Future work (not in scope): packet capture to test generation.

## Package Structure

```
sipmaid/
├── cmd/sipmaid/
│   ├── main.go
│   ├── run.go
│   └── validate.go          # NEW: parse + validate without execution
├── pkg/
│   ├── parser/               # Mermaid → AST
│   │   ├── parser.go         # Extended with new annotations
│   │   └── parser_test.go
│   ├── types/                # AST types
│   │   └── types.go          # Extended
│   ├── validate/             # Pre-run validation
│   │   └── validate.go
│   ├── dialog/               # Multi-dialog state machine
│   │   ├── state.go          # Per-dialog state + phase transitions
│   │   ├── manager.go        # Manages all dialogs, variable resolution
│   │   └── dialog_test.go
│   ├── assert/               # Assertion engine
│   │   ├── engine.go         # Dispatches rule evaluation, collects results
│   │   ├── header.go         # SIP header assertions
│   │   ├── sdp.go            # SDP attribute assertions
│   │   ├── media.go          # RTP/RTCP assertions
│   │   ├── tls.go            # TLS assertions
│   │   └── assert_test.go
│   ├── endpoint/             # SIP endpoints (diago-backed)
│   │   ├── endpoint.go       # Interface
│   │   ├── diago.go          # Refactored: dialog state moves to pkg/dialog
│   │   ├── media.go          # RTP play/record (existing)
│   │   └── diago_test.go
│   ├── media/                # Media analysis collectors
│   │   ├── collector.go      # Per-participant stats collection via diago hooks
│   │   ├── ssrc.go           # SSRC stability tracking
│   │   ├── rtcp.go           # RTCP presence/generation detection
│   │   ├── energy.go         # Bidirectional audio energy, clipping detection
│   │   ├── cn.go             # Comfort noise payload detection
│   │   └── dtmf.go           # DTMF event capture
│   ├── generate/             # Number and value generation
│   │   ├── pattern.go        # N/P/X pattern expansion
│   │   ├── pool.go           # File-based number pools (CSV)
│   │   └── generate_test.go
│   ├── runner/               # Execution engines
│   │   ├── functional.go     # Sequential step-by-step runner
│   │   ├── benchmark.go      # Parallel CPS-controlled runner
│   │   └── common.go         # Shared: endpoint lifecycle, media step execution
│   ├── report/               # Markdown report generation
│   │   ├── functional.go     # Per-test step/assertion/media/dialog report
│   │   └── benchmark.go      # Aggregate stats report
│   ├── audio/                # Audio comparison (existing)
│   ├── setup/                # Setup hooks (existing)
│   └── variables/            # Variable interpolation (extended for dialog refs)
├── sipmaid.go                # Public API: RegisterSetup, Run
└── run.go                    # CLI dispatch
```

### Package responsibilities

- **parser**: Mermaid text to `types.TestDefinition`. No I/O, no behavior. Handles all `%%` annotation parsing.
- **types**: Pure data structures. The AST that every other package consumes.
- **validate**: Checks AST correctness before execution. Returns errors with line numbers.
- **dialog**: Multi-dialog state machine. Tracks phase, call-id, tags, route set, CSeq, media session per named dialog. Resolves `{dialog.*}` references.
- **assert**: Stateless evaluation engine. Takes a rule + input (SIP message, SDP body, media stats), returns pass/fail with actual value.
- **endpoint**: SIP endpoint backed by diago/sipgo. Refactored so dialog state lives in `pkg/dialog`. Endpoint handles transport, SIP transaction mechanics, and media session lifecycle.
- **media**: Hooks into diago's `RTPSession` to collect per-participant stats during media phases. Feeds into assert.
- **generate**: Number generation from N/P/X patterns or file pools.
- **runner/functional**: Sequential executor. Steps execute one at a time within a test run (multi-dialog tests have concurrent dialogs, but the runner processes steps sequentially). Stops on first failure.
- **runner/benchmark**: Parallel executor. CPS rate limiting, concurrency control, ramp, statistical aggregation.
- **report**: Renders results as markdown files.

**In-dialog request construction**: Route set, CSeq, and remote target (Contact) for in-dialog requests (BYE, re-INVITE, REFER, NOTIFY) are constructed automatically from dialog state tracked by the dialog.Manager. Test authors never set Route or CSeq — these are RFC 3261 mechanics that the dialog package handles. The `@header` annotation can add extra headers to in-dialog requests but cannot override Route or CSeq. This matches the existing diago endpoint behavior where in-dialog requests are built from captured dialog state.

## Type System

### TestDefinition (extended)

```go
type TestDefinition struct {
    // Existing
    Name          string
    Description   string
    Tags          []string
    Timeout       time.Duration
    Participants  []Participant
    MediaDefaults *MediaDefaults
    Setup         *SetupConfig
    Teardown      *SetupConfig
    Steps         []Step

    // New
    Benchmark *BenchmarkConfig // nil = functional, non-nil = benchmark (implicit from annotations)
    From      *GenerateConfig  // @from random/file
    To        *GenerateConfig  // @to random/file
}
```

No explicit mode field. If `Benchmark` is non-nil (populated from `@cps`, `@concurrency`, etc.), the runner uses benchmark mode. Otherwise functional.

### BenchmarkConfig

```go
type BenchmarkConfig struct {
    CPS            int            // target calls per second
    Concurrency    int            // max simultaneous calls
    Duration       time.Duration  // total run duration
    RampUp         *RampConfig    // gradual ramp from 0 to target CPS
    CallDuration   *DurationRange // per-call duration randomized within range
    PassThreshold  float64        // success rate to pass, 0-100 (default 95, from @pass.threshold)
    MediaSamplePct float64        // % of calls with media analysis, 0-100 (default 1, from @media.sample)
}

type RampConfig struct {
    From     int           // starting CPS
    To       int           // target CPS
    Duration time.Duration // ramp period
}

type DurationRange struct {
    Min time.Duration
    Max time.Duration
}
```

### GenerateConfig

```go
type GenerateConfig struct {
    Type    GenerateType // random or file
    Pattern string       // "+1NXXNXXXXXX" for random
    File    string       // "numbers/originating.csv" for file
}

type GenerateType string

const (
    GenerateRandom GenerateType = "random"
    GenerateFile   GenerateType = "file"
)
```

Number pattern wildcards:

| Char | Range | Meaning |
|------|-------|---------|
| `N` | 2-9 | NPA/NXX first digit (no 0 or 1) |
| `P` | 1-9 | No zero |
| `X` | 0-9 | Any digit |
| anything else | literal | Country codes, fixed digits |

Examples:
- `+1NXXNXXXXXX` — NANP domestic
- `+1212NXXXXXX` — fixed area code 212
- `+44XXXXXXXXXX` — UK
- `+52NXXNXXXXXX` — Mexico

### Step (extended)

```go
type Step struct {
    // Existing
    Index      int
    From       string
    To         string
    Method     string
    StatusCode int
    Type       StepType
    Timeout    time.Duration
    Headers    map[string]string
    Body       string
    BodyType   string
    Media      *MediaConfig
    Dashed     bool
    Label      string

    // New
    Dialog     string       // active dialog name (carried forward by parser until next @dialog)
    Assertions []AssertRule // evaluated after this step executes
    SDP             *SDPConfig   // outbound SDP overrides
    StructuredBody  *BodyConfig  // structured body (@body.type + @body.content or @body.file)
}
```

### AssertRule

```go
type AssertRule struct {
    Domain   AssertDomain // header, sdp, media, tls, ice, allow
    Subject  string       // what to check: "Contact", "crypto", "PROXY", etc.
    Operator AssertOp     // present, absent, matches, contains, equals, format, stable, range
    Value    string       // expected value (glob, literal, range)
}

type AssertDomain string

const (
    AssertHeader AssertDomain = "header"
    AssertAllow  AssertDomain = "allow"
    AssertSDP    AssertDomain = "sdp"
    AssertMedia  AssertDomain = "media"
    AssertTLS    AssertDomain = "tls"
    AssertICE    AssertDomain = "ice"
)

type AssertOp string

const (
    AssertPresent  AssertOp = "present"
    AssertAbsent   AssertOp = "absent"
    AssertMatches  AssertOp = "matches"  // glob pattern
    AssertContains AssertOp = "contains" // substring or set membership
    AssertEquals   AssertOp = "equals"   // exact match
    AssertFormat   AssertOp = "format"   // regex/template match
    AssertStable   AssertOp = "stable"   // value unchanged over time (SSRC)
    AssertRange    AssertOp = "range"    // numeric range (payload type 96-127)
)
```

### Assert Result

```go
// pkg/assert/engine.go

type Result struct {
    Rule   types.AssertRule
    Passed bool
    Actual string // what was found
    Error  string // why it failed (empty on pass)
}

func EvaluateHeader(rule types.AssertRule, msg sip.Message) Result
func EvaluateSDP(rule types.AssertRule, sdpBody []byte) Result
func EvaluateMedia(rule types.MediaAssertRule, stats *media.Stats) Result
func EvaluateTLS(rule types.AssertRule, connState *tls.ConnectionState) Result
```

### SDPConfig (outbound SDP control)

```go
type SDPConfig struct {
    Direction string   // sendrecv, inactive, sendonly, recvonly
    Codecs    []string // override codec list
    Crypto    string   // SRTP crypto suite
    RTCPMux   *bool    // force rtcp-mux on/off
}
```

### BodyConfig

```go
type BodyConfig struct {
    ContentType string // "message/sipfrag", "application/sdp", etc.
    Content     string // inline body content
    File        string // load from file
}
```

### MediaConfig (extended)

```go
type MediaConfig struct {
    // Existing
    Direction MediaDirection
    Duration  time.Duration
    PlayFile  string
    Verify    MediaVerify
    Threshold float64

    // New
    Assertions []MediaAssertRule // per-participant media assertions
}

type MediaAssertRule struct {
    Participant string            // participant name or "both"
    Checks      []string          // ssrc_stable, ssrc_nonzero, bidirectional, no_clipping, etc.
    Properties  map[string]string // srtp=sdes, crypto=AES_CM_128_HMAC_SHA1_80, rtp=plain, codec=PCMU
}
```

### Media Stats

```go
// pkg/media/collector.go

type Stats struct {
    Participant string
    SSRC        []uint32      // all SSRCs seen (stable = len 1)
    RTCPSent    int           // RTCP packets sent by this side
    RTCPRecv    int           // RTCP packets received
    EnergyRecv  float64       // RMS energy of received audio
    EnergySent  float64       // RMS energy of sent audio
    CNDetected  bool          // comfort noise payload (PT 13) seen
    DTMFEvents  []rune        // DTMF digits captured
    Clipping    bool          // audio energy spike at call connect
    SRTPActive  bool          // SRTP negotiated
    SRTPCrypto  string        // negotiated crypto suite
    Codec       string        // negotiated codec
    Duration    time.Duration // actual media duration
}
```

## Dialog State Machine

Each named dialog progresses through phases. The state machine enforces valid transitions and catches test authoring errors.

### Phases

```go
type Phase string

const (
    PhaseInit        Phase = "init"
    PhaseDialing     Phase = "dialing"
    PhaseEarly       Phase = "early"
    PhaseAnswered    Phase = "answered"
    PhaseHeld        Phase = "held"
    PhaseUpdating    Phase = "updating"
    PhaseTerminating Phase = "terminating"
    PhaseTerminated  Phase = "terminated"
)
```

### Transitions

Happy path:
```
init        → dialing       (INVITE sent)
dialing     → early         (1xx received)
dialing     → answered      (2xx received + ACK)
early       → answered      (2xx received + ACK)
answered    → updating      (re-INVITE sent)
answered    → terminating   (BYE sent or received)
updating    → answered      (2xx to re-INVITE, a=sendrecv)
updating    → held          (2xx to re-INVITE, a=inactive)
held        → updating      (re-INVITE resume sent)
held        → terminating   (BYE sent or received)
terminating → terminated    (200 to BYE)
```

Error and cancellation paths (required for cert tests 11510, 11520, 11570, 11580):
```
dialing     → terminated    (CANCEL sent or received)
dialing     → terminated    (3xx-6xx final response)
early       → terminated    (CANCEL sent or received)
early       → terminated    (3xx-6xx final response)
updating    → answered      (re-INVITE rejected: 488, 491 — revert to pre-update state)
updating    → held          (re-INVITE rejected while held — remain held)
init/dialing/early/answered/held/updating/terminating → terminated (transport failure)
```

Invalid transitions return an error with dialog name, current phase, and attempted event.

### Manager

```go
type Manager struct {
    active  string
    dialogs map[string]*State
}

func NewManager() *Manager
func (m *Manager) Set(name string)                     // switch active dialog (creates if new)
func (m *Manager) Active() *State                      // get current dialog state
func (m *Manager) ActiveName() string                  // get current dialog name
func (m *Manager) Get(name string) *State              // get by name
func (m *Manager) Track(name string, msg sip.Message)  // update state from SIP message
func (m *Manager) Resolve(ref string) string            // "{dialog.original.call_id}" → value
func (m *Manager) Names() []string                      // all dialog names
```

`Manager.Resolve` is called by the variable interpolation system when it encounters `{dialog.<name>.<field>}` references. Supported fields: `call_id`, `local_tag`, `remote_tag`, `remote_uri`, `established`.

**Dialog correlation**: The test author controls which dialog is active via `@dialog <name>`. The runner always knows the current dialog from the carry-forward state. `Track()` always mutates the active dialog — there is no inbound message correlation by Call-ID matching. The mermaid sequence diagram is the source of truth for which dialog a message belongs to. This avoids the complexity of runtime dialog matching and keeps the test file deterministic.

## Annotation Reference

### Test-level annotations

```
%% @name <string>                     Test name
%% @description <string>              Test description
%% @tags <comma-separated>            Tags for filtering
%% @timeout <duration>                Overall test timeout
%% @setup.run <hook>                  Setup hook name
%% @setup.params <json>               Setup parameters

%% @participant.<NAME> <key=value>... Participant config
    bind=<addr:port>                  Listen address
    transport=<udp|tcp|tls>           SIP transport
    type=<passthrough>                DUT marker
    target=<addr:port>                DUT target address
    tls_insecure=<true|false>         Skip TLS verification
    tls_server_name=<hostname>        TLS SNI
    srtp=<sdes>                       SRTP mode
    srtp_crypto=<suite>               SRTP crypto suite

%% @media.codec <codec>              Default codec
%% @from <random|file> <pattern|path> From-User generation
%% @to <random|file> <pattern|path>   To-User generation
```

**Setup/teardown contract**: Malformed `@setup.params` JSON is a validation error caught pre-run (the JSON is parseable without executing anything). Unknown hook names (e.g., `@setup.run nonexistent.hook`) cannot be validated pre-run because hooks are registered by the consumer at runtime via `sipmaid.RegisterSetup()` — these fail at execution time with a clear error. Teardown uses the same annotation pattern as setup:

```
%% @teardown.run <hook>               Teardown hook name
%% @teardown.params <json>            Teardown parameters
```

Separate teardown hooks must be stateless — they run without a preceding Setup() call on the same hook instance. If teardown depends on setup state, use the same hook name for both @setup.run and @teardown.run.

### Benchmark annotations

When the parser encounters any benchmark annotation (`@cps`, `@concurrency`, `@duration`, `@ramp`, `@call.duration`), it populates `BenchmarkConfig`. The runner checks `Benchmark != nil` to select benchmark mode.

```
%% @cps <int>                         Target calls per second
%% @concurrency <int>                 Max simultaneous calls
%% @duration <duration>               Total run duration
%% @ramp <from>-<to> over <duration>  Gradual CPS ramp
%% @call.duration <min>-<max>         Per-call duration range
%% @pass.threshold <percent>          Success rate for PASS (default 95%)
%% @media.sample <percent>            % of calls with media analysis (default 1%)
```

### Step-level annotations (before the message)

```
%% @dialog <name>                     Set active dialog (carries forward until changed)
%% @header <Name>: <value>            SIP header on outbound message
%% @sdp.direction <dir>               Outbound SDP direction (sendrecv, inactive, etc.)
%% @sdp.codec <codec, codec, ...>     Outbound SDP codec list
%% @sdp.crypto <suite>                Outbound SDP crypto suite
%% @sdp.rtcp-mux <true|false>        Outbound SDP rtcp-mux control
%% @body.type <content-type>          Body Content-Type (e.g., message/sipfrag)
%% @body.content <payload>            Body content (inline)
%% @body.file <path>                  Body content (from file)
```

**Annotation lifetime**: `@dialog` carries forward until the next `@dialog` declaration. All other step-level annotations (`@header`, `@sdp.*`, `@body.*`) are consumed by the next executable message and then cleared. This prevents stale headers from leaking across steps. Assertion annotations (`@assert.*`) attach to the immediately preceding executed message.

### Assertion annotations (after the message)

```
%% @assert.header <Name> <op> [value]
    present                           Header exists
    absent                            Header does not exist
    matches <glob>                    Glob match on header value
    contains <substring>              Substring match
    equals <value>                    Exact match
    format <template>                 Format validation (e.g., {vendor}/{model}/{firmware})

%% @assert.allow <op> <methods>
    contains REFER, NOTIFY            Allow header includes these methods
    absent REFER                      Allow header does not include this method

%% @assert.sdp.<attr> [op] [value]
    crypto <suite>                    a=crypto line with suite
    codec <codec, ...>               Codec present in SDP
    codec absent <codec>              Codec NOT in SDP
    direction <dir>                   a=sendrecv / a=inactive / etc.
    rtcp-mux present                  a=rtcp-mux present
    telephone-event <range>           telephone-event payload type in range (e.g., 96-127)
    cn present                        Comfort noise offered
    ice-ufrag present                 ICE credentials present
    ice-pwd present                   ICE password present
    candidate <type>                  ICE candidate type (host, srflx)
    profile <RTP/AVP|RTP/SAVP>        Media profile

%% @assert.body.type equals <type>    Body Content-Type exact match
%% @assert.body.content <op> <value>  Body content check (contains, equals, matches)

%% @assert.tls.version <op> <value>   TLS version check (e.g., >=1.2)
%% @assert.tls.cert.san matches <pat> Certificate SAN check
%% @assert.tls.cert.cn matches <pat>  Certificate CN check
```

**Assertion evaluation rules:**
- Assertions attach to and evaluate against the immediately preceding executed step.
- `contains` on `Allow` splits the header value on commas and checks set membership. On other headers, it is a substring match on the full header value.
- TLS assertions evaluate against `tls.ConnectionState` captured during the endpoint's TLS handshake. Asserting TLS on a non-TLS transport is a validation error caught pre-run.
- TLS version comparisons (`>=1.2`, `<=1.3`) are stored with operator `equals` and the full comparison string as the value. The TLS evaluator parses the comparison prefix from the value at evaluation time. This avoids adding comparison operators to the general AssertOp enum for a single domain's syntax.
- If an assertion requires context that is not present (e.g., `@assert.sdp.crypto` on a message with no SDP body), the assertion fails with actual value "no SDP body present". Missing context is a failure, not a skip — silent skips hide real bugs.

**DUT-originated messages**: When the DUT sends a message to a controlled participant (e.g., `DUT->>PROXY: NOTIFY`), pre-step annotations like `@header` and `@body.*` do not apply — the controlled participant is the receiver, not the sender, and cannot construct the outbound message. Pre-step `@header`/`@body.*` annotations on a DUT-originated step are a validation error caught pre-run. Use post-step assertions (`@assert.header`, `@assert.body.type`, `@assert.body.content`) to validate what the DUT sent.

### Media assertions (after @media annotation, before Note)

```
%% @assert.media <participant|both> <checks...> [properties...]

Checks:
    ssrc_stable                       SSRC unchanged for duration
    ssrc_nonzero                      SSRC is not 0
    bidirectional                     Audio energy present both directions
    no_clipping                       No energy spike at call connect
    cn_present                        Comfort noise packets (PT 13) detected
    rtcp_present                      RTCP packets observed
    rtcp_generated                    SBC generates RTCP (not passthrough)
    rtcp_passthrough                  RTCP passed through from other leg
    rtcp_mux                          RTCP multiplexed on RTP port
    srtcp_present                     SRTCP present (encrypted RTCP)

Properties (key=value):
    srtp=sdes                         SRTP negotiated via SDES
    crypto=AES_CM_128_HMAC_SHA1_80    Specific crypto suite
    rtp=plain                         No SRTP (plain RTP)
    codec=PCMU                        Negotiated codec
```

### Visible flow annotations

Mermaid `Note` lines render in the diagram for human readability:

```
Note over PSTN,PROXY: Dialog: original — PSTN calls Teams User 1
Note over PROXY,DUT: Transfer: REFER in consult dialog
Note over PSTN,TEAMS2: Bidirectional audio (merged — PSTN to Teams2)
```

These are informational. Sipmaid does not parse them for behavior (media `Note` lines with `@media` annotations preceding them are the exception — those trigger media steps).

**Media step participant scope**: The `Note over A,B` line that closes a media step defines which participants' media is inspected. `@assert.media PROXY` targets a specific participant. `@assert.media both` targets the two participants named in the Note. If no Note follows the media annotations, participants are inferred from the active dialog's controlled endpoints with active media sessions (the DUT is always excluded since it is passthrough). This is explicit because multi-dialog tests (e.g., merged call leg) may involve participants that were not part of the most recent SIP message.

**Multi-passthrough scoping**: All passthrough participants are excluded from media inspection — they are uncontrolled by definition and sipmaid has no media hooks into them. When more than two controlled participants have active media sessions in a dialog, `both` is ambiguous and the test must use explicit participant names (`@assert.media PSTN`, `@assert.media PROXY`) instead. Using `both` with more than two active controlled endpoints is a validation error.

## Execution Model

### Functional mode

Sequential step execution with dialog tracking, assertion evaluation, and media analysis.

```
Parse → Validate → Setup → Execute Steps → Teardown → Report
```

Step execution loop:

1. Resolve dialog context — if step has `@dialog`, switch active dialog
2. Interpolate variables — resolve `{pod_ip}`, `{dut_address}`, `{dialog.original.call_id}`, etc.
3. Execute — send SIP request/response, or run media phase
4. Track dialog state — update call-id, tags, phase from the SIP message
5. Evaluate assertions — run all `AssertRule` entries attached to this step against the message/SDP
6. For media steps: start collectors, play/record, stop collectors, evaluate `MediaAssertRule` entries
7. Stop on first failure

### Benchmark mode

Parallel execution of the call template with CPS rate limiting.

```
Parse → Validate → Setup → Spawn Workers → Collect Stats → Teardown → Report
```

The benchmark engine:

1. **Rate limiter** (token bucket) controls when new calls start, targeting the configured CPS
2. **Worker pool** bounds max concurrent calls
3. **Ramp controller** adjusts the rate limiter over time during ramp-up
4. Each worker goroutine:
   - Gets a from/to number pair from the generator
   - Creates ephemeral diago endpoints (bind to `:0` for OS-assigned ports)
   - Runs the step sequence (same state machine as functional)
   - Reports result to the stats aggregator
   - Tears down endpoints
5. **Stats aggregator** collects per-call results and computes: CPS achieved, latency percentiles, success/failure counts, peak concurrency

Key differences from functional:
- Endpoints are ephemeral per call, not shared
- Assertions are optional — failures count as failed calls but do not stop the run
- `{call.duration}` interpolates to a random value within the configured range
- No message audit (too expensive at scale)
- Port allocation uses a recycling pool at high concurrency rather than relying on OS assignment

**Number pool behavior**: File-based pools recycle — when the last number is consumed, the pool wraps to the start. This matches real traffic patterns where originating numbers repeat. Random generators do not guarantee uniqueness across concurrent calls; duplicates are expected and valid (real callers make multiple calls).

**Benchmark pass/fail**: Default pass threshold is 95% call success rate. Configurable via `@pass.threshold <percent>` (e.g., `@pass.threshold 99%`). A call is "successful" if it completes the full step sequence without an unexpected failure — tests that intentionally expect error responses (e.g., cert test 11580 expects 488) pass when the expected response is received and assertions match.

**Benchmark failure categories**: The failures table in the benchmark report includes both SIP and non-SIP categories. This distinguishes DUT failures from test infrastructure failures:
- **SIP response errors**: 408, 503, etc. — the DUT returned an unexpected response
- **Assertion failures**: the call completed but an assertion did not match
- **Transport errors**: TCP/TLS connection refused, timeout before any SIP response
- **Runner errors**: internal failures (port exhaustion, generator depletion on non-recycling pools)

**Media sampling**: At high CPS, inspecting every call's media is prohibitive. Default sample rate is 1% of calls. Configurable via `@media.sample <percent>`. Sampled media failures are reported in the media section of the benchmark report but do not count toward the overall pass/fail threshold — they are diagnostic, not gating. This prevents a single RTP hiccup from failing an otherwise successful 100k-call benchmark.

## Validation

Pre-run validation catches errors before any SIP traffic flows.

```go
func Validate(td *types.TestDefinition) []Error

type Error struct {
    Line    int
    Rule    string
    Message string
}
```

### Rules

**Dialog validation:**
- `{dialog.<name>.<field>}` references a dialog declared via `@dialog <name>` earlier in the step sequence
- Dialog names match `[a-z][a-z0-9_-]*`
- Field names are one of: `call_id`, `local_tag`, `remote_tag`
- Referenced dialog has an INVITE step before its state is interpolated into another dialog

**Participant validation:**
- Every participant in an arrow was declared via `@participant.<name>` or `participant` line
- At least one participant has `type=passthrough` (allows cascaded SBC or multi-DUT topologies)
- No two controlled participants bind to the same address:port
- `@assert.media <participant>` references a valid participant name or `both`

**Assertion validation:**
- `@assert.header` operator is one of: `present`, `absent`, `matches`, `contains`, `equals`, `format`
- `@assert.sdp.*` attribute is known: `crypto`, `codec`, `direction`, `rtcp-mux`, `telephone-event`, `cn`, `ice-ufrag`, `ice-pwd`, `candidate`, `profile`
- `@assert.media` checks are known: `ssrc_stable`, `ssrc_nonzero`, `bidirectional`, `no_clipping`, `cn_present`, `rtcp_present`, `rtcp_generated`, `rtcp_passthrough`, `rtcp_mux`, `srtcp_present`
- `@assert.media` properties are known: `srtp`, `crypto`, `rtp`, `codec`
- `@assert.body.type` operator is `equals`
- `@assert.body.content` operator is one of: `contains`, `equals`, `matches`

**Context-sensitive validation** (rules stated in other sections, collected here for the canonical list):
- `@assert.tls.*` on a participant whose transport is not TLS is rejected — TLS state is unavailable on UDP/TCP endpoints
- Pre-step outbound annotations (`@header`, `@sdp.*`, `@body.*`) on a step where the sender is a passthrough participant are rejected — the controlled participant is the receiver and cannot construct the message
- `@assert.media both` when more than two controlled participants have active media sessions is rejected — use explicit participant names
- Malformed `@setup.params` or `@teardown.params` JSON is rejected — the JSON is parseable pre-run without executing anything

**Benchmark validation:**
- `@cps`, `@concurrency`, `@duration` all present when any is present
- `@from` and `@to` present for benchmark tests
- `@call.duration` range: min > 0, max >= min
- `@ramp` target matches `@cps`
- `@pass.threshold` must be 0-100 (percentage); defaults to 95 if absent
- `@media.sample` must be 0-100 (percentage); defaults to 1 if absent

**Variable validation:**
- All `{variable}` references resolve to a setup variable, dialog ref, or built-in
- No circular references

**Number generation validation:**
- Pattern contains only valid characters: digits, `+`, `N`, `P`, `X`
- File path exists when using `@from file` or `@to file`

### CLI

```
sipmaid validate tests/transfer.md    # parse + validate one file
sipmaid validate tests/               # validate all files in directory
sipmaid run tests/basic-call.md       # existing: run a test
sipmaid run tests/                    # existing: run all tests
```

## Reports

All output is markdown. Written to a results directory and printed to stdout.

### Functional report

Written to `results/<test-name>.md`:

```markdown
# 11721-consult-transfer-inbound

**Result:** PASS
**Duration:** 14.2s
**Dialogs:** original, consult, merged

## Steps

| # | Dialog | Step | Duration | Result |
|---|--------|------|----------|--------|
| 1 | original | PSTN -> DUT: INVITE | 2ms | pass |
| 2 | original | DUT -> PSTN: 100 Trying | 12ms | pass |
| 3 | original | DUT -> PROXY: INVITE | 45ms | pass |
| ... | | | | |

## Assertions

| # | Dialog | Assertion | Expected | Actual | Result |
|---|--------|-----------|----------|--------|--------|
| 5 | original | Allow contains REFER, NOTIFY | REFER, NOTIFY in Allow | INVITE, ACK, BYE, CANCEL, REFER, NOTIFY | pass |
| 5 | original | Contact matches *.dallas.sbc... | glob match | unprotected.dallas.sbc.peeredge.test | pass |
| 21 | merged | Replaces present | header present | Replaces: abc;to-tag=x;from-tag=y | pass |

## Media

| Dialog | Participants | Duration | Bidirectional | SSRC Stable | SRTP | Codec | Audio Score |
|--------|-------------|----------|---------------|-------------|------|-------|-------------|
| original | PSTN / PROXY | 2.0s | yes | yes | PROXY: SDES / PSTN: plain | PCMU | 0.94 |
| merged | PSTN / TEAMS2 | 3.0s | yes | yes | TEAMS2: SDES / PSTN: plain | PCMU | 0.91 |

## Dialog Transitions

| Dialog | Transitions |
|--------|------------|
| original | init -> dialing -> answered -> terminating -> terminated |
| consult | init -> dialing -> answered -> terminating -> terminated |
| merged | init -> dialing -> answered -> terminating -> terminated |
```

### Benchmark report

Written to `results/<test-name>.md`:

```markdown
# load-test-domestic

**Result:** PASS (99.86% success)
**Duration:** 300s

## Summary

| Metric | Value |
|--------|-------|
| Target CPS | 500 |
| Achieved CPS (avg) | 487 |
| Achieved CPS (peak) | 502 |
| Total calls | 146,100 |
| Successful | 145,891 (99.86%) |
| Failed | 209 (0.14%) |
| Peak concurrent | 198 / 200 |

## Latency (INVITE to 200 OK)

| Percentile | Value |
|------------|-------|
| p50 | 42ms |
| p95 | 128ms |
| p99 | 340ms |
| max | 1.2s |

## Ramp

| Phase | Duration | CPS |
|-------|----------|-----|
| Ramp | 0-30s | 0 -> 500 |
| Steady | 30-300s | 487 avg |

## Failures

| Category | Detail | Count | % |
|----------|--------|-------|---|
| SIP | 408 Request Timeout | 112 | 54% |
| SIP | 503 Service Unavailable | 52 | 25% |
| Assertion | ssrc_stable failed | 23 | 11% |
| Transport | TLS handshake timeout | 18 | 9% |
| Runner | Port exhaustion | 4 | 2% |

## Media (1% sample)

| Metric | Value |
|--------|-------|
| Bidirectional | 100% |
| SSRC stable | 100% |
| Avg call duration | 74.2s |
```

## Example: Consultative Transfer (11721)

Complete test file showing multi-dialog, assertions, media verification, and visible flow annotations.

```mermaid
sequenceDiagram
  %% @name 11721-consult-transfer-inbound
  %% @description Inbound call, consult then transfer to Teams user (Transferor)
  %% @tags cert, transfer, p1
  %% @timeout 120s
  %% @setup.run pee.provision

  %% @participant.PSTN bind={pod_ip}:15062 transport=udp
  %% @participant.DUT type=passthrough target={dut_unprotected}
  %% @participant.PROXY bind={pod_ip}:15060 transport=tls tls_insecure=true srtp=sdes srtp_crypto=AES_CM_128_HMAC_SHA1_80
  %% @participant.TEAMS2 bind={pod_ip}:15064 transport=tls tls_insecure=true srtp=sdes srtp_crypto=AES_CM_128_HMAC_SHA1_80

  participant PSTN
  participant DUT
  participant PROXY as Teams User 1
  participant TEAMS2 as Teams User 2

  Note over PSTN,PROXY: Dialog: original — PSTN calls Teams User 1

  %% @dialog original
  %% @header From-User: +14155551234
  %% @header To-User: +18005559999
  PSTN->>DUT: INVITE
  DUT-->>PSTN: 100 Trying
  DUT->>PROXY: INVITE
  PROXY->>DUT: 200 OK
  %% @assert.allow contains REFER, NOTIFY
  %% @assert.header Contact matches *.dallas.sbc.peeredge.test
  DUT->>PSTN: 200 OK
  PSTN->>DUT: ACK
  DUT->>PROXY: ACK

  %% @media sendrecv 2s
  %% @media.verify both
  %% @assert.media PROXY srtp=sdes crypto=AES_CM_128_HMAC_SHA1_80
  %% @assert.media PSTN rtp=plain
  %% @assert.media both bidirectional
  Note over PSTN,PROXY: Bidirectional audio (original)

  Note over PROXY,TEAMS2: Dialog: consult — Teams User 1 consults Teams User 2

  %% @dialog consult
  %% @header From-User: +18005559999
  %% @header To-User: +14255551234
  PROXY->>DUT: INVITE
  DUT-->>PROXY: 100 Trying
  DUT->>TEAMS2: INVITE
  TEAMS2->>DUT: 200 OK
  DUT->>PROXY: 200 OK
  PROXY->>DUT: ACK
  DUT->>TEAMS2: ACK

  %% @media sendrecv 2s
  Note over PROXY,TEAMS2: Bidirectional audio (consult)

  Note over PROXY,DUT: Transfer: REFER in consult dialog

  %% @header Refer-To: <sip:+14155551234@{dut_address};Replaces={dialog.original.call_id}%3Bto-tag%3D{dialog.original.remote_tag}%3Bfrom-tag%3D{dialog.original.local_tag}>
  %% @header Referred-By: <sip:+18005559999@proxy.example.com>
  PROXY->>DUT: REFER
  DUT->>PROXY: 202 Accepted

  DUT->>PROXY: NOTIFY
  %% @assert.header Event equals refer
  %% @assert.header Subscription-State contains active
  %% @assert.body.type equals message/sipfrag
  %% @assert.body.content contains 100 Trying
  PROXY->>DUT: 200 OK

  Note over DUT,TEAMS2: Dialog: merged — DUT connects PSTN to Teams2

  %% @dialog merged
  DUT->>TEAMS2: INVITE
  %% @assert.header Replaces present
  TEAMS2->>DUT: 200 OK
  DUT->>TEAMS2: ACK

  %% @dialog consult
  DUT->>PROXY: NOTIFY
  %% @assert.header Event equals refer
  %% @assert.header Subscription-State contains terminated
  %% @assert.body.type equals message/sipfrag
  %% @assert.body.content contains 200 OK
  PROXY->>DUT: 200 OK

  Note over PSTN,DUT: Teardown: original and consult dropped

  %% @dialog original
  DUT->>PSTN: BYE
  PSTN->>DUT: 200 OK

  %% @dialog consult
  DUT->>PROXY: BYE
  PROXY->>DUT: 200 OK

  %% @dialog merged
  %% @media sendrecv 3s
  %% @media.verify both
  %% @assert.media PSTN rtp=plain
  %% @assert.media TEAMS2 srtp=sdes crypto=AES_CM_128_HMAC_SHA1_80
  %% @assert.media both bidirectional
  Note over PSTN,TEAMS2: Bidirectional audio (merged — PSTN to Teams2)

  PSTN->>DUT: BYE
  DUT->>TEAMS2: BYE
  TEAMS2->>DUT: 200 OK
  DUT->>PSTN: 200 OK
```

## Example: Benchmark

```mermaid
sequenceDiagram
  %% @name load-test-domestic
  %% @cps 500
  %% @concurrency 200
  %% @duration 300s
  %% @ramp 0-500 over 30s
  %% @call.duration 30s-120s

  %% @from random +1NXXNXXXXXX
  %% @to random +1NXXNXXXXXX

  %% @participant.UAC bind=0.0.0.0:0 transport=udp
  %% @participant.DUT type=passthrough target={dut_unprotected}
  %% @participant.UAS bind=0.0.0.0:0 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv {call.duration}
  %% @assert.media both bidirectional
  Note over UAC,UAS: RTP Media

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```

## Example: Hold/Resume with SDP Assertions

```mermaid
sequenceDiagram
  %% @name 11411-hold-resume-inbound
  %% @description Inbound call, hold via re-INVITE with a=inactive, resume
  %% @tags cert, hold, p1
  %% @timeout 120s
  %% @setup.run pee.provision

  %% @participant.PROXY bind={pod_ip}:15060 transport=tls srtp=sdes srtp_crypto=AES_CM_128_HMAC_SHA1_80
  %% @participant.DUT type=passthrough target={dut_unprotected_tls}
  %% @participant.PSTN bind={pod_ip}:15062 transport=udp

  participant PROXY as Teams
  participant DUT
  participant PSTN

  %% @dialog call
  %% @header From-User: +14155551234
  %% @header To-User: +18005559999
  PROXY->>DUT: INVITE
  DUT-->>PROXY: 100 Trying
  DUT->>PSTN: INVITE
  PSTN->>DUT: 200 OK
  %% @assert.sdp.crypto AES_CM_128_HMAC_SHA1_80
  %% @assert.sdp.rtcp-mux present
  DUT->>PROXY: 200 OK
  PROXY->>DUT: ACK
  DUT->>PSTN: ACK

  %% @media sendrecv 3s
  %% @media.verify both
  %% @assert.media PROXY srtp=sdes crypto=AES_CM_128_HMAC_SHA1_80
  %% @assert.media PSTN rtp=plain
  %% @assert.media both bidirectional ssrc_nonzero
  Note over PROXY,PSTN: Bidirectional audio pre-hold

  Note over PROXY,DUT: Hold — re-INVITE with a=inactive

  %% @sdp.direction inactive
  PROXY->>DUT: INVITE
  %% @assert.sdp.direction inactive
  DUT->>PSTN: INVITE
  PSTN->>DUT: 200 OK
  DUT->>PROXY: 200 OK
  PROXY->>DUT: ACK
  DUT->>PSTN: ACK

  %% @media silent 5s
  %% @assert.media PROXY srtcp_present
  %% @assert.media PSTN rtcp_present
  Note over PROXY,PSTN: Hold — no audio, RTCP continues

  Note over PROXY,DUT: Resume — re-INVITE with a=sendrecv

  %% @sdp.direction sendrecv
  PROXY->>DUT: INVITE
  %% @assert.sdp.direction sendrecv
  DUT->>PSTN: INVITE
  PSTN->>DUT: 200 OK
  DUT->>PROXY: 200 OK
  PROXY->>DUT: ACK
  DUT->>PSTN: ACK

  %% @media sendrecv 3s
  %% @media.verify both
  %% @assert.media both bidirectional ssrc_stable no_clipping
  Note over PROXY,PSTN: Bidirectional audio post-resume

  PROXY->>DUT: BYE
  DUT->>PSTN: BYE
  PSTN->>DUT: 200 OK
  DUT->>PROXY: 200 OK
```

## Backward Compatibility

Existing v0.1.x test files continue to work without changes:
- No `@dialog` annotation: implicit `default` dialog, single-dialog behavior
- No `@assert.*` annotations: no assertions evaluated (pass/fail based on message flow only)
- No benchmark annotations: functional mode
- No `@from`/`@to`: hardcoded `@header From-User` / `@header To-User` as today

The only breaking change is internal: the Diago endpoint struct loses its single-dialog fields (callID, dialogFromTag, etc.) in favor of `dialog.Manager`. This is not a public API change.
