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
	n := min(len(recSamples), len(refSamples))
	if n == 0 {
		return 0, errors.New("no samples to compare")
	}

	// Normalized cross-correlation, best over lags up to half a second
	// either way, finds where the recording starts: it starts whenever the
	// first packet lands. The score then follows that lag frame by frame
	// (trackedScore), since a far end may drop or repeat a frame on the way.
	maxLag := min(sampleRate/2, n/2)
	_, silentRef, silentRec := bestCorrelation(refSamples[:n], recSamples[:n], 0)
	if silentRef && silentRec {
		// Both signals are silent — they match perfectly.
		return 1.0, nil
	}
	if silentRef || silentRec {
		// One signal is silent and the other is not — no similarity.
		return 0.0, nil
	}
	score := bestTrackedScore(refSamples, recSamples, maxLag)

	// Length penalty: if the recording covers less than 80% of the reference,
	// scale the score proportionally. A longer recording is not penalized:
	// the far end may keep sending after the reference (comfort noise), and
	// the score covers the reference's span only.
	if ratio := float64(len(recSamples)) / float64(len(refSamples)); ratio < 0.8 {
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

// bestTrackedScore is the best trackedScore over starts within maxLag of
// zero. A periodic sound matches a cycle away too, and the one lag that
// correlates best over the whole window can be one whose overlap leaves out
// a third of either side, so every 160-sample span of lags offers its best
// start and each is scored in full; ties go to more overlap, then to the
// smaller lag.
func bestTrackedScore(ref, rec []float64, maxLag int) float64 {
	refSq, recSq := prefixSquares(ref), prefixSquares(rec)
	n := len(ref)
	type candidate struct {
		lag, overlap int
		c            float64
	}
	cands := make([]candidate, 2*maxLag/candidateSpan+1)
	for j, num := range crossCorrelate(ref, rec, -maxLag, maxLag) {
		lag := j - maxLag
		k0, k1 := max(0, -lag), min(n, len(rec)-lag)
		if 2*(k1-k0) < min(n, len(rec)) {
			continue
		}
		a, b := refSq[k1]-refSq[k0], recSq[lag+k1]-recSq[lag+k0]
		if a <= 0 || b <= 0 {
			continue
		}
		c := num / math.Sqrt(a*b)
		if cand := &cands[j/candidateSpan]; cand.overlap == 0 || c > cand.c {
			*cand = candidate{lag, k1 - k0, c}
		}
	}
	const tie = 1e-6
	best, pick := -1.0, candidate{}
	for _, cand := range cands {
		if cand.overlap == 0 {
			continue
		}
		s := trackedScore(ref, rec, cand.lag)
		if s > best+tie || (s > best-tie && (cand.overlap > pick.overlap ||
			cand.overlap == pick.overlap && abs(cand.lag) < abs(pick.lag))) {
			best, pick = s, cand
		}
	}
	return best
}

// trackedScore correlates ref with rec from lag, following frame slips
// (trackedSums), over all of ref that rec spans at lag: ref audio no frame
// copies, missing, silent or replaced by a repeat, counts as silence.
func trackedScore(ref, rec []float64, lag int) float64 {
	ab, bb, _ := trackedSums(ref, rec, lag, 0, len(ref))
	var sab, sbb float64
	for i := range ab {
		sab, sbb = sab+ab[i], sbb+bb[i]
	}
	var saa float64
	for _, x := range ref[max(0, -lag):max(0, min(len(ref), len(rec)-lag))] {
		saa += x * x
	}
	if saa == 0 || sbb == 0 {
		return 0
	}
	return sab / math.Sqrt(saa*sbb)
}

// Playback is how a reference was played: Count times (0 means once), Gap
// apart, within Window (0 means unbounded). Burst is the number of frames
// that start each play after a gap and are sent back to back once that many
// frame times have passed; the comparison ignores it.
type Playback struct {
	Count       int
	Gap, Window time.Duration
	Burst       int
	// Late sends every Late-th frame of a play one frame late; 0 sends none late.
	Late int
	// Hold keeps the stream going after the last play, the file again from
	// its start and looping, until the call's next send, which continues it.
	Hold bool
}

// Expected is the plays of ref that fit the window, back to back.
func (p Playback) Expected(ref []byte, rate int) []byte {
	var out []byte
	for _, n := range p.plays(len(ref)/2, rate) {
		out = append(out, ref[:2*n]...)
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

	if p.Count > 1 {
		return ComparePlays(refData, recData, refRate, p)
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
			for ch := range numChannels {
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
			v = int16(min(max(s, -32768), 32767))
		case 24:
			// 24-bit samples are in [-8388608, 8388607]; scale to 16-bit.
			v = int16(min(max(s>>8, -32768), 32767))
		case 32:
			v = int16(min(max(s>>16, -32768), 32767))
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
	for i := range n {
		s := int16(binary.LittleEndian.Uint16(data[i*2:]))
		samples[i] = float64(s) / 32768.0
	}
	return samples
}
