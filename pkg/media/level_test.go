package media

import (
	"math"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
)

func TestEvaluateLevelSteady(t *testing.T) {
	steady := Stats{LevelsRecv: []float64{-17.64, -17.65, -17.63, -17.64}}
	restarted := Stats{LevelsRecv: []float64{-18.10, -17.64, -17.65, -17.64}}
	for _, tt := range []struct {
		name         string
		bound        string
		s            Stats
		pass, errMsg bool
	}{
		{"steady tone", "0.2", steady, true, false},
		{"steady tone, bound in dB", "0.2dB", steady, true, false},
		{"a restarted first packet", "0.2", restarted, false, true},
		{"within a wider bound", "0.5dB", restarted, true, false},
		{"one packet", "0.2", Stats{LevelsRecv: []float64{-17.64}}, false, true},
		{"nothing heard", "0.2", Stats{}, false, true},
		{"bad bound", "flat", steady, false, true},
		{"zero bound", "0", steady, false, true},
	} {
		res := EvaluateLevelSteady(tt.bound, tt.s)
		assert.Equal(t, tt.pass, res.Passed, tt.name)
		assert.Equal(t, tt.errMsg, res.Error != "", tt.name)
	}
}

// TestCollectorLevels: each packet with sound in the first 200 ms records its
// level; silence and later packets do not.
func TestCollectorLevels(t *testing.T) {
	tone := func(amp float64) []int16 {
		pcm := make([]int16, 160)
		for i := range pcm {
			pcm[i] = int16(amp * math.Sin(2*math.Pi*1000*float64(i)/8000))
		}
		return pcm
	}
	c := New("TEAMS")
	c.Start()
	now := time.Now()
	pkt := &rtp.Packet{Header: rtp.Header{PayloadType: 9, SSRC: 1}, Payload: make([]byte, 160)}
	c.OnRTPReadAudio(pkt, tone(4300), now)
	c.OnRTPReadAudio(pkt, make([]int16, 160), now.Add(20*time.Millisecond))
	c.OnRTPReadAudio(pkt, tone(4300), now.Add(40*time.Millisecond))
	c.OnRTPReadAudio(pkt, tone(8000), now.Add(300*time.Millisecond))

	levels := c.Stats().LevelsRecv
	if assert.Len(t, levels, 2) {
		assert.InDelta(t, -17.64, levels[0], 0.02)
		assert.InDelta(t, levels[0], levels[1], 0.001)
	}
}
