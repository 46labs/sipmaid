//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
)

// dtmfPayload constructs an RFC 4733 telephone-event payload (4 bytes).
func dtmfPayload(event uint8, endOfEvent bool, volume uint8, duration uint16) []byte {
	var b1 byte
	if endOfEvent {
		b1 |= 0x80
	}
	b1 |= volume & 0x3F
	return []byte{
		event,
		b1,
		byte(duration >> 8),
		byte(duration & 0xff),
	}
}

// TestDiago_DTMF_DetectedThroughObserver verifies that a real diago
// UAC→UAS RTP path delivers PT=101 telephone-event packets through the
// observer chain to a media.Collector, which then reports them via
// Stats().DTMFEvents. This is the live-pipeline counterpart to the
// unit tests in pkg/media/dtmf_test.go — it proves that the heuristic
// detection wired into Collector.OnRTPRead fires when diago hands a
// real RFC 4733 packet up the stack.
//
// Codex round 5 finding M3.
func TestDiago_DTMF_DetectedThroughObserver(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	t.Cleanup(func() { _ = uas.Stop() })

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	t.Cleanup(func() { _ = uac.Stop() })

	// Establish a media session via INVITE/200/ACK.
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	time.Sleep(100 * time.Millisecond)

	// Wire the media.Collector as the UAS observer — the runner does
	// the same at media-step time.
	collector := mediapkg.New("UAS")
	collector.Start()
	t.Cleanup(func() { collector.Stop() })
	uas.SetRTPObserver(collector)

	// UAS-side read loop pumps inbound packets through the observer.
	go func() {
		for {
			buf := make([]byte, media.RTPBufSize)
			pkt := &rtp.Packet{}
			if _, err := uas.RtpReader().Reader().ReadRTP(buf, pkt); err != nil {
				return
			}
		}
	}()

	// UAC writes three RTP packets for one digit '5' at PT 101:
	//   start (E=0, duration=160), mid (E=0, duration=320), end (E=1, duration=480).
	// All three share the same RTP timestamp so the Collector aggregates
	// them into one DTMFEvent.
	const ssrc = uint32(0xCAFEBABE)
	const rtpTS = uint32(9000)
	durations := []uint16{160, 320, 480}
	for i, end := range []bool{false, false, true} {
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    101,
				SSRC:           ssrc,
				Timestamp:      rtpTS,
				SequenceNumber: uint16(1000 + i),
			},
			Payload: dtmfPayload(5, end, 10, durations[i]),
		}
		require.NoError(t, uac.RtpWriter().Writer().WriteRTP(pkt))
		time.Sleep(5 * time.Millisecond)
	}

	// Allow inbound RTP to drain through the UAS read loop.
	time.Sleep(200 * time.Millisecond)

	stats := collector.Stats()
	require.Len(t, stats.DTMFEvents, 1, "one digit must produce one aggregated event")
	ev := stats.DTMFEvents[0]
	assert.Equal(t, uint8(5), ev.Event)
	assert.True(t, ev.EndOfEvent, "EndOfEvent must latch after the final packet")
	assert.Equal(t, uint16(480), ev.Duration)
	assert.Equal(t, uint8(101), ev.PayloadType)
	assert.Equal(t, ssrc, ev.SSRC)
}

// TestDiago_DTMF_InterleavedWithUlaw verifies that DTMF detection on a
// real diago RTP pipeline coexists with ulaw audio frames on the same
// session: ulaw energy continues to accumulate AND DTMFEvents records
// the telephone-event digits. Codex round 6 F5.
func TestDiago_DTMF_InterleavedWithUlaw(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	t.Cleanup(func() { _ = uas.Stop() })

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	t.Cleanup(func() { _ = uac.Stop() })

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	time.Sleep(100 * time.Millisecond)

	collector := mediapkg.New("UAS")
	collector.Start()
	t.Cleanup(func() { collector.Stop() })
	uas.SetRTPObserver(collector)

	go func() {
		for {
			buf := make([]byte, media.RTPBufSize)
			pkt := &rtp.Packet{}
			if _, err := uas.RtpReader().Reader().ReadRTP(buf, pkt); err != nil {
				return
			}
		}
	}()

	// Pattern: 3 ulaw audio frames, then 3 DTMF packets for digit '7',
	// then 3 more ulaw frames. Sequence numbers are monotonic; the
	// digit's RTP timestamp is shared across its 3 packets so they
	// aggregate to one DTMFEvent.
	//
	// ulaw byte 0x3F decodes to -1980 (well above the bidirectional
	// energy threshold), so EnergyRecv > 0 confirms ulaw was decoded.
	ulawPayload := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = 0x3F
		}
		return b
	}

	const ssrc = uint32(0xFEEDFACE)
	seq := uint16(2000)
	rtpTS := uint32(8000)

	writeUlaw := func() {
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version: 2, PayloadType: 0, SSRC: ssrc,
				Timestamp: rtpTS, SequenceNumber: seq,
			},
			Payload: ulawPayload(160),
		}
		require.NoError(t, uac.RtpWriter().Writer().WriteRTP(pkt))
		seq++
		rtpTS += 160
		time.Sleep(5 * time.Millisecond)
	}

	writeDTMF := func(end bool, duration uint16) {
		var b1 byte
		if end {
			b1 |= 0x80
		}
		b1 |= 10 & 0x3F
		payload := []byte{7, b1, byte(duration >> 8), byte(duration & 0xff)}
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version: 2, PayloadType: 101, SSRC: ssrc,
				Timestamp: 99999, SequenceNumber: seq, // distinct, shared RTP ts for the digit
			},
			Payload: payload,
		}
		require.NoError(t, uac.RtpWriter().Writer().WriteRTP(pkt))
		seq++
		time.Sleep(5 * time.Millisecond)
	}

	for i := 0; i < 3; i++ {
		writeUlaw()
	}
	for i, end := range []bool{false, false, true} {
		writeDTMF(end, uint16(160*(i+1)))
	}
	for i := 0; i < 3; i++ {
		writeUlaw()
	}

	time.Sleep(200 * time.Millisecond)

	stats := collector.Stats()
	assert.Greater(t, stats.EnergyRecv, 0.0,
		"interleaved ulaw frames must drive non-zero EnergyRecv")
	require.Len(t, stats.DTMFEvents, 1,
		"three telephone-event packets sharing one RTP timestamp must aggregate to one DTMFEvent")
	ev := stats.DTMFEvents[0]
	assert.Equal(t, uint8(7), ev.Event)
	assert.True(t, ev.EndOfEvent)
	assert.Equal(t, uint16(480), ev.Duration)
}
