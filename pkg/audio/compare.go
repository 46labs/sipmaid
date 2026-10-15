// Package audio provides utilities for comparing PCM audio buffers.
package audio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"time"

	"github.com/go-audio/wav"
)

// ComparePCM computes normalized cross-correlation between two PCM16 audio
// buffers (mono, 16-bit, little-endian). Returns a similarity score in [0, 1].
//
// The algorithm:
//  1. Convert PCM16 bytes to float64 samples normalized to [-1, 1].
//  2. Use the shorter buffer length for comparison.
//  3. Compute normalized cross-correlation at zero lag.
//  4. Apply a length penalty when the recording is significantly shorter.
//  5. Clamp the result to [0, 1].
func ComparePCM(reference, recorded []byte, sampleRate int) (float64, error) {
	if len(reference) == 0 || len(recorded) == 0 {
		return 0, errors.New("audio buffers must not be empty")
	}
	if len(reference)%2 != 0 || len(recorded)%2 != 0 {
		return 0, errors.New("PCM16 buffers must have even byte length")
	}

	refSamples := pcm16ToFloat64(reference)
	recSamples := pcm16ToFloat64(recorded)

	// Use the shorter length for comparison.
	n := len(refSamples)
	if len(recSamples) < n {
		n = len(recSamples)
	}
	if n == 0 {
		return 0, errors.New("no samples to compare")
	}

	// Normalized cross-correlation, best over lags up to half a second
	// either way. A recording starts whenever the first packet lands and
	// loses packets along the way, so a pure tone compared at zero lag
	// alone would score by its phase offset, not by its content.
	maxLag := sampleRate / 2
	if maxLag > n/2 {
		maxLag = n / 2
	}
	score, silentRef, silentRec := bestCorrelation(refSamples[:n], recSamples[:n], maxLag)
	if silentRef && silentRec {
		// Both signals are silent — they match perfectly.
		return 1.0, nil
	}
	if silentRef || silentRec {
		// One signal is silent and the other is not — no similarity.
		return 0.0, nil
	}

	// Length penalty: if the recording covers less than 80% of the reference,
	// scale the score proportionally.
	ratio := float64(len(recSamples)) / float64(len(refSamples))
	if ratio > 1 {
		ratio = float64(len(refSamples)) / float64(len(recSamples))
	}
	if ratio < 0.8 {
		score *= ratio / 0.8
	}

	// Clamp to [0, 1].
	if score < 0 {
		score = 0
	}
	if score > 1 {
		score = 1
	}

	return score, nil
}

// bestCorrelation returns the highest normalized cross-correlation of a and
// b over lags in [-maxLag, maxLag], and whether either signal is silent.
// Each lag correlates the overlapping samples only.
func bestCorrelation(a, b []float64, maxLag int) (best float64, silentA, silentB bool) {
	var energyA, energyB float64
	for i := range a {
		energyA += a[i] * a[i]
		energyB += b[i] * b[i]
	}
	if energyA == 0 || energyB == 0 {
		return 0, energyA == 0, energyB == 0
	}
	n := len(a)
	best = -1
	for lag := -maxLag; lag <= maxLag; lag++ {
		var sumAB, sumAA, sumBB float64
		start, end := 0, n
		if lag > 0 {
			end = n - lag
		} else {
			start = -lag
		}
		for i := start; i < end; i++ {
			x, y := a[i], b[i+lag]
			sumAB += x * y
			sumAA += x * x
			sumBB += y * y
		}
		if denom := math.Sqrt(sumAA * sumBB); denom > 0 {
			if c := sumAB / denom; c > best {
				best = c
			}
		}
	}
	return best, false, false
}

// Playback is how a reference was played: Count times (0 means once), Gap
// apart, within Window (0 means unbounded). No RTP flows in a gap, so the
// far end records the plays back to back.
type Playback struct {
	Count       int
	Gap, Window time.Duration
}

// Expected is what the far end records of ref: each play that starts inside
// the window, the last cut where the window closes.
func (p Playback) Expected(ref []byte, rate int) []byte {
	samples := time.Duration(len(ref)/2) * time.Second / time.Duration(rate)
	var out []byte
	var t time.Duration
	for i := range max(p.Count, 1) {
		if i > 0 {
			t += p.Gap
		}
		play := ref
		if p.Window > 0 {
			left := p.Window - t
			if left <= 0 {
				break
			}
			if left < samples {
				play = ref[:2*int(left*time.Duration(rate)/time.Second)]
			}
		}
		out = append(out, play...)
		t += samples
	}
	return out
}

// CompareWAVFiles scores a recording against the reference as p played it,
// in [0, 1].
func CompareWAVFiles(referencePath, recordedPath string, p Playback) (float64, error) {
	refData, refRate, err := ReadWAVPCM(referencePath)
	if err != nil {
		return 0, fmt.Errorf("reading reference %s: %w", referencePath, err)
	}

	recData, recRate, err := ReadWAVPCM(recordedPath)
	if err != nil {
		return 0, fmt.Errorf("reading recorded %s: %w", recordedPath, err)
	}

	if refRate != recRate {
		return 0, fmt.Errorf("sample rate mismatch: reference=%d recorded=%d", refRate, recRate)
	}

	return ComparePCM(p.Expected(refData, refRate), recData, refRate)
}

// ReadWAVPCM reads a WAV file and returns raw PCM16 little-endian bytes and
// the sample rate. Multi-channel files are mixed down to mono.
func ReadWAVPCM(path string) ([]byte, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }()

	decoder := wav.NewDecoder(f)
	buf, err := decoder.FullPCMBuffer()
	if err != nil {
		return nil, 0, fmt.Errorf("decoding WAV %s: %w", path, err)
	}

	sampleRate := int(decoder.SampleRate)
	numChannels := int(decoder.NumChans)
	bitDepth := int(decoder.BitDepth)

	// Mix down to mono if needed.
	intSamples := buf.Data
	var monoSamples []int
	if numChannels > 1 {
		monoSamples = make([]int, len(intSamples)/numChannels)
		for i := range monoSamples {
			sum := 0
			for ch := 0; ch < numChannels; ch++ {
				sum += intSamples[i*numChannels+ch]
			}
			monoSamples[i] = sum / numChannels
		}
	} else {
		monoSamples = intSamples
	}

	// Convert to PCM16 little-endian bytes.
	// go-audio/wav returns samples scaled to the bit depth.
	// For 16-bit, values are already in [-32768, 32767].
	// For other bit depths, we need to rescale.
	pcmBytes := make([]byte, len(monoSamples)*2)
	for i, s := range monoSamples {
		var v int16
		switch bitDepth {
		case 16:
			v = int16(clampInt(s, -32768, 32767))
		case 24:
			// 24-bit samples are in [-8388608, 8388607]; scale to 16-bit.
			v = int16(clampInt(s>>8, -32768, 32767))
		case 32:
			v = int16(clampInt(s>>16, -32768, 32767))
		case 8:
			// 8-bit unsigned [0, 255] -> signed 16-bit.
			v = int16((s - 128) << 8)
		default:
			return nil, 0, fmt.Errorf("unsupported bit depth: %d", bitDepth)
		}
		binary.LittleEndian.PutUint16(pcmBytes[i*2:], uint16(v))
	}

	return pcmBytes, sampleRate, nil
}

// pcm16ToFloat64 converts little-endian PCM16 bytes to float64 samples
// normalized to [-1, 1].
func pcm16ToFloat64(data []byte) []float64 {
	n := len(data) / 2
	samples := make([]float64, n)
	for i := 0; i < n; i++ {
		s := int16(binary.LittleEndian.Uint16(data[i*2:]))
		samples[i] = float64(s) / 32768.0
	}
	return samples
}

// clampInt clamps v to [lo, hi].
func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
