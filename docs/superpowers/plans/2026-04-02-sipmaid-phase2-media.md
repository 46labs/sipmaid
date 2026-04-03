# Sipmaid Phase 2: SDP & Media Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add SDP negotiation to SIP signaling and RTP media playback/recording so that sipmaid tests generate real media traffic visible in sngrep and verifiable with audio comparison.

**Architecture:** The Diago endpoint creates a `MediaSession` (from `emiago/media`) during Start. When sending INVITE or 200 OK, it includes the local SDP in the body. When receiving INVITE or 200 OK, it parses the remote SDP to set up RTP addressing. After the call is established (ACK sent/received), RTP flows via `RTPPacketWriter` (send) and `RTPPacketReader` (receive). WAV playback encodes PCM16→ulaw via `diago/audio`. Recording decodes ulaw→PCM16 and writes WAV.

**Tech Stack:** emiago/media (MediaSession, RTPSession, SDP), emiago/diago/audio (G.711 codec, WAV I/O, PCM encoder/decoder), go-audio/wav (for comparison)

**Spec:** `docs/superpowers/specs/2026-04-02-sipmaid-design.md` — Phase 2 scope

---

### Task 1: MediaSession Lifecycle in Diago Endpoint

**Files:**
- Modify: `pkg/endpoint/diago.go`
- Modify: `pkg/endpoint/diago_integration_test.go`

The Diago endpoint needs a MediaSession created at Start time, with SDP included in INVITE and 200 OK bodies, and remote SDP parsed from received messages.

- [ ] **Step 1: Add media fields to Diago struct**

Add to `pkg/endpoint/diago.go`, in the `Diago` struct:
```go
	// Media fields
	mediaSess   *media.MediaSession
	rtpSess     *media.RTPSession
	rtpReader   *media.RTPPacketReader
	rtpWriter   *media.RTPPacketWriter
```

Add imports:
```go
	"github.com/emiago/media"
```

- [ ] **Step 2: Create MediaSession in Start()**

In the `Start` method, after creating the server and before setting up handlers, create the media session:

```go
	// Create MediaSession for RTP — allocates UDP socket for RTP/RTCP.
	d.mediaSess, err = media.NewMediaSession(&net.UDPAddr{
		IP:   net.ParseIP(host),
		Port: 0, // OS allocates RTP port
	})
	if err != nil {
		return fmt.Errorf("diago %q: create media session: %w", d.name, err)
	}
```

- [ ] **Step 3: Include SDP in outgoing INVITE**

In `sendRequest`, when the method is INVITE, set the body to the local SDP:

```go
	// For INVITE, include SDP offer in the body.
	if method == sip.INVITE && d.mediaSess != nil {
		sdpBody := d.mediaSess.LocalSDP()
		req.SetBody(sdpBody)
		req.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
		cl := sip.ContentLengthHeader(len(sdpBody))
		// Remove existing Content-Length and set new one
		req.RemoveHeader("Content-Length")
		req.AppendHeader(&cl)
	}
```

- [ ] **Step 4: Parse SDP from received INVITE**

In the `matchMsg` method (or in the INVITE handler), when we receive an INVITE with an SDP body, parse it:

```go
	// After matching an incoming INVITE, parse the remote SDP.
	if msg.request != nil && msg.request.Method == sip.INVITE {
		if body := msg.request.Body(); len(body) > 0 && d.mediaSess != nil {
			if err := d.mediaSess.RemoteSDP(body); err != nil {
				// Log but don't fail — SDP parsing errors shouldn't block the signaling test
			}
		}
	}
```

- [ ] **Step 5: Include SDP in outgoing 200 OK to INVITE**

In `sendResponse`, when responding to an INVITE with 200 OK, include SDP:

```go
	// For 200 OK to INVITE, include SDP answer.
	if step.StatusCode == 200 && txKey == "INVITE" && d.mediaSess != nil {
		sdpBody := d.mediaSess.LocalSDP()
		res.SetBody(sdpBody)
		res.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	}
```

- [ ] **Step 6: Parse SDP from received 200 OK**

In `matchMsg`, when we receive a response with SDP, parse it:

```go
	if msg.response != nil && msg.response.StatusCode == 200 {
		if body := msg.response.Body(); len(body) > 0 && d.mediaSess != nil {
			if err := d.mediaSess.RemoteSDP(body); err != nil {
				// Log but don't fail
			}
		}
	}
```

- [ ] **Step 7: Create RTPSession and reader/writer after SDP exchange**

Add a method to initialize RTP after SDP is negotiated (called after ACK):

```go
func (d *Diago) initRTP() {
	if d.mediaSess == nil || d.mediaSess.Raddr == nil {
		return
	}
	d.rtpSess = media.NewRTPSession(d.mediaSess)
	d.rtpReader = media.NewRTPPacketReaderSession(d.rtpSess)
	d.rtpWriter = media.NewRTPPacketWriterSession(d.rtpSess)
	d.rtpSess.MonitorBackground()
}
```

Call `initRTP()` after sending or receiving ACK. In the INVITE handler, after the 200 OK is sent and ACK is expected, or in `matchMsg` when ACK is received. Also call it in `sendRequest` after sending ACK.

- [ ] **Step 8: Close media session in Stop()**

In the `Stop` method:
```go
	if d.rtpSess != nil {
		d.rtpSess.Close()
	}
	if d.mediaSess != nil {
		d.mediaSess.Close()
	}
```

- [ ] **Step 9: Update integration test to verify SDP exchange**

Add a new integration test `TestDiagoSDPExchange` that:
1. Creates UAC and UAS diago endpoints
2. UAC sends INVITE — verify it has SDP body
3. UAS receives INVITE — verify SDP is parsed (Raddr populated)
4. UAS sends 200 OK with SDP
5. UAC receives 200 OK — verify SDP is parsed
6. UAC sends ACK
7. Verify both endpoints have valid RTP sessions (mediaSess.Raddr != nil)
8. Clean BYE/200 teardown

```go
func TestDiagoSDPExchange(t *testing.T) {
	// ... same setup as TestDiagoUACInviteUAS but verify:
	// - After INVITE: UAS.mediaSess.Raddr is set
	// - After 200 OK: UAC.mediaSess.Raddr is set
	// - After ACK: both rtpSess are initialized
}
```

- [ ] **Step 10: Run integration tests**

```bash
go test ./pkg/endpoint/ -v -tags integration -timeout 20s
```

Expected: Both old and new integration tests pass. sngrep should now show SDP in INVITE and 200 OK.

- [ ] **Step 11: Commit**

```bash
git add pkg/endpoint/
git commit -m "feat: SDP negotiation in INVITE/200 OK with MediaSession lifecycle"
```

---

### Task 2: RTP Audio Playback

**Files:**
- Modify: `pkg/endpoint/diago.go`
- Create: `pkg/endpoint/media.go` (media helper functions)
- Create: `audio/reference.wav` (test audio file)
- Create: `pkg/endpoint/media_integration_test.go`

- [ ] **Step 1: Generate a reference WAV file for testing**

Create a simple 1-second 8kHz mono 16-bit PCM WAV file with a sine tone:

```bash
# Generate 1 second 440Hz sine wave, 8kHz sample rate, mono, 16-bit PCM
ffmpeg -f lavfi -i "sine=frequency=440:duration=1:sample_rate=8000" -ac 1 -acodec pcm_s16le audio/reference.wav
```

If ffmpeg isn't available, write a Go test helper that generates a WAV with a simple tone pattern.

- [ ] **Step 2: Create media helper file**

Create `pkg/endpoint/media.go` with playback and recording functions:

```go
package endpoint

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/emiago/diago/audio"
	"github.com/emiago/media"
)

// playWAVToRTP reads a WAV file, encodes to G.711 ulaw, and sends via RTP.
// It paces output at the codec's sample duration (20ms frames).
func playWAVToRTP(ctx context.Context, wavPath string, writer *media.RTPPacketWriter) error {
	f, err := os.Open(wavPath)
	if err != nil {
		return fmt.Errorf("open wav: %w", err)
	}
	defer f.Close()

	wavReader := audio.NewWavReader(f)
	if err := wavReader.ReadHeaders(); err != nil {
		return fmt.Errorf("read wav headers: %w", err)
	}

	// Create PCM encoder that converts PCM16 → ulaw and writes to RTP
	encoder := &audio.PCMEncoderWriter{}
	if err := encoder.Init(media.CodecAudioUlaw, writer); err != nil {
		return fmt.Errorf("init encoder: %w", err)
	}

	// Read and send in 20ms frames
	frameSize := 320 // 20ms at 8kHz, 16-bit mono = 160 samples * 2 bytes
	buf := make([]byte, frameSize)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			n, err := wavReader.Read(buf)
			if err == io.EOF {
				return nil // Done playing
			}
			if err != nil {
				return fmt.Errorf("read wav: %w", err)
			}
			if _, err := encoder.Write(buf[:n]); err != nil {
				return fmt.Errorf("encode/send: %w", err)
			}
		}
	}
}

// recordRTPToWAV reads RTP packets, decodes from G.711 ulaw to PCM16,
// and writes to a WAV file. Runs until context is cancelled.
func recordRTPToWAV(ctx context.Context, wavPath string, reader *media.RTPPacketReader) (string, error) {
	f, err := os.Create(wavPath)
	if err != nil {
		return "", fmt.Errorf("create wav: %w", err)
	}

	// Use a pipe approach: decode RTP → PCM16 → WAV
	// We don't know total size upfront, so we'll buffer and write at the end.
	var pcmBuf []byte
	decodeBuf := make([]byte, 320) // decoded PCM16 frame
	readBuf := make([]byte, 1500)  // RTP packet buffer

	for {
		select {
		case <-ctx.Done():
			goto done
		default:
		}

		// Non-blocking read with short deadline
		n, err := reader.Read(readBuf)
		if err != nil {
			if ctx.Err() != nil {
				goto done
			}
			continue
		}

		// Decode ulaw → PCM16
		dn, err := audio.DecodeUlawTo(decodeBuf, readBuf[:n])
		if err != nil {
			continue
		}
		pcmBuf = append(pcmBuf, decodeBuf[:dn]...)
	}

done:
	// Write WAV file
	wavWriter := audio.NewWavWriter(f, len(pcmBuf))
	wavWriter.SampleRate = 8000
	wavWriter.BitDepth = 16
	wavWriter.NumChannels = 1
	wavWriter.AudioFormat = 1 // PCM

	if _, err := wavWriter.Write(pcmBuf); err != nil {
		f.Close()
		return "", fmt.Errorf("write wav: %w", err)
	}
	f.Close()
	return wavPath, nil
}
```

Note: The exact API signatures for `audio.NewWavReader`, `audio.NewWavWriter`, `audio.DecodeUlawTo`, `audio.PCMEncoderWriter` need to be verified against the actual installed library version. The implementer should check the actual types and adjust accordingly.

- [ ] **Step 3: Implement PlayAudio on Diago endpoint**

Replace the stub in `diago.go`:

```go
func (d *Diago) PlayAudio(ctx context.Context, file string) error {
	if d.rtpWriter == nil {
		return fmt.Errorf("diago %q: RTP not initialized (call not established?)", d.name)
	}
	return playWAVToRTP(ctx, file, d.rtpWriter)
}
```

- [ ] **Step 4: Implement RecordAudio on Diago endpoint**

Add recording state to the struct and implement:

```go
	// In Diago struct, add:
	recordCancel context.CancelFunc
	recordFile   string

func (d *Diago) RecordAudio(ctx context.Context, file string) error {
	if d.rtpReader == nil {
		return fmt.Errorf("diago %q: RTP not initialized (call not established?)", d.name)
	}
	recordCtx, cancel := context.WithCancel(ctx)
	d.recordCancel = cancel
	d.recordFile = file

	go func() {
		recordRTPToWAV(recordCtx, file, d.rtpReader)
	}()
	return nil
}

func (d *Diago) StopRecording() (string, error) {
	if d.recordCancel != nil {
		d.recordCancel()
		d.recordCancel = nil
	}
	return d.recordFile, nil
}
```

- [ ] **Step 5: Write integration test for media playback**

Create `pkg/endpoint/media_integration_test.go`:

```go
//go:build integration

package endpoint

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/sipmaid/sipmaid/pkg/types"
)

func TestDiagoMediaPlayback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Check reference audio exists
	if _, err := os.Stat("../../audio/reference.wav"); os.IsNotExist(err) {
		t.Skip("audio/reference.wav not found — generate with ffmpeg or skip media test")
	}

	// Start UAC and UAS
	uac := NewDiago("UAC")
	uas := NewDiago("UAS")
	// ... setup endpoints on 15090/15092 ...
	// ... run full INVITE/200/ACK flow with SDP ...

	// After call established, play audio from UAC, record on UAS
	err := uas.RecordAudio(ctx, "/tmp/sipmaid-test-recording.wav")
	if err != nil {
		t.Fatalf("start recording: %v", err)
	}

	err = uac.PlayAudio(ctx, "../../audio/reference.wav")
	if err != nil {
		t.Fatalf("play audio: %v", err)
	}

	// Small delay for last packets to arrive
	time.Sleep(200 * time.Millisecond)

	recordedFile, err := uas.StopRecording()
	if err != nil {
		t.Fatalf("stop recording: %v", err)
	}

	// Verify recording exists and has content
	info, err := os.Stat(recordedFile)
	if err != nil {
		t.Fatalf("recording file not found: %v", err)
	}
	if info.Size() < 1000 {
		t.Errorf("recording too small: %d bytes (expected audio data)", info.Size())
	}

	t.Logf("Recorded %d bytes to %s", info.Size(), recordedFile)

	// Cleanup
	os.Remove(recordedFile)

	// BYE/200 teardown
	// ...
}
```

- [ ] **Step 6: Run tests**

```bash
go test ./pkg/endpoint/ -v -tags integration -timeout 20s
```

- [ ] **Step 7: Commit**

```bash
git add pkg/endpoint/ audio/
git commit -m "feat: RTP audio playback and recording via G.711 ulaw"
```

---

### Task 3: Runner Media Step Execution

**Files:**
- Modify: `pkg/runner/runner.go`
- Modify: `pkg/runner/runner_test.go`

The runner's `executeMedia` currently just sleeps. Update it to trigger playback and recording on the appropriate endpoints.

- [ ] **Step 1: Write test for media step execution**

Add to `pkg/runner/runner_test.go`:

```go
func TestRunnerMediaStep(t *testing.T) {
	td := &types.TestDefinition{
		Name:    "media-test",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{
				Direction: types.MediaDirectionSendRecv,
				Duration:  100 * time.Millisecond,
				PlayFile:  "audio/test.wav",
				Verify:    types.MediaVerifyBoth,
			}},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	r := New(td, map[string]endpoint.Endpoint{
		"UAC": uac,
		"UAS": uas,
	})

	result := r.Run(context.Background())

	// Mock endpoints always succeed for PlayAudio/RecordAudio
	if !result.Passed {
		t.Errorf("expected media step to pass with mock endpoints")
	}
}
```

- [ ] **Step 2: Implement executeMedia properly**

Replace the placeholder in `pkg/runner/runner.go`:

```go
func (r *Runner) executeMedia(ctx context.Context, step types.Step, start time.Time) StepResult {
	label := stepLabel(step)
	sr := StepResult{
		Index:    step.Index,
		Expected: label,
	}

	if step.Media == nil {
		sr.Passed = true
		sr.Duration = time.Since(start)
		return sr
	}

	mc := step.Media

	// Determine which endpoints to play/record on based on direction and From/To
	var playEP, recordEP endpoint.Endpoint
	if mc.PlayFile != "" {
		if ep, ok := r.endpoints[step.From]; ok {
			playEP = ep
		}
	}
	if mc.Verify != types.MediaVerifyNone {
		switch mc.Verify {
		case types.MediaVerifyBoth:
			// Record on the receiver (the side opposite the player)
			if ep, ok := r.endpoints[step.To]; ok {
				recordEP = ep
			}
		case types.MediaVerifyUAC:
			if ep, ok := r.endpoints["UAC"]; ok {
				recordEP = ep
			}
		case types.MediaVerifyUAS:
			if ep, ok := r.endpoints["UAS"]; ok {
				recordEP = ep
			}
		}
	}

	// Start recording
	if recordEP != nil {
		recordFile := fmt.Sprintf("/tmp/sipmaid-recording-%d.wav", step.Index)
		if err := recordEP.RecordAudio(ctx, recordFile); err != nil {
			sr.Error = fmt.Errorf("start recording: %w", err)
			sr.Duration = time.Since(start)
			return sr
		}
	}

	// Start playback (blocking — runs for duration of audio file)
	if playEP != nil && mc.PlayFile != "" {
		mediaCtx := ctx
		if mc.Duration > 0 {
			var cancel context.CancelFunc
			mediaCtx, cancel = context.WithTimeout(ctx, mc.Duration)
			defer cancel()
		}
		if err := playEP.PlayAudio(mediaCtx, mc.PlayFile); err != nil && ctx.Err() == nil {
			sr.Error = fmt.Errorf("playback: %w", err)
			sr.Duration = time.Since(start)
			return sr
		}
	} else if mc.Duration > 0 {
		// No playback file, just wait for duration (recording only)
		select {
		case <-time.After(mc.Duration):
		case <-ctx.Done():
		}
	}

	// Stop recording
	if recordEP != nil {
		if _, err := recordEP.StopRecording(); err != nil {
			sr.Error = fmt.Errorf("stop recording: %w", err)
			sr.Duration = time.Since(start)
			return sr
		}
	}

	sr.Passed = true
	sr.Actual = label
	sr.Duration = time.Since(start)
	return sr
}
```

- [ ] **Step 3: Run tests**

```bash
go test ./pkg/runner/ -v
```

- [ ] **Step 4: Commit**

```bash
git add pkg/runner/
git commit -m "feat: runner executes media steps with playback and recording"
```

---

### Task 4: Basic Audio Comparison

**Files:**
- Create: `pkg/audio/compare.go`
- Create: `pkg/audio/compare_test.go`

Basic PCM cross-correlation: compare a reference WAV to a recorded WAV and return a similarity score (0.0–1.0).

- [ ] **Step 1: Write test for audio comparison**

Create `pkg/audio/compare_test.go`:

```go
package audio

import (
	"testing"
)

func TestCompareIdentical(t *testing.T) {
	// Two identical PCM16 buffers should score 1.0
	samples := make([]int16, 8000) // 1 second at 8kHz
	for i := range samples {
		samples[i] = int16(10000 * sin(2*pi*440*float64(i)/8000))
	}
	a := samplesToBytes(samples)
	b := samplesToBytes(samples)

	score, err := ComparePCM(a, b, 8000)
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if score < 0.99 {
		t.Errorf("identical signals should score ~1.0, got %f", score)
	}
}

func TestCompareDifferent(t *testing.T) {
	// A sine wave vs silence should score low
	sine := make([]int16, 8000)
	for i := range sine {
		sine[i] = int16(10000 * sin(2*pi*440*float64(i)/8000))
	}
	silence := make([]int16, 8000)

	score, err := ComparePCM(samplesToBytes(sine), samplesToBytes(silence), 8000)
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if score > 0.1 {
		t.Errorf("sine vs silence should score low, got %f", score)
	}
}

func TestCompareDifferentLengths(t *testing.T) {
	// Shorter recording compared to longer reference — compare the overlap
	a := make([]int16, 8000)
	b := make([]int16, 4000)
	for i := range a {
		a[i] = int16(10000 * sin(2*pi*440*float64(i)/8000))
	}
	for i := range b {
		b[i] = int16(10000 * sin(2*pi*440*float64(i)/8000))
	}

	score, err := ComparePCM(samplesToBytes(a), samplesToBytes(b), 8000)
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	// First half is identical, so should be high
	if score < 0.8 {
		t.Errorf("overlapping portion is identical, expected high score, got %f", score)
	}
}
```

- [ ] **Step 2: Implement audio comparison**

Create `pkg/audio/compare.go`:

```go
package audio

import (
	"encoding/binary"
	"fmt"
	"math"
)

// ComparePCM computes a normalized cross-correlation score between two PCM16
// audio buffers. Returns a value between 0.0 (completely different) and 1.0
// (identical). Both buffers should be mono, 16-bit, little-endian PCM at the
// given sample rate.
func ComparePCM(reference, recorded []byte, sampleRate int) (float64, error) {
	refSamples, err := bytesToFloat64(reference)
	if err != nil {
		return 0, fmt.Errorf("decode reference: %w", err)
	}
	recSamples, err := bytesToFloat64(recorded)
	if err != nil {
		return 0, fmt.Errorf("decode recorded: %w", err)
	}

	if len(refSamples) == 0 || len(recSamples) == 0 {
		return 0, fmt.Errorf("empty audio buffer")
	}

	// Use the shorter length for comparison
	n := len(refSamples)
	if len(recSamples) < n {
		n = len(recSamples)
	}

	// Normalized cross-correlation at zero lag
	var sumRef, sumRec, sumCross float64
	for i := 0; i < n; i++ {
		sumRef += refSamples[i] * refSamples[i]
		sumRec += recSamples[i] * recSamples[i]
		sumCross += refSamples[i] * recSamples[i]
	}

	denom := math.Sqrt(sumRef * sumRec)
	if denom == 0 {
		return 0, nil // Both silence
	}

	score := sumCross / denom

	// Length penalty: if recording is significantly shorter, reduce score
	ratio := float64(len(recSamples)) / float64(len(refSamples))
	if ratio > 1 {
		ratio = 1.0 / ratio
	}
	if ratio < 0.5 {
		score *= ratio * 2 // Penalize if less than half the expected length
	}

	// Clamp to [0, 1]
	if score < 0 {
		score = 0
	}
	if score > 1 {
		score = 1
	}
	return score, nil
}

// CompareWAVFiles reads two WAV files and returns a similarity score.
func CompareWAVFiles(referencePath, recordedPath string) (float64, error) {
	refData, sampleRate, err := ReadWAVPCM(referencePath)
	if err != nil {
		return 0, fmt.Errorf("read reference %q: %w", referencePath, err)
	}
	recData, _, err := ReadWAVPCM(recordedPath)
	if err != nil {
		return 0, fmt.Errorf("read recorded %q: %w", recordedPath, err)
	}
	return ComparePCM(refData, recData, sampleRate)
}

// ReadWAVPCM reads a WAV file and returns raw PCM16 bytes and the sample rate.
func ReadWAVPCM(path string) ([]byte, int, error) {
	// Implementation reads WAV headers and extracts PCM data
	// Uses go-audio/wav or manual WAV parsing
	// Returns raw PCM16 little-endian bytes
	// ...
}

func bytesToFloat64(pcm16 []byte) ([]float64, error) {
	if len(pcm16)%2 != 0 {
		return nil, fmt.Errorf("odd byte count: %d", len(pcm16))
	}
	samples := make([]float64, len(pcm16)/2)
	for i := range samples {
		sample := int16(binary.LittleEndian.Uint16(pcm16[i*2 : i*2+2]))
		samples[i] = float64(sample) / 32768.0 // Normalize to [-1, 1]
	}
	return samples, nil
}

func samplesToBytes(samples []int16) []byte {
	buf := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(s))
	}
	return buf
}
```

- [ ] **Step 3: Run tests**

```bash
go test ./pkg/audio/ -v
```

- [ ] **Step 4: Commit**

```bash
git add pkg/audio/
git commit -m "feat: basic PCM cross-correlation audio comparison"
```

---

### Task 5: End-to-End Media Test

**Files:**
- Create: `tests/media-call.md`
- Modify: `pkg/runner/runner.go` (add audio comparison to media step)

- [ ] **Step 1: Create a media test definition**

Create `tests/media-call.md`:
````
```mermaid
sequenceDiagram
  %% @name media-call
  %% @description Two-party call with RTP media
  %% @tags smoke, media
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play audio/reference.wav
  %% @media.verify both
  Note over UAC,UAS: RTP Media (2s)

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
````

- [ ] **Step 2: Add audio comparison to runner media step**

After stopping recording in `executeMedia`, if verification was requested, compare the audio:

```go
	// Audio comparison
	if recordEP != nil && mc.Verify != types.MediaVerifyNone && mc.PlayFile != "" {
		recordedFile, _ := recordEP.StopRecording()
		score, err := audio.CompareWAVFiles(mc.PlayFile, recordedFile)
		if err != nil {
			sr.Error = fmt.Errorf("audio comparison: %w", err)
			sr.Duration = time.Since(start)
			return sr
		}

		threshold := mc.Threshold
		if threshold == 0 {
			threshold = 0.7 // default
		}

		sr.AudioScore = score
		if score < threshold {
			sr.Error = fmt.Errorf("audio match %.2f below threshold %.2f", score, threshold)
			sr.Duration = time.Since(start)
			return sr
		}
	}
```

Add `AudioScore float64` to `StepResult`.

- [ ] **Step 3: Update console reporter for audio scores**

In `pkg/report/report.go`, when a step has an audio score, include it:

```go
	if sr.AudioScore > 0 {
		line += fmt.Sprintf(" [audio: %.2f]", sr.AudioScore)
	}
```

- [ ] **Step 4: Run E2E media test**

```bash
go build ./cmd/sipmaid
./sipmaid run tests/media-call.md
```

Expected output:
```
=== RUN   media-call
  ✓ Step 1: UAC -> UAS: INVITE (0ms)
  ✓ Step 2: UAS -> UAC: 200 OK (10ms)
  ✓ Step 3: UAC -> UAS: ACK (0ms)
  ✓ Step 4: RTP Media (2s) [audio: 0.95] (2005ms)
  ✓ Step 5: UAC -> UAS: BYE (0ms)
  ✓ Step 6: UAS -> UAC: 200 OK (10ms)
--- PASS  media-call (2.03s)
```

- [ ] **Step 5: Verify with sngrep**

```bash
# Terminal 1
sudo sngrep -d lo

# Terminal 2
./sipmaid run tests/media-call.md
```

sngrep should show:
- INVITE with SDP body (m=audio, codec PCMU, RTP port)
- 200 OK with SDP body
- ACK
- RTP packets flowing (visible as media stream in sngrep's flow view)
- BYE
- 200 OK

- [ ] **Step 6: Commit**

```bash
git add tests/ pkg/runner/ pkg/report/
git commit -m "feat: end-to-end media test with audio comparison and sngrep-visible RTP"
```

---

## Verification

After all tasks:

```bash
# Unit tests
go test ./... -v

# Integration tests (signaling + media)
go test ./pkg/endpoint/ -v -tags integration -timeout 30s

# CLI smoke test
./sipmaid run tests/two-party-call.md    # signaling only
./sipmaid run tests/media-call.md         # with RTP media

# Verify with sngrep
sudo sngrep -d lo &
./sipmaid run tests/media-call.md
# Check sngrep shows SDP in INVITE/200 and RTP packets flowing
```
