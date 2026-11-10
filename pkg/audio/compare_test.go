package audio

import (
	"encoding/binary"
	"math"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// generateSine creates a mono PCM16 sine wave at the given frequency.
func generateSine(freq float64, sampleRate int, duration float64) []int16 {
	n := int(float64(sampleRate) * duration)
	samples := make([]int16, n)
	for i := range n {
		t := float64(i) / float64(sampleRate)
		samples[i] = int16(math.Sin(2*math.Pi*freq*t) * 32000)
	}
	return samples
}

// addNoise adds random noise scaled by level to each sample.
func addNoise(samples []int16, level float64) []int16 {
	rng := rand.New(rand.NewSource(42))
	out := make([]int16, len(samples))
	for i, s := range samples {
		noise := (rng.Float64()*2 - 1) * level * 32000
		v := float64(s) + noise
		if v > 32767 {
			v = 32767
		} else if v < -32768 {
			v = -32768
		}
		out[i] = int16(v)
	}
	return out
}

// samplesToBytes converts int16 samples to little-endian PCM16 bytes.
func samplesToBytes(samples []int16) []byte {
	buf := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(s))
	}
	return buf
}

func TestCompareIdentical(t *testing.T) {
	t.Parallel()
	samples := generateSine(440, 8000, 1.0)
	a := samplesToBytes(samples)
	b := samplesToBytes(samples)

	score, err := ComparePCM(a, b, 8000)
	if err != nil {
		t.Fatal(err)
	}
	if score < 0.99 {
		t.Errorf("identical: got %f, want >= 0.99", score)
	}
}

func TestCompareDifferent(t *testing.T) {
	t.Parallel()
	sine := samplesToBytes(generateSine(440, 8000, 1.0))
	silence := make([]byte, len(sine))

	score, err := ComparePCM(sine, silence, 8000)
	if err != nil {
		t.Fatal(err)
	}
	if score > 0.1 {
		t.Errorf("sine vs silence: got %f, want <= 0.1", score)
	}
}

func TestCompareSimilar(t *testing.T) {
	t.Parallel()
	samples := generateSine(440, 8000, 1.0)
	noisy := addNoise(samples, 0.05)

	score, err := ComparePCM(samplesToBytes(samples), samplesToBytes(noisy), 8000)
	if err != nil {
		t.Fatal(err)
	}
	if score < 0.9 {
		t.Errorf("similar: got %f, want >= 0.9", score)
	}
}

func TestCompareDifferentFrequencies(t *testing.T) {
	t.Parallel()
	a := samplesToBytes(generateSine(440, 8000, 1.0))
	b := samplesToBytes(generateSine(1000, 8000, 1.0))

	score, err := ComparePCM(a, b, 8000)
	if err != nil {
		t.Fatal(err)
	}
	if score > 0.5 {
		t.Errorf("440Hz vs 1000Hz: got %f, want <= 0.5", score)
	}
}

func TestCompareLengthMismatch(t *testing.T) {
	t.Parallel()
	full := samplesToBytes(generateSine(440, 8000, 2.0))
	half := samplesToBytes(generateSine(440, 8000, 1.0))

	score, err := ComparePCM(full, half, 8000)
	if err != nil {
		t.Fatal(err)
	}
	// The overlapping portion is identical so correlation is high,
	// but length penalty should reduce the score somewhat.
	if score > 0.99 {
		t.Errorf("length mismatch should penalise: got %f", score)
	}
	if score < 0.5 {
		t.Errorf("length mismatch should still be similar: got %f", score)
	}
}

// A recording that runs past the reference, as when the far end sends
// comfort noise after it, scores by the reference's span.
func TestCompareLongerRecording(t *testing.T) {
	t.Parallel()
	ref := generateSine(440, 8000, 1.5)
	rec := append(slices.Clone(ref), generateSine(440, 8000, 1.3)...)
	for i := len(ref); i < len(rec); i++ {
		rec[i] /= 1000 // low-level noise floor
	}

	score, err := ComparePCM(samplesToBytes(ref), samplesToBytes(rec), 8000)
	if err != nil {
		t.Fatal(err)
	}
	if score < 0.99 {
		t.Errorf("longer recording: got %f, want >= 0.99", score)
	}
}

func TestCompareEmptyBuffers(t *testing.T) {
	t.Parallel()
	_, err := ComparePCM(nil, nil, 8000)
	if err == nil {
		t.Error("expected error for empty buffers")
	}
}

func TestCompareOddLength(t *testing.T) {
	t.Parallel()
	// Odd byte count should be rejected (PCM16 = 2 bytes per sample).
	a := make([]byte, 101)
	b := make([]byte, 101)

	_, err := ComparePCM(a, b, 8000)
	if err == nil {
		t.Error("expected error for odd byte length")
	}
}

func TestCompareWAVFiles(t *testing.T) {
	t.Parallel()
	wavPath := "../../audio/reference.wav"
	score, err := CompareWAVFiles(wavPath, wavPath, Playback{})
	if err != nil {
		t.Fatal(err)
	}
	if score < 0.99 {
		t.Errorf("self-compare WAV: got %f, want >= 0.99", score)
	}
}

func TestReadWAVPCM(t *testing.T) {
	t.Parallel()
	wavPath := "../../audio/reference.wav"
	data, rate, err := ReadWAVPCM(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	if rate != 8000 {
		t.Errorf("sample rate: got %d, want 8000", rate)
	}
	// 2 seconds at 8kHz mono 16-bit = 32000 bytes
	if len(data) != 32000 {
		t.Errorf("data length: got %d, want 32000", len(data))
	}
}

// TestPlaybackExpected: repeated plays recorded back to back, the window
// cutting the play it closes on and dropping any that would start after it.
func TestPlaybackExpected(t *testing.T) {
	t.Parallel()
	const rate = 1000
	ref := make([]byte, 2*1500) // 1.5s
	for i := range ref {
		ref[i] = byte(i)
	}
	sec := func(b []byte) float64 { return float64(len(b)/2) / rate }
	tests := []struct {
		name string
		p    Playback
		want float64
	}{
		{"zero is one play", Playback{}, 1.5},
		{"four plays, no window", Playback{Count: 4, Gap: time.Second}, 6},
		// Each send starts a frame (20 ms) in: the third play starts at 5.06 s.
		{"window cuts the third", Playback{Count: 4, Gap: time.Second, Window: 6 * time.Second}, 3.94},
		{"window inside the first", Playback{Count: 2, Window: time.Second}, 0.98},
		{"window ends in a gap", Playback{Count: 3, Gap: time.Second, Window: 2 * time.Second}, 1.5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := tt.p.Expected(ref, rate)
			assert.InDelta(t, tt.want, sec(got), 0.001)
			assert.Equal(t, ref[:min(len(ref), len(got))], got[:min(len(ref), len(got))], "starts with the reference")
		})
	}
}
