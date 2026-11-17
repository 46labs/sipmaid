package audio

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/gotranspile/g722"
	"github.com/stretchr/testify/require"
)

// tonePCM returns frames 20 ms frames of a 880 Hz tone at the given peak,
// 8 kHz little-endian PCM16.
func tonePCM(frames int, peak float64) [][]byte {
	out := make([][]byte, frames)
	for f := range out {
		b := make([]byte, 320)
		for i := range 160 {
			n := f*160 + i
			binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(peak*math.Sin(2*math.Pi*880*float64(n)/8000)))) //nolint:gosec // PCM16 reinterprets the bits
		}
		out[f] = b
	}
	return out
}

func peakOf(pcm []int16) int {
	p := 0
	for _, s := range pcm {
		p = max(p, int(math.Abs(float64(s))))
	}
	return p
}

func TestG722RoundTrip(t *testing.T) {
	t.Parallel()
	enc, dec := NewG722Encoder(), NewG722Decoder()
	frame := make([]byte, 160)
	maxPeak := 0
	for i, pcm := range tonePCM(50, 6000) {
		n, err := enc.EncodeTo(frame, pcm)
		require.NoError(t, err)
		require.Equal(t, 160, n, "a 20 ms frame is 160 bytes")
		out := dec.Decode(frame[:n])
		require.Len(t, out, 160, "a frame decodes to 160 samples at 8 kHz")
		if i >= 5 {
			maxPeak = max(maxPeak, peakOf(out))
		}
	}
	require.InDelta(t, 6000, maxPeak, 300, "the tone keeps its level")
}

// A 16 kHz decoder, as a far end runs, reads the 8 kHz encoder's stream at
// the level it was coded.
func TestG722ReadsAtSixteenKilohertz(t *testing.T) {
	t.Parallel()
	enc := NewG722Encoder()
	var stream []byte
	frame := make([]byte, 160)
	for _, pcm := range tonePCM(50, 6000) {
		n, err := enc.EncodeTo(frame, pcm)
		require.NoError(t, err)
		stream = append(stream, frame[:n]...)
	}
	wide := g722.Decode(stream, g722.Rate64000, 0)
	require.Len(t, wide, 2*len(stream))
	require.InDelta(t, 6000, peakOf(wide[1600:]), 300)
}

// A decoder started mid-stream does not follow the encoder: its step size
// starts small where the encoder's has grown, so the first frame comes out
// far below the audio's level. A stream needs one decoder throughout.
func TestG722DecoderMidStream(t *testing.T) {
	t.Parallel()
	enc := NewG722Encoder()
	frames := tonePCM(60, 6000)
	coded := make([][]byte, len(frames))
	for i, pcm := range frames {
		coded[i] = make([]byte, 160)
		_, err := enc.EncodeTo(coded[i], pcm)
		require.NoError(t, err)
	}
	whole, late := NewG722Decoder(), NewG722Decoder()
	for i, c := range coded {
		cont := whole.Decode(c)
		if i < 30 {
			continue
		}
		fresh := late.Decode(c)
		if i == 30 {
			require.InDelta(t, 6000, peakOf(cont), 300, "the stream's decoder follows")
			require.Less(t, peakOf(fresh), 3000, "a decoder from the middle does not")
		}
	}
}

func TestG722EncodeShortDst(t *testing.T) {
	t.Parallel()
	_, err := NewG722Encoder().EncodeTo(make([]byte, 10), make([]byte, 320))
	require.Error(t, err)
}
