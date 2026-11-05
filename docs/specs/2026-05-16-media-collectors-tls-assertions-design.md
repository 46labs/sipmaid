# Media Collectors and TLS Assertions

Per-participant RTP/RTCP media collection and TLS transport assertion evaluation for sipmaid v2.

## Context

Sipmaid v2's functional runner evaluates `@assert.media` check-based assertions (e.g., `ssrc_stable`, `bidirectional`) and `@assert.tls.*` assertions. Both currently fail with "not yet implemented." This spec defines the media collector subsystem and TLS assertion evaluation needed to unblock cert test execution.

**Depends on:** Tasks 10-14 from the v2 integration plan (complete). All packages pass tests on branch `feat/v2-design`.

**Scope:** Media collectors + TLS assertions only. Benchmark runner, ICE assertions, and DTMF/advanced codec analysis are out of scope.

## Design Decisions

1. **Approach B** — wrap at sipmaid boundary, no diago fork
2. **Observer at RTPSession packet boundary** — not io.Reader/Writer level
3. **One canonical inbound RTP path** — recording migrates off raw MediaSession reads
4. **RTCP via existing hooks** — OnReadRTCP/OnWriteRTCP, not parallel socket reads
5. **TLS via VerifyConnection** — captures state on both client/server paths
6. **Collector is fact-only** — PASS/FAIL lives in evaluation layer, not collector
7. **Cross-leg checks fail hard** — unimplemented cross-leg checks (e.g., `rtcp_passthrough`) return hard failure, never soft-skip or placeholder pass
8. **Current media scope is G.711/PT13** — energy analysis assumes G.711 ulaw; comfort noise detection uses PT 13. Extension points exist for broader codec support without changing the lifecycle model.

## Section 1: Recording Path Unification

### Problem

`startRecordRTP` in `pkg/endpoint/media.go` reads from `MediaSession.ReadRTPRawDeadline` — raw UDP, bypassing `RTPSession`/`RTPPacketReader`. This creates two divergent inbound RTP paths: one for recording, one for playback. The collector must observe all inbound packets, so these paths must converge.

### Change

Migrate recording to consume parsed `*rtp.Packet` from the `RTPSession` read path (via `RTPPacketReader` or equivalent). After this change:

```
UDP -> MediaSession -> RTPSession.ReadRTP -> ObservingRTPSession -> RTPPacketReader
                                                    |
                                              collector.OnRTPRead()
                                                    |
                                              [recording consumes same packets]
```

Recording becomes a consumer of the observed packet stream, writing PCM to WAV from decoded payload — same source as before, but routed through the session-level reader instead of raw socket reads.

## Section 2: RTP/RTCP Observer Layer

### Observer Interface

New file: `pkg/endpoint/rtp_observer.go`

```go
type RTPObserver interface {
    OnRTPRead(pkt *rtp.Packet, stats media.RTPReadStats, ts time.Time)
    OnRTPWrite(pkt *rtp.Packet, stats media.RTPWriteStats, ts time.Time)
    OnRTCPRead(pkt rtcp.Packet, stats media.RTPReadStats)
    OnRTCPWrite(pkt rtcp.Packet, stats media.RTPWriteStats)
}
```

### ObservingRTPSession

Wraps `*media.RTPSession`, satisfying both `media.RTPReader` (`ReadRTP(buf []byte, pkt *rtp.Packet) (int, error)`) and `media.RTPWriter` (`WriteRTP(pkt *rtp.Packet) error`).

```go
type ObservingRTPSession struct {
    inner    *media.RTPSession
    observer RTPObserver
}

func (s *ObservingRTPSession) ReadRTP(buf []byte, pkt *rtp.Packet) (int, error) {
    n, err := s.inner.ReadRTP(buf, pkt)
    if err == nil && n > 0 && s.observer != nil {
        cp := *pkt
        if pkt.Payload != nil {
            cp.Payload = append([]byte(nil), pkt.Payload...)
        }
        s.observer.OnRTPRead(&cp, s.inner.ReadStats(), time.Now())
    }
    return n, err
}

func (s *ObservingRTPSession) WriteRTP(pkt *rtp.Packet) error {
    err := s.inner.WriteRTP(pkt)
    if err == nil && s.observer != nil {
        cp := *pkt
        if pkt.Payload != nil {
            cp.Payload = append([]byte(nil), pkt.Payload...)
        }
        s.observer.OnRTPWrite(&cp, s.inner.WriteStats(), time.Now())
    }
    return err
}
```

Deep-copies payload before callback since underlying buffers are reused.

### RTCP Hooks

Reuse diago's existing callback mechanism. Register only when observer is non-nil (zero-cost fast path when no media assertions exist):

```go
if d.observer != nil {
    d.rtpSess.OnReadRTCP(func(pkt rtcp.Packet, stats media.RTPReadStats) {
        d.observer.OnRTCPRead(pkt, stats)
    })
    d.rtpSess.OnWriteRTCP(func(pkt rtcp.Packet, stats media.RTPWriteStats) {
        d.observer.OnRTCPWrite(pkt, stats)
    })
}
```

### initRTP Integration

```go
d.rtpSess = media.NewRTPSession(d.mediaSess)
codec := media.CodecAudioFromSession(d.mediaSess)

if d.observer != nil {
    obs := &ObservingRTPSession{inner: d.rtpSess, observer: d.observer}
    d.rtpReader = media.NewRTPPacketReader(obs, codec)
    d.rtpWriter = media.NewRTPPacketWriter(obs, codec)
    // register RTCP hooks
} else {
    d.rtpReader = media.NewRTPPacketReaderSession(d.rtpSess)
    d.rtpWriter = media.NewRTPPacketWriterSession(d.rtpSess)
}

_ = d.rtpSess.MonitorBackground()
```

## Section 3: Media Collector

New package: `pkg/media/`

### Collector Shape

One collector instance per participant per media step. Implements `RTPObserver`. Accumulates packet/media facts during one media phase. Does not make PASS/FAIL decisions.

```go
type Collector struct {
    participant string
    mu          sync.Mutex

    startTime time.Time
    endTime   time.Time

    ssrcRecv map[uint32]bool
    ssrcSent map[uint32]bool

    packetsRecv int
    packetsSent int

    rtcpRecv int
    rtcpSent int

    sumSquaresRecv  float64
    sumSquaresSent  float64
    sampleCountRecv int
    sampleCountSent int

    cnDetected bool
    clipping   bool

    first200msPeak int16
}
```

### Public API

```go
func New(participant string) *Collector
func (c *Collector) Start()
func (c *Collector) Stop()
func (c *Collector) Stats() Stats
```

`Start()` marks collection begin. `Stop()` marks collection end. `Stats()` returns an immutable snapshot derived from accumulated counters.

### Observer Behavior

- **OnRTPRead(pkt, stats, ts):** Record inbound SSRC in `ssrcRecv`. Increment `packetsRecv`. Decode G.711 ulaw payload to PCM16. Accumulate `sumSquaresRecv` and `sampleCountRecv`. Detect comfort noise via PT 13. Track early peak amplitude during first 200ms for clipping detection.
- **OnRTPWrite(pkt, stats, ts):** Record outbound SSRC in `ssrcSent`. Increment `packetsSent`. Decode payload, accumulate `sumSquaresSent`/`sampleCountSent`.
- **OnRTCPRead(pkt, stats):** Increment `rtcpRecv`.
- **OnRTCPWrite(pkt, stats):** Increment `rtcpSent`.

Callbacks are non-blocking and thread-safe (mutex-protected).

### Stats Snapshot

```go
type Stats struct {
    Participant string
    Duration    time.Duration

    SSRCRecv []uint32
    SSRCSent []uint32

    PacketsRecv int
    PacketsSent int

    RTCPRecv int
    RTCPSent int

    EnergyRecv float64
    EnergySent float64

    CNDetected bool
    Clipping   bool
}
```

`EnergyRecv`/`EnergySent` are RMS values computed in `Stats()` from accumulated `sumSquares`/`sampleCount`, not stored incrementally.

### Lifecycle

1. Runner creates collector(s) before media phase starts
2. Attaches collector as observer to the relevant endpoint(s) via `SetRTPObserver()`
3. Runs play/record/wait phase
4. Stops collectors after media phase ends
5. Detaches observers (`SetRTPObserver(nil)`)
6. Evaluates `@assert.media` checks against resulting Stats

### Check Evaluation

Evaluation is external to the collector. Two layers:

**Participant-local checks** (evaluated from one Stats snapshot):

| Check | Pass condition |
|-------|---------------|
| `ssrc_stable` | Exactly one inbound SSRC observed |
| `ssrc_nonzero` | All observed SSRCs are non-zero |
| `bidirectional` | Both packet count and RMS energy exceed minimum floor in both directions |
| `no_clipping` | Clipping flag is false |
| `rtcp_present` | `RTCPRecv > 0` |
| `rtcp_generated` | `RTCPSent > 0` |
| `cn_present` | `CNDetected == true` |

**Cross-leg checks** (runner-level, comparing stats across participants):

| Check | Status |
|-------|--------|
| `rtcp_passthrough` | Requires cross-leg comparison. Not implemented in this task. Returns hard failure: "check requires cross-leg comparison (not yet implemented)" |

Cross-leg checks are architecturally distinct from participant-local checks. They are evaluated at runner level by comparing Stats from multiple collectors. They are never dispatched to a single collector's evaluation function.

### Scope Constraints

- Comfort noise detection: PT 13 only
- Audio energy analysis: assumes G.711 ulaw codec path
- Clipping detection: peak amplitude in first 200ms window
- Extension for broader codec support (Opus, G.722, etc.) can be added later by making the decode step codec-aware without changing the collector lifecycle or Stats contract

## Section 4: TLS Assertions

### Capture Mechanism

Set `VerifyConnection` on the endpoint's `tls.Config` before starting. Captures `tls.ConnectionState` on both client-initiated (UAC) and server-accepted (UAS) handshakes:

```go
tlsCfg.VerifyConnection = func(state tls.ConnectionState) error {
    cp := state
    d.mu.Lock()
    d.lastTLSState = &cp
    d.mu.Unlock()
    return nil  // no verification behavior changed
}
```

If a `VerifyConnection` callback already exists, chain it — don't overwrite.

For current point-to-point test topologies, one `*tls.ConnectionState` per endpoint covers both sent/received directions (same TLS connection carries all messages).

### Endpoint Interface

```go
type TransportContext struct {
    TLS *tls.ConnectionState
}

// Added to Endpoint interface:
LastReceivedTransport() TransportContext
LastSentTransport() TransportContext
```

Both return the same state today (point-to-point). The directional split prepares for multi-connection scenarios.

### Assertion Evaluation

New file: `pkg/assert/tls.go`

```go
func EvaluateTLS(rule types.AssertRule, state *tls.ConnectionState) Result
```

**Supported subjects and operator contracts:**

| Subject | Operators | Semantics |
|---------|-----------|-----------|
| `version` | `>=`, `=` | TLS version comparison (e.g., `>=1.2`, `1.3`) |
| `cipher` | `equals`, `contains` | Cipher suite name matching |
| `sni` | `equals`, `contains`, `matches` | SNI observed on this TLS session |

**SNI semantics:** On server side, `ServerName` reflects the client's SNI extension. On client side, it reflects the configured/negotiated server name. `@assert.tls.sni` means "SNI seen for this TLS session" — not a broader DNS or routing assertion.

**No peer-cert assertions** in this scope. Can be added later with explicit semantics.

### Validator Coverage

The validator checks that `@assert.tls.*` rules use supported subjects and operators. Unsupported combinations fail pre-run, not at assertion evaluation time.

### Runner Dispatch

```go
case types.AssertTLS:
    tc := r.getTransportContext(step)
    ar = assertpkg.EvaluateTLS(rule, tc.TLS)
```

`r.getTransportContext(step)` follows the same sent-vs-received selection logic as header/body assertions:
- DUT -> controlled (inbound): `ep.LastReceivedTransport()`
- Controlled -> DUT (outbound): `ep.LastSentTransport()`

## Section 5: Runner Integration

### Media Collector Lifecycle

```go
// Before media step execution:
collectors := map[string]*media.Collector{}
for _, participant := range mediaParticipants(step) {
    c := media.New(participant)
    r.endpoints[participant].SetRTPObserver(c)
    c.Start()
    collectors[participant] = c
}

// Execute media step (play/record/wait)
r.executeMediaStep(ctx, step)

// After media step:
for name, c := range collectors {
    c.Stop()
    r.endpoints[name].SetRTPObserver(nil)
}

// Evaluate checks:
for _, ma := range step.Media.Assertions {
    stats := collectors[ma.Participant].Stats()
    for _, check := range ma.Checks {
        if isCrossLegCheck(check) {
            // hard failure
            ar := assertpkg.Result{Passed: false, Error: "check requires cross-leg comparison (not yet implemented)"}
            // append to results
        } else {
            ar := media.EvaluateCheck(check, stats)
            // append to results
        }
    }
}
```

### New Endpoint Interface Method

```go
SetRTPObserver(obs RTPObserver)  // nil to detach
```

When nil, no observer overhead. The Diago endpoint stores the observer and passes it to `ObservingRTPSession` on next `initRTP()` call. If RTP is already initialized when observer is set, re-wrap the session.

### Cross-Leg Check Classification

```go
func isCrossLegCheck(check string) bool {
    return check == "rtcp_passthrough"
}
```

This is the only cross-leg check in the current spec. Additional relational checks added later follow the same classification pattern.

### TLS Dispatch

Uses `r.getTransportContext(step)` which selects direction based on step type — same logic as existing header/body assertion context selection.

## File Summary

| File | Action | Purpose |
|------|--------|---------|
| `pkg/endpoint/rtp_observer.go` | Create | RTPObserver interface, ObservingRTPSession wrapper |
| `pkg/endpoint/media.go` | Modify | Migrate recording to RTPSession read path |
| `pkg/endpoint/diago.go` | Modify | initRTP observer wiring, SetRTPObserver, TLS capture |
| `pkg/endpoint/endpoint.go` | Modify | Add SetRTPObserver, TransportContext, LastReceived/SentTransport |
| `pkg/media/collector.go` | Create | Collector struct, Start/Stop/Stats, observer implementation |
| `pkg/media/evaluate.go` | Create | EvaluateCheck for participant-local checks |
| `pkg/media/stats.go` | Create | Stats type definition |
| `pkg/assert/tls.go` | Create | EvaluateTLS with version/cipher/sni subjects |
| `pkg/runner/runner.go` | Modify | Collector lifecycle, TLS dispatch, cross-leg classification |
| `pkg/validate/validate.go` | Modify | TLS operator validation |
