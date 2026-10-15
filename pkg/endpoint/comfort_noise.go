package endpoint

import (
	"context"
	"math/rand"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"
)

// Cluster 5 #5: comfort-noise generation.
//
// When a scenario sets `%% @media.send_cn true`, controlled endpoints
// emit RFC 3389 Comfort Noise (RTP payload type 13) packets during
// silence windows — any time PlayAudio is not actively pushing audio.
//
// Design:
//
//   - Started by initRTP when d.cfg.SendCN is true.
//   - Stopped by Stop() which cancels d.cancel; CN goroutine selects
//     on ctx.Done. Stop() then waits on d.cnDone before tearing down
//     the RTP session.
//   - Per tick: acquires the call's sendMu, builds an rtp.Packet, and writes
//     directly via d.currentCall.rtpSess.Sess.WriteRTP (the underlying
//     MediaSession). PlayAudio holds the call's sendMu across its entire
//     write loop, so CN is starved during active playback and the
//     first audio frame is delayed by at most one in-flight CN
//     write — never dropped.
//
// Why bypass RTPPacketWriter / RTPSession.WriteRTP for CN:
//
//   diago v0.28.0 has a bug in (*RTPSession).WriteRTP — when the
//   packet's PayloadType is not in s.Sess.Codecs (which is the case
//   for CN PT 13 unless the SDP offer was extended), the function
//   returns at the "unknown media codec" error path WITHOUT
//   releasing s.rtcpMU. The next WriteRTP call then deadlocks
//   forever on the leaked mutex. See rtp_session.go:337-341 in
//   diago v0.28.0.
//
//   Writing through (*MediaSession).WriteRTP skips the broken stats
//   path and goes straight to the wire. The trade-off: CN packets
//   use their own SSRC + sequence + timestamp counters maintained
//   here, so they form a separate "stream" from the PlayAudio audio
//   stream. RFC 3389 allows this (CN can share SSRC or be on a
//   distinct one); for cluster-5 cert scope the receiver counts
//   CN-PT presence, not seq/ts continuity with audio.
//
//   A future cluster-5 sub-cycle (or a diago upgrade) will replace
//   this with a fully integrated single-stream CN. The plan
//   documents this as a known limitation.
//
// CN tick interval: 100 ms (sampleRateTS = 800 at 8 kHz).

const (
	cnPayloadType = 13 // RFC 3389
	// cnSampleRateTS is the RTP timestamp increment per CN packet.
	// Hardcoded to 800 (100 ms at 8 kHz) because cluster-5 cert scope
	// is G.711 narrowband. When cluster-5 sub-cycle #9 adds wideband
	// codec support, this must become `cnInterval * codec.SampleRate
	// / time.Second` and be re-derived per session.
	cnSampleRateTS = 800
	cnInterval     = 100 * time.Millisecond
	cnSilenceLevel = 0x7F // -127 dBov, RFC 3389 §3
)

// startCNLoopLocked spawns the comfort-noise generator goroutine if
// d.cfg.SendCN is true and the goroutine hasn't already been started.
// Caller must hold currentCall.mu.
func (d *Diago) startCNLoopLocked(ctx context.Context) {
	if !d.cfg.SendCN || d.cnDone != nil {
		return
	}
	d.cnDone = make(chan struct{})

	ssrc := rand.Uint32()
	seq := uint32(rand.Intn(0xFFFF))
	ts := rand.Uint32()
	payload := []byte{cnSilenceLevel}

	go func() {
		defer close(d.cnDone)
		ticker := time.NewTicker(cnInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !d.emitCN(ssrc, atomic.AddUint32(&seq, 1), atomic.AddUint32(&ts, cnSampleRateTS), payload) {
					return
				}
			}
		}
	}()
}

// emitCN sends one Comfort Noise packet. Returns false when the
// endpoint's RTP session is gone (post-Stop race) so the caller can
// exit the goroutine.
//
// Observer fan-out goes through buildRTPObserverLocked so any future
// observer slot added there (capture, metrics, etc.) flows here too —
// no manual duplication of the fan-out logic (codex round 7 M2).
func (d *Diago) emitCN(ssrc, seq, ts uint32, payload []byte) bool {
	rtpSess := d.currentCall.media.load().rtp
	d.currentCall.mu.Lock()
	composite := d.buildRTPObserverLocked()
	d.currentCall.mu.Unlock()
	if rtpSess == nil || rtpSess.Sess == nil {
		return false
	}

	pkt := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    cnPayloadType,
			SequenceNumber: uint16(seq),
			Timestamp:      ts,
			SSRC:           ssrc,
		},
		Payload: payload,
	}

	d.currentCall.sendMu.Lock()
	_ = rtpSess.Sess.WriteRTP(pkt)
	d.currentCall.sendMu.Unlock()

	if composite != nil {
		composite.OnRTPWrite(pkt, time.Now())
	}
	return true
}
