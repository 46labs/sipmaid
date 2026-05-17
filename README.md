# sipmaid

SIP/RTP test framework where tests are Mermaid sequence diagrams. Pure Go, powered by [sipgo](https://github.com/emiago/sipgo) and [diago](https://github.com/emiago/diago).

## How it works

Define a test as a Mermaid sequence diagram in a `.md` file. Each arrow is a SIP message. Annotations add assertions, media analysis, and benchmark configuration.

```mermaid
sequenceDiagram
  %% @name cert-11340
  %% @timeout 30s
  %% @participant.UAC bind=0.0.0.0:5060 transport=tls
  %% @participant.DUT type=passthrough target=10.0.0.1:5061 transport=tls
  %% @participant.UAS bind=0.0.0.0:5062 transport=tls

  participant UAC
  participant DUT
  participant UAS

  %% @assert.tls.version range >=1.2
  UAC->>DUT: INVITE
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 3s
  %% @assert.media both bidirectional ssrc_stable
  Note over UAC,UAS: RTP Media

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```

## Install

```bash
go build ./cmd/sipmaid
```

## Usage

```bash
# Validate test definitions (parse + validation, no execution)
sipmaid validate tests/*.md

# Run a functional test (real SIP + RTP)
sipmaid run tests/media-call.md

# Run all tests in a directory
sipmaid run tests/

# Filter by tags
sipmaid run --tags smoke tests/
```

## Features

### Multi-dialog support

Test call transfers, conference scenarios, and any multi-leg flow with `@dialog`:

```
%% @dialog original
UAC->>DUT: INVITE
...
%% @dialog transfer
UAC->>DUT: REFER
```

### Assertion framework

Assert on SIP headers, SDP attributes, TLS transport, and media streams:

```
%% @assert.header Contact contains example.com
%% @assert.sdp.crypto AES_CM_128_HMAC_SHA1_80
%% @assert.tls.version range >=1.2
%% @assert.media UAC bidirectional ssrc_stable rtcp_present
```

### Media collectors

Per-participant RTP/RTCP observation during media phases:
- SSRC stability, packet counts, bidirectional audio energy
- RTCP presence/generation detection
- Comfort noise (PT 13), clipping detection
- Audio playback, recording, and cross-correlation comparison

### Benchmark mode

High-throughput parallel load testing with CPS rate control:

```
%% @cps 500
%% @concurrency 200
%% @duration 5m
%% @ramp 10-500 over 30s
%% @from random +1NXXNXXXXXX
%% @to file numbers/destinations.csv
%% @pass.threshold 95%
```

Produces markdown reports with latency percentiles, failure categories, and media sampling results.

### TLS assertions

Verify TLS version, cipher suite, and SNI on both client and server paths:

```
%% @assert.tls.version range >=1.2
%% @assert.tls.cipher contains AES_256
%% @assert.tls.sni equals sbc.example.com
```

## Test syntax

### Test-level annotations

| Keyword | Example | Description |
|---------|---------|-------------|
| `@name` | `basic-call` | Test identifier |
| `@description` | `A basic call` | Human-readable description |
| `@tags` | `smoke, media` | Comma-separated, for `--tags` filtering |
| `@timeout` | `30s` | Overall test deadline |
| `@participant.<name>` | `bind=0.0.0.0:5060 transport=tls` | Endpoint config |
| `@media.codec` | `PCMU` | Default codec |
| `@setup.run` | `provisioning.CreateTrunk` | Go setup hook |
| `@teardown.run` | `provisioning.DeleteTrunk` | Go teardown hook |

### Per-step annotations

| Keyword | Example | Description |
|---------|---------|-------------|
| `@dialog` | `original` | Switch dialog context |
| `@timeout` | `5s` | Max wait for this step |
| `@header` | `From: <sip:alice@example.com>` | SIP header to set |
| `@assert.header` | `Contact contains example.com` | Assert on received header |
| `@assert.sdp.*` | `crypto AES_CM_128_HMAC_SHA1_80` | Assert on SDP attribute |
| `@assert.tls.*` | `version range >=1.2` | Assert on TLS state |
| `@assert.body` | `contains SIP/2.0 200 OK` | Assert on message body |
| `@media` | `sendrecv 3s` | RTP direction and duration |
| `@media.play` | `audio/reference.wav` | WAV file to play |
| `@media.verify` | `both` | Verify audio: `uac`, `uas`, `both` |
| `@assert.media` | `UAC bidirectional ssrc_stable` | Media stream checks |

### Media checks

| Check | Pass condition |
|-------|---------------|
| `ssrc_stable` | Single inbound SSRC observed |
| `ssrc_nonzero` | All SSRCs are non-zero |
| `bidirectional` | Audio energy in both directions |
| `no_clipping` | No energy spike at call start |
| `rtcp_present` | RTCP packets received |
| `rtcp_generated` | RTCP packets sent |
| `cn_present` | Comfort noise (PT 13) detected |

### DUT (device under test)

```
%% @participant.DUT type=passthrough target=10.0.0.1:5060
```

The DUT sits between controlled endpoints. Sipmaid sends to it and expects forwarding. Setup/teardown hooks provision the DUT via Go code.

## Architecture

```
cmd/sipmaid/       CLI (validate, run)
pkg/parser/        Mermaid → test definition AST
pkg/types/         Core types (Step, AssertRule, BenchmarkConfig)
pkg/validate/      Pre-run validation
pkg/runner/        Functional + benchmark execution engines
pkg/endpoint/      SIP endpoint abstraction (sipgo/diago)
pkg/media/         RTP/RTCP media collectors
pkg/assert/        Assertion evaluation (header, SDP, TLS, body)
pkg/dialog/        Multi-dialog state machine
pkg/generate/      Number generation (patterns, file pools)
pkg/report/        Markdown report rendering
pkg/audio/         PCM audio comparison
pkg/variables/     {variable} resolution
pkg/setup/         Setup/teardown interface
```
