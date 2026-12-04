package media

import (
	"math"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/zaf/g711"
)

func levels(dbfs ...float64) Stats {
	var s Stats
	for i, l := range dbfs {
		s.LevelsRecv = append(s.LevelsRecv, PacketLevel{SSRC: 7, Seq: uint16(100 + i), DBFS: l}) //nolint:gosec // a handful of packets
	}
	return s
}

func TestEvaluateLevelSteady(t *testing.T) {
	t.Parallel()
	steady := levels(-17.64, -17.65, -17.63, -17.64)
	restarted := levels(-18.10, -17.64, -17.65, -17.64)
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
		{"a muted packet", "0.2", levels(-17.64, levelFloor, -17.64, -17.64), false, true},
		{"all silent", "0.2", levels(levelFloor, levelFloor, levelFloor), false, true},
		{"steady noise below sound", "0.2", levels(-69.24, -69.24, -69.24), false, true},
		{"a quiet tone above sound", "0.2", levels(-45, -45.01, -45), true, false},
		{"one packet", "0.2", levels(-17.64), false, true},
		{"nothing heard", "0.2", Stats{}, false, true},
		{"bad bound", "flat", steady, false, true},
		{"zero bound", "0", steady, false, true},
		{"NaN bound", "NaN", restarted, false, true},
		{"Inf bound", "+Inf", restarted, false, true},
	} {
		res := EvaluateLevelSteady(tt.bound, tt.s)
		assert.Equal(t, tt.pass, res.Passed, tt.name)
		assert.Equal(t, tt.errMsg, res.Error != "", tt.name)
	}
}

// The failure names the packet farthest from the first by its seq and SSRC.
func TestEvaluateLevelSteadyNamesThePacket(t *testing.T) {
	t.Parallel()
	res := EvaluateLevelSteady("0.2dB", levels(-17.64, -17.65, -18.10, -17.64))
	assert.Equal(t, "level spread 0.46 dB over 0.2 dB: first packet seq 100 ssrc 7 at -17.64 dBFS, seq 102 ssrc 7 at -18.10 dBFS", res.Error)
	assert.Equal(t, "packets=4 min=-18.10dBFS max=-17.64dBFS spread=0.46dB", res.Actual)
}

func TestParseLevelBound(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"0.2", "0.2dB", "0.2 dB", "0.2db", ".5", "1", "1.dB"} {
		_, err := ParseLevelBound(ok)
		assert.NoError(t, err, ok)
	}
	for _, bad := range []string{"", "dB", "0", "0dB", "-0.2", "NaN", "nan", "Inf", "+Inf", "0x1p-2", "1e1", "0.2dBFS", "flat"} {
		_, err := ParseLevelBound(bad)
		assert.Error(t, err, bad)
	}
}

func sine(amp float64) []int16 {
	pcm := make([]int16, 160)
	for i := range pcm {
		pcm[i] = int16(amp * math.Sin(2*math.Pi*1000*float64(i)/8000))
	}
	return pcm
}

// TestCollectorLevels: each audio packet in the first 200 ms records its
// level, silence at the floor; later packets and ones with no samples (a late
// G.722 packet) do not.
func TestCollectorLevels(t *testing.T) {
	t.Parallel()
	c := New("TEAMS")
	c.Start()
	now := time.Now()
	pkt := func(seq uint16) *rtp.Packet {
		return &rtp.Packet{Header: rtp.Header{PayloadType: 9, SSRC: 1, SequenceNumber: seq}, Payload: make([]byte, 160)}
	}
	c.OnRTPReadAudio(pkt(1), sine(4300), now)
	c.OnRTPReadAudio(pkt(2), make([]int16, 160), now.Add(20*time.Millisecond))
	c.OnRTPReadAudio(pkt(3), []int16{}, now.Add(30*time.Millisecond))
	c.OnRTPReadAudio(pkt(4), sine(4300), now.Add(40*time.Millisecond))
	c.OnRTPReadAudio(pkt(5), sine(8000), now.Add(300*time.Millisecond))

	got := c.Stats().LevelsRecv
	if assert.Len(t, got, 3) {
		assert.InDelta(t, -17.64, got[0].DBFS, 0.02)
		assert.Equal(t, PacketLevel{SSRC: 1, Seq: 2, DBFS: levelFloor}, got[1])
		assert.InDelta(t, got[0].DBFS, got[2].DBFS, 0.001)
		assert.Equal(t, uint16(4), got[2].Seq)
	}
}

// TestCollectorLevelsG711: on G.711 the collector decodes the payload itself;
// a 1 kHz tone keeps one level, and a frame muted among it fails the check.
func TestCollectorLevelsG711(t *testing.T) {
	t.Parallel()
	c := New("UAC")
	c.Start()
	now := time.Now()
	tone := sine(4300)
	payload := make([]byte, len(tone))
	for i, s := range tone {
		payload[i] = g711.EncodeUlawFrame(s)
	}
	muted := make([]byte, len(tone))
	for i := range muted {
		muted[i] = 0xFF // µ-law zero
	}
	for i := range 10 {
		p := payload
		if i == 4 {
			p = muted
		}
		c.OnRTPRead(&rtp.Packet{Header: rtp.Header{PayloadType: 0, SSRC: 1, SequenceNumber: uint16(i)}, Payload: p}, now.Add(time.Duration(i)*20*time.Millisecond)) //nolint:gosec // ten packets
	}
	s := c.Stats()
	if assert.Len(t, s.LevelsRecv, 10) {
		assert.InDelta(t, -17.64, s.LevelsRecv[0].DBFS, 0.1)
		assert.Equal(t, levelFloor, s.LevelsRecv[4].DBFS)
	}
	assert.False(t, EvaluateLevelSteady("0.2dB", s).Passed)
}

// TestCollectorLevelsSilence: a stream of silence, µ-law or A-law, is no
// steady tone.
func TestCollectorLevelsSilence(t *testing.T) {
	t.Parallel()
	for name, pt := range map[string]uint8{"ulaw": 0, "alaw": 8} {
		c := New("UAC")
		c.Start()
		silence := byte(0xFF)
		if pt == 8 {
			silence = 0xD5
		}
		payload := make([]byte, 160)
		for i := range payload {
			payload[i] = silence
		}
		now := time.Now()
		for i := range 10 {
			c.OnRTPRead(&rtp.Packet{Header: rtp.Header{PayloadType: pt, SSRC: 1, SequenceNumber: uint16(i)}, Payload: payload}, now.Add(time.Duration(i)*20*time.Millisecond)) //nolint:gosec // ten packets
		}
		res := EvaluateLevelSteady("0.2dB", c.Stats())
		assert.False(t, res.Passed, name)
		assert.Contains(t, res.Error, "no packet with sound", name)
	}
}

// TestCollectorLevelWindow: StartWindow moves the first-200 ms window to
// when media became ready; a packet before it, or 200 ms after it, is out.
func TestCollectorLevelWindow(t *testing.T) {
	t.Parallel()
	c := New("UAC")
	c.Start()
	pkt := func(seq uint16) *rtp.Packet {
		return &rtp.Packet{Header: rtp.Header{PayloadType: 9, SSRC: 1, SequenceNumber: seq}, Payload: make([]byte, 160)}
	}
	c.OnRTPReadAudio(pkt(1), sine(4300), time.Now()) // before media was ready
	time.Sleep(5 * time.Millisecond)
	c.StartWindow()
	ready := time.Now()
	c.OnRTPReadAudio(pkt(2), sine(4300), ready.Add(10*time.Millisecond))
	c.OnRTPReadAudio(pkt(3), sine(4300), ready.Add(190*time.Millisecond))
	c.OnRTPReadAudio(pkt(4), sine(4300), ready.Add(300*time.Millisecond))
	got := c.Stats().LevelsRecv
	if assert.Len(t, got, 2) {
		assert.Equal(t, uint16(2), got[0].Seq)
		assert.Equal(t, uint16(3), got[1].Seq)
	}
}
