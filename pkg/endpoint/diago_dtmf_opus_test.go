//go:build integration

package endpoint

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
)

// codecPair starts a plain UDP UAC and UAS with the given codec attribute
// and establishes a call; the UAS observes RTP through a collector.
func codecPair(t *testing.T, ctx context.Context, codec string) (uac, uas *Diago, collector *mediapkg.Collector) {
	t.Helper()
	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas = NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp", Codec: codec}))
	t.Cleanup(func() { _ = uas.Stop() })

	uac = NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp", Codec: codec}))
	t.Cleanup(func() { _ = uac.Stop() })

	collector = mediapkg.New("UAS")
	collector.Start()
	t.Cleanup(func() { collector.Stop() })
	uas.SetRTPObserver(collector)

	inviteAnswerAck(t, ctx, uac, uas)
	require.Eventually(t, uas.RTPReady, 2*time.Second, 10*time.Millisecond)
	// The recorder is the read path the runner uses; its reused packet
	// buffer is what once hid short telephone-event payloads behind the
	// length of the preceding G.711 packet. One reader only: a second
	// reader on the same session races diago's ReadRTPFromAddr.
	require.NoError(t, uas.RecordAudio(ctx, "/tmp/sipmaid-test-codec-rec.wav"))
	t.Cleanup(func() { _, _ = uas.StopRecording() })
	return uac, uas, collector
}

// TestDiagoSendDTMF: digits sent as RFC 4733 events arrive as one event per
// digit, in order, with the end bit, on the negotiated telephone-event
// payload type.
func TestDiagoSendDTMF(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	uac, _, collector := codecPair(t, ctx, "")

	// Audio first, then digits, as the runner orders them.
	require.NoError(t, uac.PlayAudio(ctx, "../../audio/tone-440.wav"))
	require.NoError(t, uac.SendDTMF(ctx, "1*#D"))
	require.Eventually(t, func() bool { return len(collector.Stats().DTMFEvents) >= 4 }, 3*time.Second, 20*time.Millisecond,
		"events seen: %d of 4", len(collector.Stats().DTMFEvents))

	stats := collector.Stats()
	assert.Equal(t, "1*#D", mediapkg.DTMFString(stats.DTMFEvents))
	for _, ev := range stats.DTMFEvents {
		assert.True(t, ev.EndOfEvent, "event %d ended", ev.Event)
		assert.Equal(t, uint16(800), ev.Duration, "five 20 ms updates")
		assert.Equal(t, uint8(101), ev.PayloadType)
	}
	assert.True(t, mediapkg.EvaluateDTMFDigits(stats, "1*#D").Passed)
	assert.False(t, mediapkg.EvaluateDTMFDigits(stats, "1234").Passed)

	assert.Error(t, uac.SendDTMF(ctx, "9x"), "a non-digit is refused")
}

// TestDiagoOpusPlayback: codec=opus offers opus (PT 96) first, and an Ogg
// Opus file plays as RTP with that payload type and a 960-sample step.
func TestDiagoOpusPlayback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	uac, uas, collector := codecPair(t, ctx, "opus")

	offer := string(uas.RemoteNegotiatedSDP())
	assert.Contains(t, offer, "a=rtpmap:96 opus/48000/2")
	assert.True(t, strings.Contains(offer, "m=audio") && strings.Contains(offer, " 96 101"), "opus first, telephone-event second: %s", offer)
	assert.NotContains(t, offer, "PCMU", "codec=opus narrows the offer")

	require.NoError(t, uac.PlayAudio(ctx, "../../audio/tone-1khz.opus"))
	require.Eventually(t, func() bool { return collector.Stats().PacketsRecv >= 45 }, 3*time.Second, 20*time.Millisecond,
		"50 Opus packets expected, got %d", collector.Stats().PacketsRecv)
	assert.Len(t, collector.Stats().SSRCRecv, 1, "one stream")
}

// TestDiagoOpusFileNeedsOpus: an .opus file on a G.711 call is refused
// instead of being sent with the wrong payload type.
func TestDiagoOpusFileNeedsOpus(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	uac, _, _ := codecPair(t, ctx, "pcmu")
	err := uac.PlayAudio(ctx, "../../audio/tone-1khz.opus")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "opus")
}
