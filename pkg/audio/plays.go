package audio

import (
	"cmp"
	"math"
	"math/cmplx"
	"slices"
	"time"

	"gonum.org/v1/gonum/dsp/fourier"
)

// Search bounds: the first play within half a second of the recording's start,
// each later one from a few frames before where the previous ended, as
// tracked, to its pause and a slack after: a relay that drops or fills frames
// moves the rest of the stream either way. The reach back is short, as a play
// that may overlap the one before could cover audio missing from its own end.
const (
	firstSlack   = 500 * time.Millisecond
	backSlack    = 60 * time.Millisecond
	forwardSlack = 500 * time.Millisecond
	// maxGapFill is the longest pause the recorder fills with silence; it drops a longer one.
	maxGapFill = time.Second
	// sendFrame is the frame a send waits before its first packet.
	sendFrame = 20 * time.Millisecond
	minPlay   = 200 * time.Millisecond
	block     = 250 * time.Millisecond
	// candidateSpan is the slice of starts, in samples, that offers one candidate.
	candidateSpan = 160
	// playShortlist is how many starts, best at one lag, are tracked.
	playShortlist = 2
)

// ComparePlays scores a recording of ref played p.Count times in [0, 1]: each play
// is found on its own and scores its lowest block, and the recording its lowest play.
func ComparePlays(ref, rec []byte, rate int, p Playback) (float64, error) {
	refS, recS := pcm16ToFloat64(ref), pcm16ToFloat64(rec)
	refSq, recSq := prefixSquares(refS), prefixSquares(recS)
	lengths := p.plays(len(refS), rate)
	if len(lengths) == 0 || len(recS) == 0 || refSq[len(refS)] == 0 {
		return ComparePCM(p.Expected(ref, rate), rec, rate)
	}
	samples := func(d time.Duration) int { return int(d * time.Duration(rate) / time.Second) }
	// Back to back the repeats are one stream; with a gap each send starts a frame in.
	pause := time.Duration(0)
	if p.Gap > 0 {
		pause = p.Gap + sendFrame
	}
	span, gap := samples(min(pause, maxGapFill)), 0
	if pause <= maxGapFill {
		gap = span
	}

	score, end := 1.0, 0
	for i, n := range lengths {
		// At most a quarter of a play may overlap the one before, and a fifth
		// of it be missing at the recording's edges, so each play is covered.
		lo, hi, want := end-min(samples(backSlack), n/4), end+span+samples(forwardSlack), end+gap
		var allow edges
		if i == 0 {
			lo, hi, want = -samples(firstSlack), samples(firstSlack), 0
			allow.head = min(samples(firstSlack), n/5)
		}
		if i == len(lengths)-1 {
			allow.tail = min(samples(forwardSlack), n/5)
		}
		s, next := bestPlay(refS[:n], recS, refSq, recSq, lo, hi, want, samples(block), allow)
		score = min(score, s)
		end = next
	}
	return score, nil
}

// plays are the lengths in samples of the plays that start inside the window,
// the last cut where it closes; a later play cut below minPlay is left out.
func (p Playback) plays(refLen, rate int) []int {
	samples := time.Duration(refLen) * time.Second / time.Duration(rate)
	var out []int
	var t time.Duration
	for i := range max(p.Count, 1) {
		if i > 0 {
			t += p.Gap
		}
		if i == 0 || p.Gap > 0 {
			t += sendFrame
		}
		d := samples
		if p.Window > 0 {
			left := p.Window - t
			if left <= 0 {
				break
			}
			d = min(d, left)
		}
		if i == 0 || d >= minPlay || d == samples {
			out = append(out, int(d*time.Duration(rate)/time.Second))
		}
		t += samples
	}
	return out
}

// edges are the samples a play may miss from the recording: the head of the first, the tail of the last.
type edges struct{ head, tail int }

// bestPlay scores the start in [lo, hi] whose blocks best match ref, ties to
// more overlap then nearer want: a periodic sound matches a cycle or a repeat
// away too. next is where the play ends in rec as its track followed it.
func bestPlay(ref, rec, refSq, recSq []float64, lo, hi, want, blockLen int, allow edges) (score float64, next int) {
	type candidate struct {
		lag, overlap int
		c            float64
	}
	n := len(ref)
	if refSq[n] == 0 {
		// A silent slice, as a window may cut a play to: compare it as silence where it should start.
		s, end := blocksScore(ref, rec, want, blockLen, allow)
		return s, end + n
	}
	cands := make([]candidate, (hi-lo)/candidateSpan+1)
	for j, num := range crossCorrelate(ref, rec, lo, hi) {
		lag := lo + j
		k0, k1 := max(0, -lag), min(n, len(rec)-lag)
		if 2*(k1-k0) < n {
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
	// Following frame slips (blocksScore) costs a track per start, so the
	// starts that score best at one lag (fixedBlocksScore) and the one
	// nearest want are the ones tracked: a slip can push the true start down
	// the fixed ranking, but it stays nearest want.
	var shortlist []candidate
	near := -1
	for _, cand := range cands {
		if cand.overlap == 0 {
			continue
		}
		cand.c = fixedBlocksScore(ref, rec, cand.lag, blockLen, allow)
		shortlist = append(shortlist, cand)
		if near < 0 || abs(cand.lag-want) < abs(shortlist[near].lag-want) {
			near = len(shortlist) - 1
		}
	}
	if near >= 0 {
		nearest := shortlist[near]
		slices.SortStableFunc(shortlist, func(a, b candidate) int { return cmp.Compare(b.c, a.c) })
		shortlist = append(shortlist[:min(playShortlist, len(shortlist))], nearest)
	}
	const tie = 1e-6
	pick, best, end := candidate{lag: lo}, -1.0, lo
	for _, cand := range shortlist {
		s, e := blocksScore(ref, rec, cand.lag, blockLen, allow)
		better := s > best+tie || (s > best-tie &&
			(cand.overlap > pick.overlap || cand.overlap == pick.overlap && abs(cand.lag-want) < abs(pick.lag-want)))
		if better {
			pick, best, end = cand, s, e
		}
	}
	return max(best, 0), end + n
}

// blocksScore is the lowest block correlation of ref against rec from lag,
// following frame slips (trackedSums), and the lag the track ends on;
// silence on both sides matches, and a play missing more than allow from the
// recording scores 0.
func blocksScore(ref, rec []float64, lag, size int, allow edges) (float64, int) {
	if max(0, -lag) > allow.head || max(0, lag+len(ref)-len(rec)) > allow.tail {
		return 0, lag
	}
	abs, bbs, tracked := trackedSums(ref, rec, lag, 0, len(ref))
	score := 1.0
	for k := 0; k < len(ref); k += size {
		end := min(k+size, len(ref))
		if len(ref)-end < size/2 {
			end = len(ref)
		}
		var ab, aa, bb float64
		for i := max(k, -lag); i < min(end, len(rec)-lag); i++ {
			ab, aa, bb = ab+abs[i], aa+ref[i]*ref[i], bb+bbs[i]
		}
		switch {
		case aa > 0 && bb > 0:
			score = min(score, ab/math.Sqrt(aa*bb))
		case aa > 0 || bb > 0:
			score = 0
		}
		if end == len(ref) {
			break
		}
	}
	return score, tracked
}

// fixedBlocksScore is blocksScore at lag alone, without following slips:
// cheap, for ranking starts.
func fixedBlocksScore(ref, rec []float64, lag, size int, allow edges) float64 {
	if max(0, -lag) > allow.head || max(0, lag+len(ref)-len(rec)) > allow.tail {
		return 0
	}
	score := 1.0
	for k := 0; k < len(ref); k += size {
		end := min(k+size, len(ref))
		if len(ref)-end < size/2 {
			end = len(ref)
		}
		var ab, aa, bb float64
		for i := max(k, -lag); i < min(end, len(rec)-lag); i++ {
			x, y := ref[i], rec[lag+i]
			ab, aa, bb = ab+x*y, aa+x*x, bb+y*y
		}
		switch {
		case aa > 0 && bb > 0:
			score = min(score, ab/math.Sqrt(aa*bb))
		case aa > 0 || bb > 0:
			score = 0
		}
		if end == len(ref) {
			break
		}
	}
	return score
}

// crossCorrelate is, for each lag in [lo, hi], the sum of ref[k]*rec[lag+k] with rec zero outside it, by FFT.
func crossCorrelate(ref, rec []float64, lo, hi int) []float64 {
	span := hi - lo + 1
	size := 1
	for size < span+2*len(ref) {
		size <<= 1
	}
	seg, pat := make([]float64, size), make([]float64, size)
	for i := range span + len(ref) - 1 {
		if j := lo + i; j >= 0 && j < len(rec) {
			seg[i] = rec[j]
		}
	}
	copy(pat, ref)
	fft := fourier.NewFFT(size)
	s, r := fft.Coefficients(nil, seg), fft.Coefficients(nil, pat)
	for i := range s {
		s[i] *= cmplx.Conj(r[i])
	}
	full := fft.Sequence(nil, s)
	out := make([]float64, span)
	for j := range out {
		out[j] = full[j] / float64(size)
	}
	return out
}

// prefixSquares is the running sum of squares: out[i] is the sum of x[:i]*x[:i].
func prefixSquares(x []float64) []float64 {
	out := make([]float64, len(x)+1)
	for i, v := range x {
		out[i+1] = out[i] + v*v
	}
	return out
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
