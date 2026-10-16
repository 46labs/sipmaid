package media

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
)

func TestEvaluateOnset(t *testing.T) {
	t0 := time.Unix(100, 0)
	sent := Stats{FirstSoundSent: t0}
	heard := func(d time.Duration) Stats { return Stats{FirstSoundRecv: t0.Add(d)} }
	for _, tt := range []struct {
		name         string
		bound        string
		heard, peer  Stats
		pass, errMsg bool
	}{
		{"within", "100ms", heard(40 * time.Millisecond), sent, true, false},
		{"at the bound", "100ms", heard(100 * time.Millisecond), sent, true, false},
		{"clipped start", "100ms", heard(120 * time.Millisecond), sent, false, true},
		{"peer silent", "100ms", heard(0), Stats{}, false, true},
		{"nothing heard", "100ms", Stats{}, sent, false, true},
		{"bad bound", "soon", heard(0), sent, false, true},
		{"zero bound", "0s", heard(0), sent, false, true},
		{"stamps cross by microseconds", "100ms", heard(-200 * time.Microsecond), sent, true, false},
		{"heard before the peer sent", "100ms", heard(-30 * time.Millisecond), sent, false, true},
	} {
		res := EvaluateOnset(tt.bound, tt.heard, tt.peer)
		assert.Equal(t, tt.pass, res.Passed, tt.name)
		assert.Equal(t, tt.errMsg, res.Error != "", tt.name)
	}
}

// TestFirstSound: the first packet carrying sound is recorded each way;
// silence and telephone-events before it are not.
func TestFirstSound(t *testing.T) {
	c := New("UAC")
	c.Start()
	silence := &rtp.Packet{Header: rtp.Header{PayloadType: payloadTypeUlaw}, Payload: make([]byte, 160)}
	for i := range silence.Payload {
		silence.Payload[i] = 0xFF // µ-law zero
	}
	tone := &rtp.Packet{Header: rtp.Header{PayloadType: payloadTypeUlaw}, Payload: make([]byte, 160)}
	for i := range tone.Payload {
		tone.Payload[i] = byte(0x20 + i%16) // loud µ-law codes
	}
	t0 := time.Unix(100, 0)
	c.OnRTPRead(silence, t0)
	c.OnRTPRead(tone, t0.Add(20*time.Millisecond))
	c.OnRTPRead(tone, t0.Add(40*time.Millisecond))
	c.OnRTPWrite(silence, t0)
	c.OnRTPWrite(tone, t0.Add(60*time.Millisecond))
	s := c.Stats()
	assert.Equal(t, t0.Add(20*time.Millisecond), s.FirstSoundRecv)
	assert.Equal(t, t0.Add(60*time.Millisecond), s.FirstSoundSent)
	assert.True(t, New("X").Stats().FirstSoundRecv.IsZero())
}
