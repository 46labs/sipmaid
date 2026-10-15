package media_test

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/media"
)

// tsPacket is one inbound PCMU packet at offset ms from t0.
type tsPacket struct {
	ssrc uint32
	seq  uint16
	ts   uint32
	ms   int
	pt   uint8
}

func feed(c *media.Collector, pkts []tsPacket) {
	t0 := time.Unix(1_700_000_000, 0)
	for _, p := range pkts {
		payload := ulawSilence(160)
		if p.pt == 101 {
			// RFC 4733 event: digit 5, end bit clear, volume 10, duration 160.
			payload = []byte{5, 10, 0, 160}
		}
		c.OnRTPRead(&rtp.Packet{
			Header:  rtp.Header{Version: 2, SSRC: p.ssrc, PayloadType: p.pt, SequenceNumber: p.seq, Timestamp: p.ts},
			Payload: payload,
		}, t0.Add(time.Duration(p.ms)*time.Millisecond))
	}
}

// stream returns n 20 ms PCMU packets of one SSRC starting at seq, ts, ms.
func stream(ssrc uint32, seq uint16, ts uint32, ms, n int) []tsPacket {
	out := make([]tsPacket, n)
	for i := range out {
		out[i] = tsPacket{ssrc: ssrc, seq: seq + uint16(i), ts: ts + uint32(i)*160, ms: ms + i*20}
	}
	return out
}

func evalTS(t *testing.T, pkts []tsPacket) (bool, string, []media.TimestampJump) {
	t.Helper()
	c := media.New("UAC")
	feed(c, pkts)
	s := c.Stats()
	r := media.EvaluateCheck("ts_monotonic", s)
	return r.Passed, r.Actual, s.TimestampJumps
}

func TestTSMonotonic_ContinuousStreamPasses(t *testing.T) {
	ok, actual, _ := evalTS(t, stream(1, 100, 5000, 0, 50))
	assert.True(t, ok, actual)
}

func TestTSMonotonic_SpliceInsideOneSSRCFails(t *testing.T) {
	// FreeSWITCH keeps its SSRC and sequence but writes the new source's
	// timestamps: the TL-20 capture jumped 1,188,908,873 ticks.
	pkts := append(stream(1, 100, 5000, 0, 10), stream(1, 110, 5000+9*160+1_188_908_873, 200, 10)...)
	ok, actual, jumps := evalTS(t, pkts)
	assert.False(t, ok)
	require.Len(t, jumps, 1)
	assert.Equal(t, uint16(110), jumps[0].Seq)
	assert.EqualValues(t, 1_188_908_873, jumps[0].Delta)
	assert.Contains(t, actual, "jumps=1")
}

func TestTSMonotonic_BackwardsFails(t *testing.T) {
	pkts := append(stream(1, 100, 900_000, 0, 10), stream(1, 110, 1_000, 200, 10)...)
	ok, _, jumps := evalTS(t, pkts)
	assert.False(t, ok)
	require.Len(t, jumps, 1)
	assert.Negative(t, jumps[0].Delta)
}

func TestTSMonotonic_SilenceGapAdvancingWithTimePasses(t *testing.T) {
	// 2 s of silence suppression: timestamps advance 16000 ticks with the
	// clock (RFC 3550 §5.1), sequence numbers do not.
	pkts := append(stream(1, 100, 5000, 0, 10), stream(1, 110, 5000+9*160+16000, 2180, 10)...)
	ok, actual, _ := evalTS(t, pkts)
	assert.True(t, ok, actual)
}

func TestTSMonotonic_NewSSRCIsNotAJump(t *testing.T) {
	// A source change that mints a new SSRC is what RFC 3550 §8 wants.
	pkts := append(stream(1, 100, 5000, 0, 10), stream(2, 7, 3_000_000_000, 200, 10)...)
	ok, actual, _ := evalTS(t, pkts)
	assert.True(t, ok, actual)
}

func TestTSMonotonic_TimestampWrapPasses(t *testing.T) {
	ok, actual, _ := evalTS(t, stream(1, 100, 0xFFFFFFFF-800, 0, 20))
	assert.True(t, ok, actual)
}

func TestTSMonotonic_ReorderAndLossAreNotJudged(t *testing.T) {
	pkts := stream(1, 100, 5000, 0, 10)
	pkts[4], pkts[5] = pkts[5], pkts[4]  // reordered
	pkts = append(pkts[:7], pkts[8:]...) // seq 107 lost
	ok, actual, _ := evalTS(t, pkts)
	assert.True(t, ok, actual)
}

func TestTSMonotonic_TelephoneEventIsSkipped(t *testing.T) {
	// The event packet carries its start timestamp, behind the audio.
	pkts := stream(1, 100, 5000, 0, 5)
	pkts = append(pkts, tsPacket{ssrc: 1, seq: 105, ts: 5000, ms: 100, pt: 101})
	pkts = append(pkts, stream(1, 106, 5000+6*160, 120, 5)...)
	ok, actual, _ := evalTS(t, pkts)
	assert.True(t, ok, actual)
}

func TestTSMonotonic_SpliceBetweenStepsFails(t *testing.T) {
	// The source changes while no media step runs (a transfer): the next
	// step's collector resumes the previous one's state and catches it.
	first := media.New("UAC")
	feed(first, stream(1, 100, 5000, 0, 10))
	second := media.New("UAC")
	second.ResumeTimestamps(first.Timestamps())
	feed(second, stream(1, 110, 5000+9*160+1_188_908_873, 4000, 10))
	r := media.EvaluateCheck("ts_monotonic", second.Stats())
	assert.False(t, r.Passed, r.Actual)
}

func TestTSMonotonic_SpliceAtALostPacketFails(t *testing.T) {
	// seq 110 is lost at the splice: 111 is still judged against 109.
	pkts := append(stream(1, 100, 5000, 0, 10), stream(1, 111, 999_000_000, 220, 10)...)
	ok, actual, jumps := evalTS(t, pkts)
	assert.False(t, ok, actual)
	require.Len(t, jumps, 1)
	assert.Equal(t, uint16(111), jumps[0].Seq)
}

func TestTSMonotonic_SpliceAfterUnreadBacklogFails(t *testing.T) {
	// 50 packets nobody observed between two steps, then a new base.
	first := media.New("UAC")
	feed(first, stream(1, 100, 5000, 0, 10))
	second := media.New("UAC")
	second.ResumeTimestamps(first.Timestamps())
	feed(second, stream(1, 160, 160, 3000, 10))
	r := media.EvaluateCheck("ts_monotonic", second.Stats())
	assert.False(t, r.Passed, r.Actual)
}

func TestTSMonotonic_EveryOtherPacketLostStillJudged(t *testing.T) {
	// Timestamps going backwards with every other packet lost.
	var pkts []tsPacket
	for i := 0; i < 10; i++ {
		pkts = append(pkts, tsPacket{ssrc: 1, seq: uint16(100 + 2*i), ts: uint32(50_000_000 - i*1_000_000), ms: i * 40})
	}
	ok, actual, _ := evalTS(t, pkts)
	assert.False(t, ok, actual)
}

func TestTSMonotonic_PCMUForwardSpliceWithinFortyThousandTicksFails(t *testing.T) {
	// 40,000 ticks is 5 s of PCMU, after 20 ms: under a 48 kHz bound it passed.
	pkts := append(stream(1, 100, 5000, 0, 10), stream(1, 110, 5000+9*160+40_000, 200, 10)...)
	ok, actual, _ := evalTS(t, pkts)
	assert.False(t, ok, actual)
}

func TestTSMonotonic_OnePacketJudgesNothing(t *testing.T) {
	ok, actual, _ := evalTS(t, stream(1, 100, 5000, 0, 1))
	assert.False(t, ok, actual)
	assert.Contains(t, actual, "pairs=0")
}

func TestSSRCContinues(t *testing.T) {
	first := media.New("UAC")
	feed(first, stream(1, 100, 5000, 0, 10))

	same := media.New("UAC")
	same.ResumeTimestamps(first.Timestamps())
	feed(same, stream(1, 110, 5000+10*160+8000, 1200, 10))
	r := media.EvaluateCheck("ssrc_continues", same.Stats())
	assert.True(t, r.Passed, r.Actual)
	r = media.EvaluateCheck("ts_monotonic", same.Stats())
	assert.True(t, r.Passed, r.Actual)

	// A new SSRC after the gap: nothing judged across it.
	fresh := media.New("UAC")
	fresh.ResumeTimestamps(first.Timestamps())
	feed(fresh, stream(2, 7, 160, 1200, 10))
	r = media.EvaluateCheck("ssrc_continues", fresh.Stats())
	assert.False(t, r.Passed, r.Actual)
}

func TestTSMonotonic_SeqRestartIsNotJudged(t *testing.T) {
	// A step beyond 3000 in sequence restarts the state.
	pkts := append(stream(1, 100, 5000, 0, 10), stream(1, 20000, 160, 200, 10)...)
	ok, actual, _ := evalTS(t, pkts)
	assert.True(t, ok, actual)
}

func TestTSMonotonic_NoPacketsFails(t *testing.T) {
	ok, actual, _ := evalTS(t, nil)
	assert.False(t, ok, actual)
}
