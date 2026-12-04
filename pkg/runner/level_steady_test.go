package runner

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/endpoint"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// TestLevelSteadyProperty: level_steady is judged from the step's collector
// and read from received RTP, so a step asserting only it gets a reader.
func TestLevelSteadyProperty(t *testing.T) {
	t.Parallel()
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": endpoint.NewMock("UAC")}, variables.New())
	c := mediapkg.New("UAC")
	c.Start()
	now := time.Now()
	frame := func(level byte) []byte {
		p := make([]byte, 160)
		for i := range p {
			p[i] = level ^ byte(i%2)*0x80 // a square wave on µ-law: one level per frame
		}
		return p
	}
	for i, level := range []byte{0x20, 0x20, 0x30, 0x20} {
		c.OnRTPRead(&rtp.Packet{Header: rtp.Header{PayloadType: 0, SSRC: 9, SequenceNumber: uint16(50 + i)}, Payload: frame(level)}, now.Add(time.Duration(i)*20*time.Millisecond)) //nolint:gosec // four packets
	}
	r.lastMediaCollectors = map[string]*mediapkg.Collector{"UAC": c}

	res := r.evaluateMediaPropertyForEndpoint("UAC", "level_steady", "0.2dB")
	assert.False(t, res.Passed)
	require.NotEmpty(t, res.Error)
	assert.Contains(t, res.Error, "seq 52 ssrc 9")
	assert.True(t, r.evaluateMediaPropertyForEndpoint("UAC", "level_steady", "20dB").Passed)

	assert.True(t, rtpProperty(types.MediaAssertRule{Participant: "UAC", Properties: map[string]string{"level_steady": "0.2dB"}}))
}
