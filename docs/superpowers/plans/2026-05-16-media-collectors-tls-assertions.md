# Media Collectors and TLS Assertions Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Implement per-participant RTP/RTCP media collection and TLS transport assertion evaluation so that `@assert.media` checks and `@assert.tls.*` rules produce real PASS/FAIL results instead of "not yet implemented" stubs.

**Architecture:** Observer-based RTP/RTCP collection wrapped at the `RTPSession` boundary. Recording path unified to use the same observed session. TLS state captured via `VerifyConnection` callback on both client/server paths. Collector is fact-only; evaluation is external.

**Tech Stack:** Go 1.24+, diago v0.28.0 (`media.RTPSession`, `media.RTPReader`/`RTPWriter` interfaces), pion/rtp, pion/rtcp, diago/audio (G.711 decode), crypto/tls.

**Spec:** `docs/superpowers/specs/2026-05-16-media-collectors-tls-assertions.md`

---

## Task 1: RTP Observer Interface and ObservingRTPSession

Create the observer interface and wrapper that intercepts RTP reads/writes at the `RTPSession` boundary.

**Files:**
- Create: `pkg/endpoint/rtp_observer.go`
- Create: `pkg/endpoint/rtp_observer_test.go`

### Steps

- [ ] **Step 1: Write the test for ObservingRTPSession**

```go
// pkg/endpoint/rtp_observer_test.go
package endpoint

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeRTPSession struct {
	readPkt  *rtp.Packet
	readN    int
	writeErr error
}

func (f *fakeRTPSession) ReadRTP(buf []byte, pkt *rtp.Packet) (int, error) {
	*pkt = *f.readPkt
	return f.readN, nil
}

func (f *fakeRTPSession) WriteRTP(pkt *rtp.Packet) error {
	return f.writeErr
}

type recordingObserver struct {
	reads  []*rtp.Packet
	writes []*rtp.Packet
}

func (r *recordingObserver) OnRTPRead(pkt *rtp.Packet, ts time.Time) {
	r.reads = append(r.reads, pkt)
}

func (r *recordingObserver) OnRTPWrite(pkt *rtp.Packet, ts time.Time) {
	r.writes = append(r.writes, pkt)
}

func (r *recordingObserver) OnRTCPRead(_ interface{}) {}
func (r *recordingObserver) OnRTCPWrite(_ interface{}) {}

func TestObservingRTPSession_ReadRTP(t *testing.T) {
	payload := []byte{0x80, 0x81, 0x82, 0x83}
	inner := &fakeRTPSession{
		readPkt: &rtp.Packet{
			Header:  rtp.Header{SSRC: 12345, SequenceNumber: 1},
			Payload: payload,
		},
		readN: 20,
	}
	obs := &recordingObserver{}
	session := &ObservingRTPSession{inner: inner, observer: obs}

	buf := make([]byte, 1500)
	pkt := &rtp.Packet{}
	n, err := session.ReadRTP(buf, pkt)

	require.NoError(t, err)
	assert.Equal(t, 20, n)
	assert.Equal(t, uint32(12345), pkt.SSRC)

	// Observer should have received a deep copy
	require.Len(t, obs.reads, 1)
	assert.Equal(t, uint32(12345), obs.reads[0].SSRC)
	assert.Equal(t, payload, obs.reads[0].Payload)

	// Mutating original payload should not affect observer's copy
	payload[0] = 0xFF
	assert.NotEqual(t, payload[0], obs.reads[0].Payload[0])
}

func TestObservingRTPSession_WriteRTP(t *testing.T) {
	inner := &fakeRTPSession{}
	obs := &recordingObserver{}
	session := &ObservingRTPSession{inner: inner, observer: obs}

	pkt := &rtp.Packet{
		Header:  rtp.Header{SSRC: 99999, SequenceNumber: 42},
		Payload: []byte{0x01, 0x02},
	}
	err := session.WriteRTP(pkt)

	require.NoError(t, err)
	require.Len(t, obs.writes, 1)
	assert.Equal(t, uint32(99999), obs.writes[0].SSRC)
	assert.Equal(t, []byte{0x01, 0x02}, obs.writes[0].Payload)
}

func TestObservingRTPSession_NilObserver(t *testing.T) {
	inner := &fakeRTPSession{
		readPkt: &rtp.Packet{Header: rtp.Header{SSRC: 1}},
		readN:   10,
	}
	session := &ObservingRTPSession{inner: inner, observer: nil}

	buf := make([]byte, 1500)
	pkt := &rtp.Packet{}
	n, err := session.ReadRTP(buf, pkt)

	require.NoError(t, err)
	assert.Equal(t, 10, n)
	// No panic with nil observer
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./pkg/endpoint/ -run TestObservingRTPSession -v`
Expected: FAIL — `ObservingRTPSession` undefined

- [ ] **Step 3: Implement the observer interface and wrapper**

```go
// pkg/endpoint/rtp_observer.go
package endpoint

import (
	"time"

	"github.com/pion/rtp"
)

// RTPReaderWriter abstracts the RTP session's packet-level read/write.
// Satisfied by *media.RTPSession and by ObservingRTPSession.
type RTPReaderWriter interface {
	ReadRTP(buf []byte, pkt *rtp.Packet) (int, error)
	WriteRTP(pkt *rtp.Packet) error
}

// RTPObserver receives notifications for every RTP packet read/written.
// Implementations must be non-blocking and thread-safe.
type RTPObserver interface {
	OnRTPRead(pkt *rtp.Packet, ts time.Time)
	OnRTPWrite(pkt *rtp.Packet, ts time.Time)
}

// ObservingRTPSession wraps an RTPReaderWriter and fires observer callbacks
// after each successful read/write. When observer is nil, it delegates directly.
type ObservingRTPSession struct {
	inner    RTPReaderWriter
	observer RTPObserver
}

// ReadRTP reads an RTP packet and notifies the observer with a deep copy.
func (s *ObservingRTPSession) ReadRTP(buf []byte, pkt *rtp.Packet) (int, error) {
	n, err := s.inner.ReadRTP(buf, pkt)
	if err == nil && n > 0 && s.observer != nil {
		cp := *pkt
		if pkt.Payload != nil {
			cp.Payload = append([]byte(nil), pkt.Payload...)
		}
		s.observer.OnRTPRead(&cp, time.Now())
	}
	return n, err
}

// WriteRTP writes an RTP packet and notifies the observer with a deep copy.
func (s *ObservingRTPSession) WriteRTP(pkt *rtp.Packet) error {
	err := s.inner.WriteRTP(pkt)
	if err == nil && s.observer != nil {
		cp := *pkt
		if pkt.Payload != nil {
			cp.Payload = append([]byte(nil), pkt.Payload...)
		}
		s.observer.OnRTPWrite(&cp, time.Now())
	}
	return err
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./pkg/endpoint/ -run TestObservingRTPSession -v`
Expected: PASS

- [ ] **Step 5: Run full suite**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 6: Commit**

```bash
git add pkg/endpoint/rtp_observer.go pkg/endpoint/rtp_observer_test.go
git commit -m "feat: RTP observer interface and ObservingRTPSession wrapper"
```

---

## Task 2: Recording Path Migration

Migrate `startRecordRTP` from raw `MediaSession.ReadRTPRawDeadline` to the `RTPPacketReader` path so recording and observation share the same inbound RTP stream.

**Files:**
- Modify: `pkg/endpoint/media.go`
- Modify: `pkg/endpoint/diago.go`

### Steps

- [ ] **Step 1: Rewrite startRecordRTP to use RTPPacketReader**

Replace the `MediaSession.ReadRTPRawDeadline` loop with a reader that consumes from `*media.RTPPacketReader`. The reader exposes `Read([]byte) (int, error)` which returns decoded PCM payload. But we need raw ulaw access for our own decode — so instead, read from the `RTPReaderWriter` (which gives us parsed packets) and decode ulaw manually, same as before but sourced from the session path.

The new signature accepts an `RTPReaderWriter` instead of `*media.MediaSession`:

```go
// pkg/endpoint/media.go

// startRecordRTP reads incoming RTP packets via the session reader, decodes
// G.711 ulaw to PCM16, and writes to a WAV file. It runs in a background
// goroutine until the returned cancel function is called.
//
// The mediaSess parameter provides StopRTP to set a read deadline that
// unblocks ReadRTP, preventing shutdown deadlocks.
func startRecordRTP(ctx context.Context, wavPath string, reader RTPReaderWriter, mediaSess *media.MediaSession) (cancel func(), err error) {
	f, err := os.Create(wavPath)
	if err != nil {
		return nil, fmt.Errorf("create wav file: %w", err)
	}

	wavWriter := audio.NewWavWriter(f)
	wavWriter.SampleRate = 8000
	wavWriter.BitDepth = 16
	wavWriter.NumChans = 1
	wavWriter.AudioFormat = 1 // PCM

	recCtx, recCancel := context.WithCancel(ctx)

	var wg sync.WaitGroup
	wg.Add(1)

	go func() {
		defer wg.Done()

		rawBuf := make([]byte, 1500)
		pcmBuf := make([]byte, 3000)
		var pkt rtp.Packet

		for {
			if recCtx.Err() != nil {
				return
			}

			// Use StopRTP to set a short read deadline so ReadRTP unblocks
			// periodically, allowing cancellation checks.
			_ = mediaSess.StopRTP(1, 100*time.Millisecond)

			pkt = rtp.Packet{}
			n, readErr := reader.ReadRTP(rawBuf, &pkt)
			if recCtx.Err() != nil {
				return
			}
			if readErr != nil {
				// Timeout errors are expected; loop and retry.
				if nerr, ok := readErr.(net.Error); ok && nerr.Timeout() {
					continue
				}
				// Other errors (closed connection) mean stop.
				return
			}
			if n == 0 || len(pkt.Payload) == 0 {
				continue
			}

			// Decode ulaw -> PCM16.
			decoded, decErr := audio.DecodeUlawTo(pcmBuf[:len(pkt.Payload)*2], pkt.Payload)
			if decErr != nil {
				continue
			}
			if decoded > 0 {
				if _, err := wavWriter.Write(pcmBuf[:decoded]); err != nil {
					return
				}
			}
		}
	}()

	cancelFn := func() {
		recCancel()
		// Set immediate deadline to unblock any in-progress ReadRTP.
		_ = mediaSess.StopRTP(1, 0)
		wg.Wait()
		// Clear the deadline so future reads (e.g., by observer) are not blocked.
		_ = mediaSess.StartRTP(1)
		_ = wavWriter.Close()
		_ = f.Close()
	}

	return cancelFn, nil
}
```

This preserves the deadline-based cancellation pattern from the original code. `StopRTP(1, dur)` sets a read deadline on the underlying UDP socket via `MediaSession.rtpConn.SetReadDeadline`. On cancel, `StopRTP(1, 0)` triggers an immediate deadline that unblocks `ReadRTP`, then `StartRTP(1)` clears it.
```

- [ ] **Step 2: Update Diago.RecordAudio to pass RTPSession and MediaSession**

In `pkg/endpoint/diago.go`, change `RecordAudio` to pass `d.rtpSess` (as `RTPReaderWriter`) plus `d.mediaSess` for deadline control:

```go
func (d *Diago) RecordAudio(ctx context.Context, file string) error {
	d.mu.Lock()
	sess := d.rtpSess
	mSess := d.mediaSess
	d.mu.Unlock()
	if sess == nil {
		return fmt.Errorf("diago %q: RTP session not initialized", d.name)
	}
	cancel, err := startRecordRTP(ctx, file, sess, mSess)
	if err != nil {
		return err
	}
	d.recordCancel = cancel
	d.recordFile = file
	return nil
}
```

Note: `*media.RTPSession` satisfies `RTPReaderWriter` (it has `ReadRTP([]byte, *rtp.Packet) (int, error)` and `WriteRTP(*rtp.Packet) error`). `*media.MediaSession` provides `StopRTP`/`StartRTP` for deadline control. When an observer is attached (Task 3), `SetRTPObserver` rebuilds the reader/writer so both recording and observation go through the same wrapper.

- [ ] **Step 3: Verify imports**

The new code still uses `"net"` for `net.Error` timeout checks (same pattern as original). Ensure `media.go` imports: `"context"`, `"fmt"`, `"io"`, `"net"`, `"os"`, `"sync"`, `"time"`, `"github.com/emiago/diago/audio"`, `"github.com/emiago/diago/media"`, `"github.com/pion/rtp"`. The `media` import is needed for `*media.MediaSession` in `startRecordRTP`'s signature.

- [ ] **Step 4: Run all tests**

Run: `go test ./pkg/endpoint/ -v 2>&1 | tail -20`
Expected: PASS (existing endpoint tests still pass)

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 5: Commit**

```bash
git add pkg/endpoint/media.go pkg/endpoint/diago.go
git commit -m "refactor: recording uses RTPSession read path instead of raw MediaSession"
```

---

## Task 3: Wire Observer into Diago Endpoint

Add `SetRTPObserver` to the Endpoint interface and wire the observing wrapper into `initRTP()`. Register RTCP hooks when observer is present.

**Files:**
- Modify: `pkg/endpoint/endpoint.go`
- Modify: `pkg/endpoint/diago.go`

### Steps

- [ ] **Step 1: Add SetRTPObserver to the Endpoint interface and Mock**

In `pkg/endpoint/endpoint.go`, add to the interface:

```go
// SetRTPObserver attaches (or detaches with nil) an RTP observer for
// media collection. Must be called before the media step starts.
SetRTPObserver(obs RTPObserver)
```

Add Mock implementation:

```go
func (m *Mock) SetRTPObserver(_ RTPObserver) {}
```

- [ ] **Step 2: Add observer field and SetRTPObserver to Diago**

In `pkg/endpoint/diago.go`, add field to the struct:

```go
// RTP observer for media collection — attached per media step.
observer RTPObserver
```

Add the method. **Critical:** Since `initRTP()` runs during SDP exchange (before media steps), the RTP session is already initialized when the runner attaches a collector. `SetRTPObserver` must **rebuild** the reader/writer with the observer wrapper if the session is already live:

```go
func (d *Diago) SetRTPObserver(obs RTPObserver) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.observer = obs

	// If RTP session already exists, rebuild reader/writer with (or without) observer.
	if d.rtpSess == nil {
		return
	}
	codec := media.CodecAudioFromSession(d.mediaSess)
	if obs != nil {
		wrapper := &ObservingRTPSession{inner: d.rtpSess, observer: obs}
		d.rtpReader = media.NewRTPPacketReader(wrapper, codec)
		d.rtpWriter = media.NewRTPPacketWriter(wrapper, codec)
	} else {
		d.rtpReader = media.NewRTPPacketReaderSession(d.rtpSess)
		d.rtpWriter = media.NewRTPPacketWriterSession(d.rtpSess)
	}
}
```

This ensures observation is active for the already-established media path, not just for future `initRTP()` calls.

- [ ] **Step 3: Wire ObservingRTPSession into initRTP**

Replace the current `initRTP()` with observer-aware version:

```go
func (d *Diago) initRTP() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mediaSess == nil || d.mediaSess.Raddr.IP == nil {
		return
	}
	if d.rtpSess != nil {
		return // already initialized
	}
	d.rtpSess = media.NewRTPSession(d.mediaSess)

	codec := media.CodecAudioFromSession(d.mediaSess)
	if d.observer != nil {
		obs := &ObservingRTPSession{inner: d.rtpSess, observer: d.observer}
		d.rtpReader = media.NewRTPPacketReader(obs, codec)
		d.rtpWriter = media.NewRTPPacketWriter(obs, codec)
	} else {
		d.rtpReader = media.NewRTPPacketReaderSession(d.rtpSess)
		d.rtpWriter = media.NewRTPPacketWriterSession(d.rtpSess)
	}

	_ = d.rtpSess.MonitorBackground()
}

// Note: RTCP hooks are registered by the runner (Task 6) when attaching
// collectors, using the RTPSession() getter. This avoids coupling initRTP
// to the collector's RTCP interface and lets OnReadRTCP/OnWriteRTCP be
// set/cleared per media step alongside the RTP observer.
```

RTCP hooks are registered by the runner (Task 6) when attaching collectors, using the `RTPSession()` getter. This keeps `initRTP` focused on RTP observation only.

Updated `initRTP`:

```go
func (d *Diago) initRTP() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mediaSess == nil || d.mediaSess.Raddr.IP == nil {
		return
	}
	if d.rtpSess != nil {
		return // already initialized
	}
	d.rtpSess = media.NewRTPSession(d.mediaSess)

	codec := media.CodecAudioFromSession(d.mediaSess)
	if d.observer != nil {
		obs := &ObservingRTPSession{inner: d.rtpSess, observer: d.observer}
		d.rtpReader = media.NewRTPPacketReader(obs, codec)
		d.rtpWriter = media.NewRTPPacketWriter(obs, codec)
	} else {
		d.rtpReader = media.NewRTPPacketReaderSession(d.rtpSess)
		d.rtpWriter = media.NewRTPPacketWriterSession(d.rtpSess)
	}

	_ = d.rtpSess.MonitorBackground()
}
```

- [ ] **Step 4: Add RTPSession getter for RTCP hook registration**

The collector needs to register RTCP callbacks directly on the session. Add a method:

```go
// RTPSession returns the underlying RTP session for RTCP hook registration.
// Returns nil if RTP is not yet initialized.
func (d *Diago) RTPSession() *media.RTPSession {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.rtpSess
}
```

Add to the Endpoint interface:

```go
RTPSession() *media.RTPSession
```

Mock returns nil:

```go
func (m *Mock) RTPSession() *media.RTPSession { return nil }
```

- [ ] **Step 5: Verify compilation**

Run: `go build ./...`
Expected: No errors

- [ ] **Step 6: Run all tests**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 7: Commit**

```bash
git add pkg/endpoint/endpoint.go pkg/endpoint/diago.go
git commit -m "feat: SetRTPObserver on endpoint, observer-aware initRTP"
```

---

## Task 4: Media Collector

Implement the collector that accumulates RTP/RTCP stats during a media phase.

**Files:**
- Create: `pkg/media/collector.go`
- Create: `pkg/media/stats.go`
- Create: `pkg/media/collector_test.go`

### Steps

- [ ] **Step 1: Write tests for the collector**

```go
// pkg/media/collector_test.go
package media

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ulawSilence(n int) []byte {
	// ulaw silence = 0xFF
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = 0xFF
	}
	return buf
}

func ulawTone(n int) []byte {
	// ulaw mid-level tone (~0x40 decodes to a non-trivial PCM value)
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = 0x40
	}
	return buf
}

func TestCollector_SSRCTracking(t *testing.T) {
	c := New("UAC")
	c.Start()

	c.OnRTPRead(&rtp.Packet{Header: rtp.Header{SSRC: 1000}, Payload: ulawSilence(160)}, time.Now())
	c.OnRTPRead(&rtp.Packet{Header: rtp.Header{SSRC: 1000}, Payload: ulawSilence(160)}, time.Now())
	c.OnRTPWrite(&rtp.Packet{Header: rtp.Header{SSRC: 2000}, Payload: ulawSilence(160)}, time.Now())

	c.Stop()
	stats := c.Stats()

	assert.Equal(t, []uint32{1000}, stats.SSRCRecv)
	assert.Equal(t, []uint32{2000}, stats.SSRCSent)
	assert.Equal(t, 2, stats.PacketsRecv)
	assert.Equal(t, 1, stats.PacketsSent)
}

func TestCollector_SSRCMultiple(t *testing.T) {
	c := New("UAC")
	c.Start()

	c.OnRTPRead(&rtp.Packet{Header: rtp.Header{SSRC: 1000}, Payload: ulawSilence(160)}, time.Now())
	c.OnRTPRead(&rtp.Packet{Header: rtp.Header{SSRC: 2000}, Payload: ulawSilence(160)}, time.Now())

	c.Stop()
	stats := c.Stats()

	assert.Len(t, stats.SSRCRecv, 2)
	assert.Contains(t, stats.SSRCRecv, uint32(1000))
	assert.Contains(t, stats.SSRCRecv, uint32(2000))
}

func TestCollector_Energy(t *testing.T) {
	c := New("UAC")
	c.Start()

	// Send tone packets (non-silence)
	c.OnRTPRead(&rtp.Packet{Header: rtp.Header{SSRC: 1}, Payload: ulawTone(160)}, time.Now())
	c.OnRTPWrite(&rtp.Packet{Header: rtp.Header{SSRC: 2}, Payload: ulawTone(160)}, time.Now())

	c.Stop()
	stats := c.Stats()

	assert.Greater(t, stats.EnergyRecv, 0.0)
	assert.Greater(t, stats.EnergySent, 0.0)
}

func TestCollector_ComfortNoise(t *testing.T) {
	c := New("UAC")
	c.Start()

	// PT 13 = comfort noise
	c.OnRTPRead(&rtp.Packet{
		Header:  rtp.Header{SSRC: 1, PayloadType: 13},
		Payload: []byte{0x40},
	}, time.Now())

	c.Stop()
	stats := c.Stats()

	assert.True(t, stats.CNDetected)
}

func TestCollector_Clipping(t *testing.T) {
	c := New("UAC")
	c.Start()

	// Simulate high-amplitude packet within first 200ms.
	// ulaw value 0x00 decodes to max positive PCM (+8031).
	highAmp := make([]byte, 160)
	for i := range highAmp {
		highAmp[i] = 0x00 // max amplitude ulaw
	}
	c.OnRTPRead(&rtp.Packet{Header: rtp.Header{SSRC: 1}, Payload: highAmp}, time.Now())

	c.Stop()
	stats := c.Stats()

	assert.True(t, stats.Clipping)
}

func TestCollector_NoClipping(t *testing.T) {
	c := New("UAC")
	c.Start()

	// Normal tone, not clipping.
	c.OnRTPRead(&rtp.Packet{Header: rtp.Header{SSRC: 1}, Payload: ulawTone(160)}, time.Now())

	c.Stop()
	stats := c.Stats()

	assert.False(t, stats.Clipping)
}

func TestCollector_RTCP(t *testing.T) {
	c := New("UAC")
	c.Start()

	c.OnRTCPRead()
	c.OnRTCPRead()
	c.OnRTCPWrite()

	c.Stop()
	stats := c.Stats()

	assert.Equal(t, 2, stats.RTCPRecv)
	assert.Equal(t, 1, stats.RTCPSent)
}

func TestCollector_Duration(t *testing.T) {
	c := New("UAC")
	c.Start()
	time.Sleep(50 * time.Millisecond)
	c.Stop()
	stats := c.Stats()

	assert.GreaterOrEqual(t, stats.Duration, 50*time.Millisecond)
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./pkg/media/ -run TestCollector -v`
Expected: FAIL — package does not exist yet

- [ ] **Step 3: Create Stats type**

```go
// pkg/media/stats.go
package media

import "time"

// Stats is an immutable snapshot of media collection results for one
// participant during one media step.
type Stats struct {
	Participant string
	Duration    time.Duration

	SSRCRecv []uint32
	SSRCSent []uint32

	PacketsRecv int
	PacketsSent int

	RTCPRecv int
	RTCPSent int

	EnergyRecv float64 // RMS energy of received audio
	EnergySent float64 // RMS energy of sent audio

	CNDetected bool // comfort noise (PT 13) observed
	Clipping   bool // energy spike in first 200ms
}
```

- [ ] **Step 4: Implement the Collector**

```go
// pkg/media/collector.go
package media

import (
	"encoding/binary"
	"math"
	"sync"
	"time"

	"github.com/pion/rtp"

	"github.com/emiago/diago/audio/g711"
)

// clippingThreshold is the PCM16 amplitude above which we flag clipping.
// G.711 ulaw max is ~8031; threshold at 7800 catches near-max signals.
const clippingThreshold int16 = 7800

// clippingWindow is how long after Start() we check for clipping.
const clippingWindow = 200 * time.Millisecond

// Collector accumulates RTP/RTCP facts during a single media phase for one
// participant. It implements the endpoint.RTPObserver interface.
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
}

// New creates a collector for the named participant.
func New(participant string) *Collector {
	return &Collector{
		participant: participant,
		ssrcRecv:    make(map[uint32]bool),
		ssrcSent:    make(map[uint32]bool),
	}
}

// Start marks the beginning of media collection.
func (c *Collector) Start() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.startTime = time.Now()
}

// Stop marks the end of media collection.
func (c *Collector) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endTime = time.Now()
}

// Stats returns an immutable snapshot of collected data.
func (c *Collector) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()

	s := Stats{
		Participant: c.participant,
		PacketsRecv: c.packetsRecv,
		PacketsSent: c.packetsSent,
		RTCPRecv:    c.rtcpRecv,
		RTCPSent:    c.rtcpSent,
		CNDetected:  c.cnDetected,
		Clipping:    c.clipping,
	}

	if !c.endTime.IsZero() && !c.startTime.IsZero() {
		s.Duration = c.endTime.Sub(c.startTime)
	}

	for ssrc := range c.ssrcRecv {
		s.SSRCRecv = append(s.SSRCRecv, ssrc)
	}
	for ssrc := range c.ssrcSent {
		s.SSRCSent = append(s.SSRCSent, ssrc)
	}

	if c.sampleCountRecv > 0 {
		s.EnergyRecv = math.Sqrt(c.sumSquaresRecv / float64(c.sampleCountRecv))
	}
	if c.sampleCountSent > 0 {
		s.EnergySent = math.Sqrt(c.sumSquaresSent / float64(c.sampleCountSent))
	}

	return s
}

// OnRTPRead handles an inbound RTP packet observation.
func (c *Collector) OnRTPRead(pkt *rtp.Packet, ts time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.ssrcRecv[pkt.SSRC] = true
	c.packetsRecv++

	// Comfort noise detection: PT 13.
	if pkt.PayloadType == 13 {
		c.cnDetected = true
		return // CN packets don't carry audio to analyze
	}

	// Decode G.711 ulaw payload and accumulate energy.
	c.accumulateEnergy(pkt.Payload, &c.sumSquaresRecv, &c.sampleCountRecv)

	// Clipping detection: check peak amplitude in first 200ms.
	if !c.clipping && ts.Sub(c.startTime) < clippingWindow {
		c.checkClipping(pkt.Payload)
	}
}

// OnRTPWrite handles an outbound RTP packet observation.
func (c *Collector) OnRTPWrite(pkt *rtp.Packet, ts time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.ssrcSent[pkt.SSRC] = true
	c.packetsSent++

	c.accumulateEnergy(pkt.Payload, &c.sumSquaresSent, &c.sampleCountSent)
}

// OnRTCPRead increments the received RTCP counter.
func (c *Collector) OnRTCPRead() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rtcpRecv++
}

// OnRTCPWrite increments the sent RTCP counter.
func (c *Collector) OnRTCPWrite() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rtcpSent++
}

// accumulateEnergy decodes ulaw payload to PCM16 and adds squared samples.
func (c *Collector) accumulateEnergy(payload []byte, sumSq *float64, count *int) {
	if len(payload) == 0 {
		return
	}
	for _, b := range payload {
		sample := float64(g711.DecodeUlawFrame(b))
		*sumSq += sample * sample
		*count++
	}
}

// checkClipping looks for near-max amplitude samples in the payload.
func (c *Collector) checkClipping(payload []byte) {
	for _, b := range payload {
		sample := g711.DecodeUlawFrame(b)
		if sample > clippingThreshold || sample < -clippingThreshold {
			c.clipping = true
			return
		}
	}
}
```

Note: `g711.DecodeUlawFrame` returns `int16`. Import path is `github.com/emiago/diago/audio/g711`. Let me verify:

- [ ] **Step 5: Verify g711 package import**

Run: `grep -r "func DecodeUlawFrame" ~/go/pkg/mod/github.com/emiago/diago@v0.28.0/audio/`
Expected: Should find `func DecodeUlawFrame(b byte) int16` in `audio/g711/g711.go` or similar.

If the function is in `github.com/emiago/diago/audio/g711`, use that. If it's a different path, adjust the import. Check with:

Run: `grep -rn "DecodeUlawFrame\|DecodeUlaw" ~/go/pkg/mod/github.com/emiago/diago@v0.28.0/ --include="*.go" | head -5`

Adjust import path in `collector.go` to match the actual location.

- [ ] **Step 6: Run tests**

Run: `go test ./pkg/media/ -run TestCollector -v`
Expected: PASS

- [ ] **Step 7: Run full suite**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 8: Commit**

```bash
git add pkg/media/collector.go pkg/media/stats.go pkg/media/collector_test.go
git commit -m "feat: media collector — per-participant RTP/RTCP stats accumulation"
```

---

## Task 5: Media Check Evaluation

Implement the evaluation function that converts Stats into PASS/FAIL results.

**Files:**
- Create: `pkg/media/evaluate.go`
- Create: `pkg/media/evaluate_test.go`

### Steps

- [ ] **Step 1: Write tests for check evaluation**

```go
// pkg/media/evaluate_test.go
package media

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEvaluateCheck_SSRCStable(t *testing.T) {
	stable := Stats{SSRCRecv: []uint32{1000}}
	unstable := Stats{SSRCRecv: []uint32{1000, 2000}}
	empty := Stats{SSRCRecv: nil}

	assert.True(t, EvaluateCheck("ssrc_stable", stable).Passed)
	assert.False(t, EvaluateCheck("ssrc_stable", unstable).Passed)
	assert.False(t, EvaluateCheck("ssrc_stable", empty).Passed)
}

func TestEvaluateCheck_SSRCNonzero(t *testing.T) {
	good := Stats{SSRCRecv: []uint32{1000}, SSRCSent: []uint32{2000}}
	bad := Stats{SSRCRecv: []uint32{0}, SSRCSent: []uint32{2000}}

	assert.True(t, EvaluateCheck("ssrc_nonzero", good).Passed)
	assert.False(t, EvaluateCheck("ssrc_nonzero", bad).Passed)
}

func TestEvaluateCheck_Bidirectional(t *testing.T) {
	good := Stats{PacketsRecv: 10, PacketsSent: 10, EnergyRecv: 100.0, EnergySent: 100.0}
	noRecv := Stats{PacketsRecv: 0, PacketsSent: 10, EnergyRecv: 0, EnergySent: 100.0}
	noSend := Stats{PacketsRecv: 10, PacketsSent: 0, EnergyRecv: 100.0, EnergySent: 0}

	assert.True(t, EvaluateCheck("bidirectional", good).Passed)
	assert.False(t, EvaluateCheck("bidirectional", noRecv).Passed)
	assert.False(t, EvaluateCheck("bidirectional", noSend).Passed)
}

func TestEvaluateCheck_NoClipping(t *testing.T) {
	good := Stats{Clipping: false}
	bad := Stats{Clipping: true}

	assert.True(t, EvaluateCheck("no_clipping", good).Passed)
	assert.False(t, EvaluateCheck("no_clipping", bad).Passed)
}

func TestEvaluateCheck_RTCPPresent(t *testing.T) {
	good := Stats{RTCPRecv: 3}
	bad := Stats{RTCPRecv: 0}

	assert.True(t, EvaluateCheck("rtcp_present", good).Passed)
	assert.False(t, EvaluateCheck("rtcp_present", bad).Passed)
}

func TestEvaluateCheck_RTCPGenerated(t *testing.T) {
	good := Stats{RTCPSent: 2}
	bad := Stats{RTCPSent: 0}

	assert.True(t, EvaluateCheck("rtcp_generated", good).Passed)
	assert.False(t, EvaluateCheck("rtcp_generated", bad).Passed)
}

func TestEvaluateCheck_CNPresent(t *testing.T) {
	good := Stats{CNDetected: true}
	bad := Stats{CNDetected: false}

	assert.True(t, EvaluateCheck("cn_present", good).Passed)
	assert.False(t, EvaluateCheck("cn_present", bad).Passed)
}

func TestEvaluateCheck_CrossLeg(t *testing.T) {
	result := EvaluateCheck("rtcp_passthrough", Stats{})
	assert.False(t, result.Passed)
	assert.Contains(t, result.Error, "cross-leg")
}

func TestEvaluateCheck_Unknown(t *testing.T) {
	result := EvaluateCheck("nonexistent_check", Stats{})
	assert.False(t, result.Passed)
	assert.Contains(t, result.Error, "unknown")
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./pkg/media/ -run TestEvaluateCheck -v`
Expected: FAIL — `EvaluateCheck` undefined

- [ ] **Step 3: Implement EvaluateCheck**

```go
// pkg/media/evaluate.go
package media

import (
	"fmt"

	"github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
)

// bidirectionalEnergyFloor is the minimum RMS energy to consider a direction "active".
const bidirectionalEnergyFloor = 10.0

// crossLegChecks are checks that require comparing stats across multiple participants.
var crossLegChecks = map[string]bool{
	"rtcp_passthrough": true,
}

// IsCrossLegCheck returns true if the check requires cross-participant comparison.
func IsCrossLegCheck(check string) bool {
	return crossLegChecks[check]
}

// EvaluateCheck evaluates a single media check against collected stats.
// Returns an assert.Result with the assertion rule, pass/fail, and detail.
func EvaluateCheck(check string, stats Stats) assert.Result {
	rule := types.AssertRule{
		Domain:   types.AssertMedia,
		Subject:  check,
		Operator: types.AssertPresent,
	}

	if IsCrossLegCheck(check) {
		return assert.Result{
			Rule:   rule,
			Passed: false,
			Error:  fmt.Sprintf("check %q requires cross-leg comparison (not yet implemented)", check),
		}
	}

	switch check {
	case "ssrc_stable":
		if len(stats.SSRCRecv) == 1 {
			return assert.Result{Rule: rule, Passed: true, Actual: fmt.Sprintf("SSRC %d", stats.SSRCRecv[0])}
		}
		return assert.Result{Rule: rule, Passed: false, Actual: fmt.Sprintf("%d SSRCs observed", len(stats.SSRCRecv)),
			Error: fmt.Sprintf("expected exactly 1 inbound SSRC, got %d", len(stats.SSRCRecv))}

	case "ssrc_nonzero":
		for _, ssrc := range stats.SSRCRecv {
			if ssrc == 0 {
				return assert.Result{Rule: rule, Passed: false, Error: "inbound SSRC is zero"}
			}
		}
		for _, ssrc := range stats.SSRCSent {
			if ssrc == 0 {
				return assert.Result{Rule: rule, Passed: false, Error: "outbound SSRC is zero"}
			}
		}
		return assert.Result{Rule: rule, Passed: true}

	case "bidirectional":
		if stats.PacketsRecv == 0 || stats.EnergyRecv < bidirectionalEnergyFloor {
			return assert.Result{Rule: rule, Passed: false,
				Error: fmt.Sprintf("no inbound audio (packets=%d, energy=%.1f)", stats.PacketsRecv, stats.EnergyRecv)}
		}
		if stats.PacketsSent == 0 || stats.EnergySent < bidirectionalEnergyFloor {
			return assert.Result{Rule: rule, Passed: false,
				Error: fmt.Sprintf("no outbound audio (packets=%d, energy=%.1f)", stats.PacketsSent, stats.EnergySent)}
		}
		return assert.Result{Rule: rule, Passed: true}

	case "no_clipping":
		if stats.Clipping {
			return assert.Result{Rule: rule, Passed: false, Error: "audio clipping detected in first 200ms"}
		}
		return assert.Result{Rule: rule, Passed: true}

	case "rtcp_present":
		if stats.RTCPRecv > 0 {
			return assert.Result{Rule: rule, Passed: true, Actual: fmt.Sprintf("%d RTCP packets received", stats.RTCPRecv)}
		}
		return assert.Result{Rule: rule, Passed: false, Error: "no RTCP packets received"}

	case "rtcp_generated":
		if stats.RTCPSent > 0 {
			return assert.Result{Rule: rule, Passed: true, Actual: fmt.Sprintf("%d RTCP packets sent", stats.RTCPSent)}
		}
		return assert.Result{Rule: rule, Passed: false, Error: "no RTCP packets generated"}

	case "cn_present":
		if stats.CNDetected {
			return assert.Result{Rule: rule, Passed: true}
		}
		return assert.Result{Rule: rule, Passed: false, Error: "comfort noise (PT 13) not detected"}

	default:
		return assert.Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unknown media check %q", check)}
	}
}
```

- [ ] **Step 4: Run tests**

Run: `go test ./pkg/media/ -run TestEvaluateCheck -v`
Expected: PASS

- [ ] **Step 5: Run full suite**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 6: Commit**

```bash
git add pkg/media/evaluate.go pkg/media/evaluate_test.go
git commit -m "feat: media check evaluation — ssrc_stable, bidirectional, rtcp, clipping, cn"
```

---

## Task 6: Runner Media Collector Integration

Wire the collector lifecycle into the runner's media step execution: create, attach, run, stop, evaluate.

**Files:**
- Modify: `pkg/runner/runner.go`
- Modify: `pkg/runner/runner_test.go`

### Steps

- [ ] **Step 1: Write test for collector integration**

Add to `pkg/runner/runner_test.go`:

```go
func TestRunner_MediaCollectorChecks(t *testing.T) {
	td := &types.TestDefinition{
		Name: "media-collector-test",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
			{Name: "UAS", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index: 0,
				Type:  types.StepTypeMedia,
				From:  "UAC",
				To:    "UAS",
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Duration: 100 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{
							Participant: "UAC",
							Checks:      []string{"ssrc_stable", "bidirectional"},
						},
					},
				},
			},
		},
	}

	uac := NewMock("UAC")
	uas := NewMock("UAS")
	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}
	vars := variables.New(nil)

	result := New(td, endpoints, vars).Run(context.Background())

	// Media checks should now produce real results (not "not yet implemented").
	// With mock endpoints (no real RTP), checks will fail but with proper reasons.
	var mediaAssertions []AssertResult
	for _, a := range result.Assertions {
		if a.Result.Rule.Domain == types.AssertMedia {
			mediaAssertions = append(mediaAssertions, a)
		}
	}
	require.Len(t, mediaAssertions, 2)

	// ssrc_stable: fails because no packets observed (0 SSRCs, not "not yet implemented")
	assert.False(t, mediaAssertions[0].Result.Passed)
	assert.NotContains(t, mediaAssertions[0].Result.Error, "not yet implemented")

	// bidirectional: fails because no audio
	assert.False(t, mediaAssertions[1].Result.Passed)
	assert.NotContains(t, mediaAssertions[1].Result.Error, "not yet implemented")
}

func TestRunner_MediaCollectorCrossLeg(t *testing.T) {
	td := &types.TestDefinition{
		Name: "cross-leg-test",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP},
		},
		Steps: []types.Step{
			{
				Index: 0,
				Type:  types.StepTypeMedia,
				From:  "UAC",
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Duration: 50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{Participant: "UAC", Checks: []string{"rtcp_passthrough"}},
					},
				},
			},
		},
	}

	uac := NewMock("UAC")
	endpoints := map[string]endpoint.Endpoint{"UAC": uac}
	vars := variables.New(nil)

	result := New(td, endpoints, vars).Run(context.Background())

	require.Len(t, result.Assertions, 1)
	assert.False(t, result.Assertions[0].Result.Passed)
	assert.Contains(t, result.Assertions[0].Result.Error, "cross-leg")
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./pkg/runner/ -run TestRunner_MediaCollector -v`
Expected: FAIL (still produces "not yet implemented" messages)

- [ ] **Step 3: Replace the "not yet implemented" stub with collector logic**

In `pkg/runner/runner.go`, replace the media check loop (lines ~200-213) with collector-based evaluation. The collector lifecycle wraps the existing `executeMedia` call:

```go
// In the Run() method, replace the media assertion block:

// Evaluate media assertions on this step.
if step.Type == types.StepTypeMedia && step.Media != nil && len(step.Media.Assertions) > 0 {
	for _, ma := range step.Media.Assertions {
		// Property-based assertions (unchanged).
		for propKey, propVal := range ma.Properties {
			ar := r.evaluateMediaProperty(ma.Participant, propKey, propVal, step)
			result.Assertions = append(result.Assertions, AssertResult{
				StepIndex: step.Index,
				Dialog:    r.dm.ActiveName(),
				Result:    ar,
			})
			if !ar.Passed {
				failed = true
				result.Passed = false
			}
		}
		// Check-based assertions via collector stats.
		if len(ma.Checks) > 0 {
			stats := r.getCollectorStats(ma.Participant, step)
			for _, check := range ma.Checks {
				ar := mediapkg.EvaluateCheck(check, stats)
				result.Assertions = append(result.Assertions, AssertResult{
					StepIndex: step.Index,
					Dialog:    r.dm.ActiveName(),
					Result:    ar,
				})
				if !ar.Passed {
					failed = true
					result.Passed = false
				}
			}
		}
	}
}
```

- [ ] **Step 4: Add collector lifecycle around executeMedia**

The collector must be active DURING the media step execution — before the assertion evaluation block. Restructure: move collector setup into `executeMedia` or wrap it at the call site.

Best approach: create collectors before calling `r.executeStep()` for media steps, and store them on the Runner for retrieval during assertion evaluation.

Add a field to Runner:

```go
// Runner struct — add field:
lastMediaCollectors map[string]*mediapkg.Collector // participant -> collector for last media step
```

Before calling `r.executeStep()`, set up collectors and register RTCP hooks:

```go
// In the step loop, before executeStep for media steps:
if step.Type == types.StepTypeMedia && step.Media != nil && len(step.Media.Assertions) > 0 {
	r.lastMediaCollectors = make(map[string]*mediapkg.Collector)
	participants := r.mediaParticipants(step)
	for _, name := range participants {
		c := mediapkg.New(name)
		if ep, ok := r.endpoints[name]; ok {
			ep.SetRTPObserver(c)
			// Register RTCP hooks on the endpoint's RTP session.
			if rtpSess := ep.RTPSession(); rtpSess != nil {
				rtpSess.OnReadRTCP(func(_ rtcp.Packet, _ media.RTPReadStats) {
					c.OnRTCPRead()
				})
				rtpSess.OnWriteRTCP(func(_ rtcp.Packet, _ media.RTPWriteStats) {
					c.OnRTCPWrite()
				})
			}
		}
		c.Start()
		r.lastMediaCollectors[name] = c
	}
}
```

After `r.executeStep()` returns, stop collectors and clear RTCP hooks:

```go
// After executeStep for media steps (before assertion evaluation):
if step.Type == types.StepTypeMedia && r.lastMediaCollectors != nil {
	for name, c := range r.lastMediaCollectors {
		c.Stop()
		if ep, ok := r.endpoints[name]; ok {
			ep.SetRTPObserver(nil)
			// Clear RTCP hooks.
			if rtpSess := ep.RTPSession(); rtpSess != nil {
				rtpSess.OnReadRTCP(nil)
				rtpSess.OnWriteRTCP(nil)
			}
		}
	}
}
```

Add helper:

```go
// getCollectorStats retrieves stats for a participant from the last media step's collectors.
func (r *Runner) getCollectorStats(participant string, step types.Step) mediapkg.Stats {
	if r.lastMediaCollectors == nil {
		return mediapkg.Stats{Participant: participant}
	}
	if c, ok := r.lastMediaCollectors[participant]; ok {
		return c.Stats()
	}
	return mediapkg.Stats{Participant: participant}
}

// mediaParticipants returns the participant names referenced in media assertions.
func (r *Runner) mediaParticipants(step types.Step) []string {
	seen := make(map[string]bool)
	if step.Media != nil {
		for _, ma := range step.Media.Assertions {
			if ma.Participant != "" && ma.Participant != "both" {
				seen[ma.Participant] = true
			} else if ma.Participant == "both" {
				if step.From != "" {
					seen[step.From] = true
				}
				if step.To != "" {
					seen[step.To] = true
				}
			}
		}
	}
	var out []string
	for name := range seen {
		out = append(out, name)
	}
	return out
}
```

- [ ] **Step 5: Add imports**

Add to runner.go imports:

```go
mediapkg "github.com/46labs/sipmaid/pkg/media"
"github.com/emiago/diago/media"
"github.com/pion/rtcp"
```

Note: `media` and `rtcp` are needed for the RTCP hook registration callback signatures. If they conflict with existing imports, alias as needed (e.g., `diagomedia "github.com/emiago/diago/media"`).

- [ ] **Step 6: Run tests**

Run: `go test ./pkg/runner/ -run TestRunner_MediaCollector -v`
Expected: PASS

- [ ] **Step 7: Run full suite**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass. Existing `TestRunner_MediaCheckUnimplemented` test may need updating — it expects "not yet implemented" in the error. Update it to expect the new error messages from `EvaluateCheck`.

- [ ] **Step 8: Update existing media check test**

The test `TestRunner_MediaCheckUnimplemented` (runner_test.go:641) expects "requires media collector (not yet implemented)". Update it to match new behavior — checks now produce real failures like "expected exactly 1 inbound SSRC" instead of "not yet implemented":

```go
// Update: checks should fail with real reasons, not "not yet implemented"
for _, ma := range result.Assertions {
	if ma.Result.Rule.Domain == types.AssertMedia {
		assert.False(t, ma.Result.Passed)
		assert.NotContains(t, ma.Result.Error, "not yet implemented")
	}
}
```

- [ ] **Step 9: Run full suite again**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 10: Commit**

```bash
git add pkg/runner/runner.go pkg/runner/runner_test.go
git commit -m "feat: runner wires media collectors — check-based assertions produce real results"
```

---

## Task 7: TLS State Capture on Diago Endpoint

Add `TransportContext` to the Endpoint interface and capture TLS connection state via `VerifyConnection`.

**Files:**
- Modify: `pkg/endpoint/endpoint.go`
- Modify: `pkg/endpoint/diago.go`

### Steps

- [ ] **Step 1: Add TransportContext and interface methods**

In `pkg/endpoint/endpoint.go`, add the type and interface methods:

```go
import "crypto/tls"

// TransportContext holds transport-layer metadata for the connection that
// carried a SIP message. TLS is nil for non-TLS transports.
type TransportContext struct {
	TLS *tls.ConnectionState
}

// Add to Endpoint interface:
// LastReceivedTransport returns the transport context for the last inbound message.
LastReceivedTransport() TransportContext
// LastSentTransport returns the transport context for the last outbound message.
LastSentTransport() TransportContext
```

Mock implementations return empty TransportContext:

```go
func (m *Mock) LastReceivedTransport() TransportContext { return TransportContext{} }
func (m *Mock) LastSentTransport() TransportContext     { return TransportContext{} }
```

- [ ] **Step 2: Add TLS state capture to Diago**

In `pkg/endpoint/diago.go`, add field:

```go
// TLS connection state captured via VerifyConnection callback.
lastTLSState *tls.ConnectionState
```

In the TLS config setup (within `Start()`), add `VerifyConnection`:

```go
if transport == "tls" {
	tlsCfg := &tls.Config{}
	if cfg.TLSInsecure {
		tlsCfg.InsecureSkipVerify = true
	}
	if cfg.TLSServerName != "" {
		tlsCfg.ServerName = cfg.TLSServerName
	}

	// Capture TLS connection state after handshake.
	tlsCfg.VerifyConnection = func(state tls.ConnectionState) error {
		cp := state
		d.mu.Lock()
		d.lastTLSState = &cp
		d.mu.Unlock()
		return nil
	}

	// UAS TLS needs a server certificate...
	// (rest unchanged)
}
```

- [ ] **Step 3: Implement LastReceivedTransport and LastSentTransport**

```go
func (d *Diago) LastReceivedTransport() TransportContext {
	d.mu.Lock()
	defer d.mu.Unlock()
	return TransportContext{TLS: d.lastTLSState}
}

func (d *Diago) LastSentTransport() TransportContext {
	d.mu.Lock()
	defer d.mu.Unlock()
	// Same TLS connection for both directions in point-to-point topology.
	return TransportContext{TLS: d.lastTLSState}
}
```

- [ ] **Step 4: Verify compilation**

Run: `go build ./...`
Expected: No errors

- [ ] **Step 5: Run all tests**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 6: Commit**

```bash
git add pkg/endpoint/endpoint.go pkg/endpoint/diago.go
git commit -m "feat: TLS state capture via VerifyConnection, TransportContext on Endpoint"
```

---

## Task 8: TLS Assertion Evaluator

Implement `EvaluateTLS` in `pkg/assert/tls.go` with version, cipher, and sni subjects.

**Files:**
- Create: `pkg/assert/tls.go`
- Create: `pkg/assert/tls_test.go`

### Steps

- [ ] **Step 1: Write tests**

```go
// pkg/assert/tls_test.go
package assert

import (
	"crypto/tls"
	"testing"

	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
)

func TestEvaluateTLS_NilState(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertEquals, Value: "1.3"}
	result := EvaluateTLS(rule, nil)
	assert.False(t, result.Passed)
	assert.Contains(t, result.Error, "no TLS")
}

func TestEvaluateTLS_VersionEquals(t *testing.T) {
	state := &tls.ConnectionState{Version: tls.VersionTLS13}

	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertEquals, Value: "1.3"}
	assert.True(t, EvaluateTLS(rule, state).Passed)

	rule.Value = "1.2"
	assert.False(t, EvaluateTLS(rule, state).Passed)
}

func TestEvaluateTLS_VersionRange(t *testing.T) {
	state12 := &tls.ConnectionState{Version: tls.VersionTLS12}
	state13 := &tls.ConnectionState{Version: tls.VersionTLS13}
	state11 := &tls.ConnectionState{Version: tls.VersionTLS11}

	// Parser produces AssertRange from: @assert.tls.version range >=1.2
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertRange, Value: ">=1.2"}
	assert.True(t, EvaluateTLS(rule, state12).Passed)
	assert.True(t, EvaluateTLS(rule, state13).Passed)
	assert.False(t, EvaluateTLS(rule, state11).Passed)
}

func TestEvaluateTLS_Cipher(t *testing.T) {
	state := &tls.ConnectionState{CipherSuite: tls.TLS_AES_256_GCM_SHA384}
	cipherName := tls.CipherSuiteName(tls.TLS_AES_256_GCM_SHA384)

	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "cipher", Operator: types.AssertEquals, Value: cipherName}
	assert.True(t, EvaluateTLS(rule, state).Passed)

	rule.Operator = types.AssertContains
	rule.Value = "AES_256"
	assert.True(t, EvaluateTLS(rule, state).Passed)

	rule.Value = "CHACHA20"
	assert.False(t, EvaluateTLS(rule, state).Passed)
}

func TestEvaluateTLS_SNI(t *testing.T) {
	state := &tls.ConnectionState{ServerName: "sbc.example.com"}

	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "sni", Operator: types.AssertEquals, Value: "sbc.example.com"}
	assert.True(t, EvaluateTLS(rule, state).Passed)

	rule.Operator = types.AssertContains
	rule.Value = "example.com"
	assert.True(t, EvaluateTLS(rule, state).Passed)

	rule.Operator = types.AssertMatches
	rule.Value = `sbc\..*\.com`
	assert.True(t, EvaluateTLS(rule, state).Passed)

	rule.Value = `^wrong\.`
	assert.False(t, EvaluateTLS(rule, state).Passed)
}

func TestEvaluateTLS_UnknownSubject(t *testing.T) {
	state := &tls.ConnectionState{Version: tls.VersionTLS13}
	rule := types.AssertRule{Domain: types.AssertTLS, Subject: "unknown", Operator: types.AssertEquals, Value: "foo"}
	result := EvaluateTLS(rule, state)
	assert.False(t, result.Passed)
	assert.Contains(t, result.Error, "unknown TLS subject")
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./pkg/assert/ -run TestEvaluateTLS -v`
Expected: FAIL — `EvaluateTLS` undefined

- [ ] **Step 3: Implement EvaluateTLS**

```go
// pkg/assert/tls.go
package assert

import (
	"crypto/tls"
	"fmt"
	"regexp"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

// tlsVersionName maps TLS version constants to human-readable strings.
var tlsVersionName = map[uint16]string{
	tls.VersionTLS10: "1.0",
	tls.VersionTLS11: "1.1",
	tls.VersionTLS12: "1.2",
	tls.VersionTLS13: "1.3",
}

// tlsVersionFromString maps version strings to constants.
var tlsVersionFromString = map[string]uint16{
	"1.0": tls.VersionTLS10,
	"1.1": tls.VersionTLS11,
	"1.2": tls.VersionTLS12,
	"1.3": tls.VersionTLS13,
}

// EvaluateTLS evaluates a TLS assertion against a connection state.
func EvaluateTLS(rule types.AssertRule, state *tls.ConnectionState) Result {
	if state == nil {
		return Result{Rule: rule, Passed: false, Error: "no TLS connection state available"}
	}

	switch rule.Subject {
	case "version":
		return evaluateTLSVersion(rule, state.Version)
	case "cipher":
		return evaluateTLSCipher(rule, state.CipherSuite)
	case "sni":
		return evaluateTLSSNI(rule, state.ServerName)
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unknown TLS subject %q", rule.Subject)}
	}
}

func evaluateTLSVersion(rule types.AssertRule, version uint16) Result {
	actual := tlsVersionName[version]
	if actual == "" {
		actual = fmt.Sprintf("0x%04x", version)
	}

	switch rule.Operator {
	case types.AssertEquals:
		expected, ok := tlsVersionFromString[rule.Value]
		if !ok {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unknown TLS version %q", rule.Value)}
		}
		if version == expected {
			return Result{Rule: rule, Passed: true, Actual: actual}
		}
		return Result{Rule: rule, Passed: false, Actual: actual, Error: fmt.Sprintf("expected TLS %s, got %s", rule.Value, actual)}

	case types.AssertRange:
		// Supports ">=X.Y" format.
		val := strings.TrimPrefix(rule.Value, ">=")
		minVersion, ok := tlsVersionFromString[val]
		if !ok {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unknown TLS version %q in range", val)}
		}
		if version >= minVersion {
			return Result{Rule: rule, Passed: true, Actual: actual}
		}
		return Result{Rule: rule, Passed: false, Actual: actual, Error: fmt.Sprintf("expected TLS >= %s, got %s", val, actual)}

	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for TLS version", rule.Operator)}
	}
}

func evaluateTLSCipher(rule types.AssertRule, cipherSuite uint16) Result {
	actual := tls.CipherSuiteName(cipherSuite)

	switch rule.Operator {
	case types.AssertEquals:
		if actual == rule.Value {
			return Result{Rule: rule, Passed: true, Actual: actual}
		}
		return Result{Rule: rule, Passed: false, Actual: actual, Error: fmt.Sprintf("expected cipher %q, got %q", rule.Value, actual)}

	case types.AssertContains:
		if strings.Contains(actual, rule.Value) {
			return Result{Rule: rule, Passed: true, Actual: actual}
		}
		return Result{Rule: rule, Passed: false, Actual: actual, Error: fmt.Sprintf("cipher %q does not contain %q", actual, rule.Value)}

	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for TLS cipher", rule.Operator)}
	}
}

func evaluateTLSSNI(rule types.AssertRule, serverName string) Result {
	switch rule.Operator {
	case types.AssertEquals:
		if serverName == rule.Value {
			return Result{Rule: rule, Passed: true, Actual: serverName}
		}
		return Result{Rule: rule, Passed: false, Actual: serverName, Error: fmt.Sprintf("expected SNI %q, got %q", rule.Value, serverName)}

	case types.AssertContains:
		if strings.Contains(serverName, rule.Value) {
			return Result{Rule: rule, Passed: true, Actual: serverName}
		}
		return Result{Rule: rule, Passed: false, Actual: serverName, Error: fmt.Sprintf("SNI %q does not contain %q", serverName, rule.Value)}

	case types.AssertMatches:
		re, err := regexp.Compile(rule.Value)
		if err != nil {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("invalid regex %q: %v", rule.Value, err)}
		}
		if re.MatchString(serverName) {
			return Result{Rule: rule, Passed: true, Actual: serverName}
		}
		return Result{Rule: rule, Passed: false, Actual: serverName, Error: fmt.Sprintf("SNI %q does not match /%s/", serverName, rule.Value)}

	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for TLS SNI", rule.Operator)}
	}
}
```

- [ ] **Step 4: Run tests**

Run: `go test ./pkg/assert/ -run TestEvaluateTLS -v`
Expected: PASS

- [ ] **Step 5: Run full suite**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 6: Commit**

```bash
git add pkg/assert/tls.go pkg/assert/tls_test.go
git commit -m "feat: TLS assertion evaluator — version, cipher, sni subjects"
```

---

## Task 9: Runner TLS Assertion Dispatch

Wire `EvaluateTLS` into the runner's assertion evaluation loop, replacing the "not yet implemented" default for `AssertTLS`.

**Files:**
- Modify: `pkg/runner/runner.go`
- Modify: `pkg/runner/runner_test.go`

### Steps

- [ ] **Step 1: Write test for TLS assertion dispatch**

```go
func TestRunner_TLSAssertion(t *testing.T) {
	td := &types.TestDefinition{
		Name: "tls-assert-test",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Transport: "tls"},
			{Name: "UAS", Type: types.ParticipantTypeSIP, Transport: "tls"},
		},
		Steps: []types.Step{
			{
				Index:      0,
				Type:       types.StepTypeSend,
				From:       "UAC",
				To:         "UAS",
				Method:     "INVITE",
				Assertions: []types.AssertRule{
					{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertRange, Value: ">=1.2"},
				},
			},
		},
	}

	uac := NewMock("UAC")
	uas := NewMock("UAS")
	uas.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}
	vars := variables.New(nil)

	result := New(td, endpoints, vars).Run(context.Background())

	// Mock endpoints have nil TLS state, so assertion should fail with "no TLS"
	require.Len(t, result.Assertions, 1)
	assert.False(t, result.Assertions[0].Result.Passed)
	assert.Contains(t, result.Assertions[0].Result.Error, "no TLS")
	// Crucially: NOT "not yet implemented"
	assert.NotContains(t, result.Assertions[0].Result.Error, "not yet implemented")
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./pkg/runner/ -run TestRunner_TLSAssertion -v`
Expected: FAIL — currently produces "not yet implemented"

- [ ] **Step 3: Add TLS dispatch to assertion evaluation**

In `pkg/runner/runner.go`, add a case for `AssertTLS` in the assertion switch (around line 147):

```go
case types.AssertTLS:
	tc := r.getTransportContext(step)
	ar = assertpkg.EvaluateTLS(rule, tc.TLS)
```

Add the `getTransportContext` helper:

```go
// getTransportContext returns the transport context for assertion evaluation.
// Uses the same directional logic as getAssertionContext.
func (r *Runner) getTransportContext(step types.Step) endpoint.TransportContext {
	// If the receiver is controlled, use their received transport.
	if ep, ok := r.endpoints[step.To]; ok {
		return ep.LastReceivedTransport()
	}
	// If sender is controlled and receiver is DUT, use sender's sent transport.
	if ep, ok := r.endpoints[step.From]; ok {
		return ep.LastSentTransport()
	}
	return endpoint.TransportContext{}
}
```

- [ ] **Step 4: Run tests**

Run: `go test ./pkg/runner/ -run TestRunner_TLSAssertion -v`
Expected: PASS

- [ ] **Step 5: Update existing TLS unimplemented test**

The existing `TestRunner_TLSAssertUnimplemented` test (runner_test.go:983) expects "not yet implemented". Update it to expect "no TLS" (since mock endpoints have nil TLS state):

```go
// TLS assertions now dispatch properly; with mock endpoints they fail due to nil state
assert.Contains(t, result.Assertions[0].Result.Error, "no TLS")
```

- [ ] **Step 6: Run full suite**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 7: Commit**

```bash
git add pkg/runner/runner.go pkg/runner/runner_test.go
git commit -m "feat: runner dispatches TLS assertions via EvaluateTLS"
```

---

## Task 10: TLS Operator Validation

Add pre-run validation for TLS assertion subjects and operators.

**Files:**
- Modify: `pkg/validate/validate.go`
- Modify: `pkg/validate/validate_test.go`

### Steps

- [ ] **Step 1: Write validation tests**

```go
// Add to pkg/validate/validate_test.go

func TestValidate_TLSSubjects(t *testing.T) {
	td := &types.TestDefinition{
		Name: "tls-validate",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Transport: "tls"},
			{Name: "DUT", Type: types.ParticipantTypeDUT, Transport: "tls"},
		},
		Steps: []types.Step{
			{
				Index:  0,
				Type:   types.StepTypeSend,
				From:   "DUT",
				To:     "UAC",
				Method: "INVITE",
				Assertions: []types.AssertRule{
					{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertRange, Value: ">=1.2"},
				},
			},
		},
	}
	errs := Validate(td)
	assert.Empty(t, errs, "valid TLS assertion should not produce errors")
}

func TestValidate_TLSBadSubject(t *testing.T) {
	td := &types.TestDefinition{
		Name: "tls-bad-subject",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Transport: "tls"},
			{Name: "DUT", Type: types.ParticipantTypeDUT, Transport: "tls"},
		},
		Steps: []types.Step{
			{
				Index:  0,
				Type:   types.StepTypeSend,
				From:   "DUT",
				To:     "UAC",
				Method: "INVITE",
				Assertions: []types.AssertRule{
					{Domain: types.AssertTLS, Subject: "certificate", Operator: types.AssertEquals, Value: "foo"},
				},
			},
		},
	}
	errs := Validate(td)
	require.NotEmpty(t, errs)
	assert.Contains(t, errs[0].Message, "certificate")
}

func TestValidate_TLSBadOperator(t *testing.T) {
	td := &types.TestDefinition{
		Name: "tls-bad-op",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Transport: "tls"},
			{Name: "DUT", Type: types.ParticipantTypeDUT, Transport: "tls"},
		},
		Steps: []types.Step{
			{
				Index:  0,
				Type:   types.StepTypeSend,
				From:   "DUT",
				To:     "UAC",
				Method: "INVITE",
				Assertions: []types.AssertRule{
					{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertMatches, Value: "1.2"},
				},
			},
		},
	}
	errs := Validate(td)
	require.NotEmpty(t, errs)
	assert.Contains(t, errs[0].Message, "operator")
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./pkg/validate/ -run TestValidate_TLS -v`
Expected: FAIL — no TLS subject/operator validation yet

- [ ] **Step 3: Add TLS validation rules**

In `pkg/validate/validate.go`, add:

```go
// validTLSSubjectOps maps TLS subjects to their valid operators.
var validTLSSubjectOps = map[string]map[types.AssertOp]bool{
	"version": {types.AssertEquals: true, types.AssertRange: true},
	"cipher":  {types.AssertEquals: true, types.AssertContains: true},
	"sni":     {types.AssertEquals: true, types.AssertContains: true, types.AssertMatches: true},
}
```

Then in the validation loop (where TLS assertions are already checked for transport), add subject/operator validation:

```go
// Inside the existing TLS assertion loop (around line 382):
if a.Domain == types.AssertTLS {
	// Existing transport check...

	// Subject validation
	validOps, subjectKnown := validTLSSubjectOps[a.Subject]
	if !subjectKnown {
		errs = append(errs, Error{
			Line:    lineHint,
			Rule:    "tls_unknown_subject",
			Message: fmt.Sprintf("step %d: unknown TLS assertion subject %q (valid: version, cipher, sni)", i, a.Subject),
		})
	} else if !validOps[a.Operator] {
		var ops []string
		for op := range validOps {
			ops = append(ops, string(op))
		}
		errs = append(errs, Error{
			Line:    lineHint,
			Rule:    "tls_invalid_operator",
			Message: fmt.Sprintf("step %d: operator %q not valid for TLS subject %q (valid: %s)", i, a.Operator, a.Subject, strings.Join(ops, ", ")),
		})
	}
}
```

- [ ] **Step 4: Run tests**

Run: `go test ./pkg/validate/ -run TestValidate_TLS -v`
Expected: PASS

- [ ] **Step 5: Run full suite**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 6: Commit**

```bash
git add pkg/validate/validate.go pkg/validate/validate_test.go
git commit -m "feat: pre-run validation for TLS assertion subjects and operators"
```

---

## Task 11: Integration Smoke Test

End-to-end test verifying the full pipeline with media collectors and TLS assertions in a single test file.

**Files:**
- Create: `pkg/runner/media_tls_integration_test.go`

### Steps

- [ ] **Step 1: Write integration test**

```go
// pkg/runner/media_tls_integration_test.go
package runner

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntegration_MediaAndTLS(t *testing.T) {
	td := &types.TestDefinition{
		Name: "integration-media-tls",
		Participants: []types.Participant{
			{Name: "UAC", Type: types.ParticipantTypeSIP, Transport: "tls"},
			{Name: "DUT", Type: types.ParticipantTypeDUT, Transport: "tls"},
			{Name: "UAS", Type: types.ParticipantTypeSIP, Transport: "tls"},
		},
		Steps: []types.Step{
			{
				Index:  0,
				Type:   types.StepTypeSend,
				From:   "DUT",
				To:     "UAC",
				Method: "INVITE",
				Assertions: []types.AssertRule{
					{Domain: types.AssertTLS, Subject: "version", Operator: types.AssertRange, Value: ">=1.2"},
				},
			},
			{
				Index: 1,
				Type:  types.StepTypeMedia,
				From:  "UAC",
				To:    "UAS",
				Label: "RTP Media",
				Media: &types.MediaConfig{
					Duration: 50 * time.Millisecond,
					Assertions: []types.MediaAssertRule{
						{
							Participant: "UAC",
							Checks:      []string{"ssrc_stable", "rtcp_present", "bidirectional"},
						},
						{
							Participant: "UAC",
							Checks:      []string{"rtcp_passthrough"},
						},
					},
				},
			},
		},
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "INVITE"})
	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}
	vars := variables.New(nil)

	result := New(td, endpoints, vars).Run(context.Background())

	// Collect assertions by domain.
	var tlsAsserts, mediaAsserts []AssertResult
	for _, a := range result.Assertions {
		switch a.Result.Rule.Domain {
		case types.AssertTLS:
			tlsAsserts = append(tlsAsserts, a)
		case types.AssertMedia:
			mediaAsserts = append(mediaAsserts, a)
		}
	}

	// TLS: should fail with "no TLS" (mock has no real TLS), not "not yet implemented"
	require.Len(t, tlsAsserts, 1)
	assert.False(t, tlsAsserts[0].Result.Passed)
	assert.Contains(t, tlsAsserts[0].Result.Error, "no TLS")

	// Media local checks: should fail with real reasons (no RTP packets), not "not yet implemented"
	localChecks := 0
	crossLegChecks := 0
	for _, ma := range mediaAsserts {
		assert.False(t, ma.Result.Passed)
		assert.NotContains(t, ma.Result.Error, "not yet implemented")
		if ma.Result.Rule.Subject == "rtcp_passthrough" {
			assert.Contains(t, ma.Result.Error, "cross-leg")
			crossLegChecks++
		} else {
			localChecks++
		}
	}
	assert.Equal(t, 3, localChecks)   // ssrc_stable, rtcp_present, bidirectional
	assert.Equal(t, 1, crossLegChecks) // rtcp_passthrough
}
```

- [ ] **Step 2: Run test**

Run: `go test ./pkg/runner/ -run TestIntegration_MediaAndTLS -v`
Expected: PASS

- [ ] **Step 3: Run full suite**

Run: `go test ./... 2>&1 | tail -20`
Expected: All packages pass

- [ ] **Step 4: Commit**

```bash
git add pkg/runner/media_tls_integration_test.go
git commit -m "test: integration test for media collectors and TLS assertions"
```

---

## Task Summary

| Task | Description | Dependencies |
|------|-------------|--------------|
| 1 | RTP Observer interface + ObservingRTPSession | None |
| 2 | Recording path migration | Task 1 |
| 3 | Wire observer into Diago endpoint | Task 1, 2 |
| 4 | Media Collector implementation | Task 1 |
| 5 | Media check evaluation function | Task 4 |
| 6 | Runner media collector integration | Task 3, 4, 5 |
| 7 | TLS state capture on Diago | None |
| 8 | TLS assertion evaluator | None |
| 9 | Runner TLS dispatch | Task 7, 8 |
| 10 | TLS operator validation | Task 8 |
| 11 | Integration smoke test | Task 6, 9 |

**Parallel tracks:** Tasks 1-6 (media) and Tasks 7-10 (TLS) are independent until Task 11.
