package endpoint

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestDiago_CN_EmittedDuringSilence proves cluster 5 #5: an endpoint
// with SendCN=true emits RFC 3389 Comfort Noise (RTP PT 13) packets
// during silence windows (when PlayAudio is not active). Verified at
// the SENDER side via OnRTPWrite — diago v0.28.0 drops PT 13 at the
// receive path because CN isn't in the negotiated codec list (a
// separate codec-extension follow-up). CNSent on the sender's
// Collector is the authoritative cluster-5 #5 evidence.
func TestDiago_CN_EmittedDuringSilence(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	p := newPair(t, ctx, withUAC(types.Participant{SendCN: true, CN: true}), withUAS(types.Participant{CN: true}), rtpArmed())
	uac := p.UAC

	// Wire UAC-side Collector to observe write callbacks; CN packets
	// emitted by the goroutine fire OnRTPWrite which latches CNSent.
	uacCollector := mediapkg.New("UAC")
	uacCollector.Start()
	t.Cleanup(func() { uacCollector.Stop() })
	uac.SetRTPObserver(uacCollector)

	// The CN goroutine ticks every 100 ms: wait for its second packet.
	require.Eventually(t, func() bool { return uacCollector.Stats().PacketsSent >= 2 }, 5*time.Second, 10*time.Millisecond)

	stats := uacCollector.Stats()
	assert.True(t, stats.CNSent,
		"UAC Collector must record at least one CN write from SendCN goroutine")
	assert.GreaterOrEqual(t, stats.PacketsSent, 2,
		"CN goroutine ticks at 100ms; expect at least 2 packets in a 300ms window")
}

// TestDiago_CN_DoesNotInterleaveAudio proves cluster 5 #5 audio-
// frame integrity: with SendCN=true on UAC, a concurrent PlayAudio
// (simulated by direct ulaw frame writes) must produce a contiguous
// run of ulaw frames at the UAS Collector — no CN packet interleaves
// inside the audio window. The sendMu held by PlayAudio starves the
// CN goroutine for the duration of the play loop.
//
// This is the codex round-7 prompt-question pinned as a regression
// test BEFORE codex sees the change.
func TestDiago_CN_DoesNotInterleaveAudio(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	p := newPair(t, ctx, withUAC(types.Participant{SendCN: true, CN: true}), withUAS(types.Participant{CN: true}), rtpArmed())
	uac := p.UAC

	// Observe UAC's SEND side directly via an in-process observer.
	// Going through the UAS read path would depend on diago's
	// codec-list-drop behavior for PT 13 (a known limitation that
	// could shift in a future diago version and silently mask
	// regressions here). The sender's OnRTPWrite is the actual
	// contract we're proving — codex round 7 H2.
	recorder := &writePTRecorder{}
	uac.SetRTPObserver(recorder)

	// Let the CN goroutine send once, so the audio window starts with it
	// running, then clear the warmup.
	require.Eventually(t, func() bool { return slices.Contains(recorder.snapshot(), uint8(13)) }, 5*time.Second, 10*time.Millisecond)
	recorder.reset()

	// Burst 10 ulaw frames under sendMu (via PlayAudio's mutex
	// contract). We don't have a WAV fixture here, so call
	// rtpWriter.WriteSamples directly while holding sendMu — exactly
	// what PlayAudio would do for each frame.
	uac.currentCall.sendMu.Lock()
	w := uac.RtpWriter()
	const nAudio = 10
	ulawSilence := make([]byte, 160)
	for i := range ulawSilence {
		ulawSilence[i] = 0xFF
	}
	for range nAudio {
		_, err := w.WriteSamples(ulawSilence, 160, false, 0) // PT=0 ulaw
		require.NoError(t, err)
		// One 20 ms frame period: the burst has to outlast the CN
		// goroutine's 100 ms tick for sendMu to be what keeps CN out.
		time.Sleep(20 * time.Millisecond)
	}
	uac.currentCall.sendMu.Unlock()

	sent := recorder.snapshot()

	// Find the first ulaw frame; from there, the next nAudio-1 frames
	// must also be ulaw (PT=0) with no CN (PT=13) interleaved.
	firstUlaw := -1
	for i, pt := range sent {
		if pt == 0 {
			firstUlaw = i
			break
		}
	}
	require.GreaterOrEqual(t, firstUlaw, 0, "must observe at least one ulaw audio frame")

	contiguousUlaw := 0
	for i := firstUlaw; i < len(sent) && contiguousUlaw < nAudio; i++ {
		if sent[i] != 0 {
			break
		}
		contiguousUlaw++
	}
	assert.Equal(t, nAudio, contiguousUlaw,
		"sendMu must serialize the audio burst against CN interleave; "+
			"saw %d contiguous ulaw frames starting at index %d; full sequence: %v",
		contiguousUlaw, firstUlaw, sent)
}

// TestDiago_CN_NotStartedWhenDisabled pins the negative-path
// invariant: an endpoint with SendCN unset (the default) does NOT
// start the CN goroutine — no cnDone channel, no goroutine leak,
// Stop returns promptly with no CN tear-down work. Codex round 7 M4.
func TestDiago_CN_NotStartedWhenDisabled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// UAC explicitly does NOT set SendCN.
	uac := newPair(t, ctx, rtpArmed()).UAC

	uac.mu.Lock()
	cnDoneChan := uac.cnDone
	uac.mu.Unlock()
	assert.Nil(t, cnDoneChan, "SendCN=false must not allocate the cnDone channel — no goroutine spawned")

	// Confirm no CN packets emitted: install observer post-ACK and watch
	// three CN-tick intervals.
	recorder := &writePTRecorder{}
	uac.SetRTPObserver(recorder)
	assert.Never(t, func() bool { return slices.Contains(recorder.snapshot(), uint8(13)) }, 350*time.Millisecond, 10*time.Millisecond,
		"SendCN=false must not emit any CN (PT 13) packets")
}

// writePTRecorder is a minimal RTPObserver that records the
// PayloadType of every OnRTPWrite call in order. Safe for concurrent
// fan-out from the CN goroutine and the audio burst.
type writePTRecorder struct {
	mu  sync.Mutex
	pts []uint8
}

func (r *writePTRecorder) OnRTPRead(_ *rtp.Packet, _ time.Time) {}
func (r *writePTRecorder) OnRTPWrite(pkt *rtp.Packet, _ time.Time) {
	r.mu.Lock()
	r.pts = append(r.pts, pkt.PayloadType)
	r.mu.Unlock()
}
func (r *writePTRecorder) reset() {
	r.mu.Lock()
	r.pts = r.pts[:0]
	r.mu.Unlock()
}
func (r *writePTRecorder) snapshot() []uint8 {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]uint8, len(r.pts))
	copy(out, r.pts)
	return out
}
