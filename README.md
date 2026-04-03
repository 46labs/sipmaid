# sipmaid

SIP/RTP test framework where tests are Mermaid sequence diagrams. Pure Go, powered by [sipgo](https://github.com/emiago/sipgo) and [diago](https://github.com/emiago/diago).

## How it works

Define a test as a Mermaid sequence diagram in a `.md` file. Each arrow is an assertion — if the actual SIP flow deviates, the test fails.

```mermaid
sequenceDiagram
  %% @name basic-call
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:5062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play audio/reference.wav
  %% @media.verify both
  Note over UAC,UAS: RTP Media

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```

Metadata uses `%% @keyword` comments (invisible in rendered diagrams) or `Note` blocks with `@keyword` (visible). The author controls what renders.

## Install

```bash
go build ./cmd/sipmaid
```

## Usage

```bash
# Validate test definitions (parse check, no execution)
sipmaid validate tests/*.md

# Run a test (real SIP signaling + RTP)
sipmaid run tests/media-call.md

# Run all tests in a directory
sipmaid run tests/

# Filter by tags
sipmaid run --tags smoke tests/
```

## Example output

```
=== RUN   media-call
  ✓ Step 1 : UAC -> UAS: INVITE (0s)
  ✓ Step 2 : UAS -> UAC: 200  (10ms)
  ✓ Step 3 : UAC -> UAS: ACK (0s)
  ✓ Step 4 : RTP Media (2.3s) [audio: 1.00]
  ✓ Step 5 : UAC -> UAS: BYE (0s)
  ✓ Step 6 : UAS -> UAC: 200  (11ms)
--- PASS  media-call (2.3s)
```

## Verify with sngrep

```bash
# Terminal 1
sudo sngrep -d lo

# Terminal 2
sipmaid run tests/media-call.md
```

You'll see the full SIP ladder with SDP bodies and RTP packets flowing.

## Test syntax

### Test-level config (`%% @keyword` before participants)

| Keyword | Example | Description |
|---------|---------|-------------|
| `@name` | `basic-call` | Test identifier |
| `@description` | `A basic call` | Human-readable description |
| `@tags` | `smoke, media` | Comma-separated, for `--tags` filtering |
| `@timeout` | `30s` | Overall test deadline |
| `@participant.<name>` | `bind=0.0.0.0:5060 transport=udp` | Endpoint config |
| `@media.codec` | `PCMU` | Default codec |
| `@setup.run` | `provisioning.CreateTrunk` | Go setup function |
| `@teardown.run` | `provisioning.DeleteTrunk` | Go teardown function |

### Per-step attributes (`%% @keyword` before a message arrow)

| Keyword | Example | Description |
|---------|---------|-------------|
| `@timeout` | `5s` | Max wait for this step |
| `@header` | `From: <sip:alice@example.com>` | SIP header to set/assert |
| `@media` | `sendrecv 5s` | RTP direction and duration |
| `@media.play` | `audio/reference.wav` | WAV file to play |
| `@media.verify` | `both` | Verify audio on: `uac`, `uas`, `both` |
| `@media.threshold` | `0.85` | Minimum audio match score (0.0-1.0) |

### DUT (device under test)

```
%% @participant.DUT type=passthrough target=10.0.0.1:5060
```

The DUT is not controlled by sipmaid — it sits between UAC and UAS. Sipmaid sends to the DUT and expects the DUT to forward. Setup/teardown provisions the DUT via Go code.

## Architecture

```
cmd/sipmaid/       CLI (validate, run)
pkg/parser/        Mermaid → test definition AST
pkg/runner/        Step-by-step execution engine
pkg/endpoint/      SIP endpoint abstraction (sipgo)
pkg/audio/         PCM audio comparison
pkg/types/         Core types
pkg/report/        Console reporter
pkg/variables/     {variable} resolution
pkg/setup/         Setup/teardown interface
```
