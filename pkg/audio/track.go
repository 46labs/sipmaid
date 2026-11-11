package audio

import "math"

// A B2BUA that drops or repeats a whole frame and keeps its outbound RTP
// timestamps contiguous leaves the recorder no gap to fill: the recording
// skips or repeats 20 ms of the reference, and for a pure tone everything
// after it changes phase. Scored at one lag, one such slip in the middle of
// a play takes a 1.5 s tone from 1.0 to about 0.6, while the same slip near
// either edge is lost in the lag search. tracked follows the slip instead:
// each frame of the recording is matched at the lag of the frame before or
// whole frames either side of it.
const (
	// trackFrame is the frame a slip moves the recording by, 20 ms at 8 kHz.
	trackFrame = 160
	// trackReach is how many frames one frame may move from the one before.
	trackReach = 2
	// trackMargin is how much better another lag must match for a frame to
	// move to it, so a frame of ordinary audio stays where it is.
	trackMargin = 0.2
	// trackQuiet is the frame energy below which a frame keeps its lag.
	trackQuiet = 1e-6
	// trackExact is the frame correlation an anchor needs to be taken as
	// lined up to the sample.
	trackExact = 0.999
	// trackAnchors is how many frames the anchor is chosen from.
	trackAnchors = 10
	// trackRefine is how many frames from the anchor settle its lag.
	trackRefine = 8
)

// trackedSums correlates ref, from ref sample lo to hi, with rec read from
// lag: rec[lag+i] copies ref[i]. Frames sit on rec's own 20 ms grid. The
// frame that best matches at lag anchors the track; from it, each frame
// forward and then each frame backward may sit whole frames away from its
// neighbour where it matches clearly better, so a slip is crossed one frame
// at a time in either direction. A ref sample is scored once, against the
// first frame that copies it: a repeated frame adds nothing. It returns, per
// ref sample from lo, the products and rec squares, so a caller can sum
// them over any span; ref samples no frame copies stay zero there. end is
// the lag the track holds at its last frame, where what follows ref in rec
// starts.
func trackedSums(ref, rec []float64, lag, lo, hi int) (ab, bb []float64, end int) {
	ab, bb = make([]float64, hi-lo), make([]float64, hi-lo)
	scored := make([]bool, hi-lo)
	reach := trackReach * trackFrame
	first := max(0, (lo+lag-reach)/trackFrame)
	last := (min(len(rec), hi+lag+reach) - 1) / trackFrame
	frame := func(f int) (int, []float64) {
		s := f * trackFrame
		return s, rec[s:min(s+trackFrame, len(rec))]
	}
	// The anchor is the best of the first trackAnchors frames that land in
	// ref: the track crosses any slip from there in either direction.
	anchor, anchorC := -1, -2.0
	for f, seen := first, 0; f <= last && seen < trackAnchors && anchorC < trackExact; f++ {
		s, x := frame(f)
		if c, ok := frameCorr(ref, x, s, lag, lo, hi); ok {
			seen++
			if c > anchorC {
				anchor, anchorC = f, c
			}
		}
	}
	if anchor < 0 {
		return ab, bb, lag
	}
	// A caller's lag is the best of a span of starts by whole-window
	// correlation, which a slip can leave a few samples off; the track moves
	// in whole frames only, so the anchor settles it to the sample first.
	// One frame of a sound with several tones peaks a few samples either
	// side of the true alignment as well, so the lag is settled over
	// trackRefine frames from the anchor. A slip inside the play can leave
	// the caller's lag whole frames off too, where no start lines up the
	// whole play; the frames either side are searched only when those
	// samples do not line up, and taken only where they match clearly
	// better, so a periodic sound keeps the alignment nearest the caller's.
	s := anchor * trackFrame
	span := rec[s:min(s+trackRefine*trackFrame, len(rec))]
	settle := func(base int, best float64, from, to int) (int, float64) {
		lag := base
		for d := from; d <= to; d++ {
			if c, ok := frameCorr(ref, span, s, base+d, lo, hi); ok && c > best {
				best, lag = c, base+d
			}
		}
		return lag, best
	}
	if c, ok := frameCorr(ref, span, s, lag, lo, hi); !ok || c < trackExact {
		base := lag
		var best float64
		lag, best = settle(base, c, -trackFrame/2, trackFrame/2)
		if best < trackExact {
			far, farC := settle(base, best+trackMargin, -trackReach*trackFrame-trackFrame/2, trackReach*trackFrame+trackFrame/2)
			if farC > best+trackMargin {
				lag = far
			}
		}
	}
	step := func(f, cur int) int {
		s, x := frame(f)
		// A quiet frame keeps its lag and claims no ref samples, so the
		// frame after a pause can still copy them; ref audio no frame copies
		// counts as missing where the caller sums.
		if frameEnergy(x) <= trackQuiet {
			return cur
		}
		cur = bestFrameLag(ref, x, s, cur, lo, hi)
		for j, y := range x {
			r := s + j - cur
			if r < lo || r >= hi || scored[r-lo] {
				continue
			}
			scored[r-lo] = true
			ab[r-lo] = ref[r] * y
			bb[r-lo] = y * y
		}
		return cur
	}
	end = lag
	for f := anchor; f <= last; f++ {
		end = step(f, end)
	}
	for f, cur := anchor-1, lag; f >= first; f-- {
		cur = step(f, cur)
	}
	return ab, bb, end
}

// bestFrameLag is the lag, cur or whole frames either side, at which the
// frame of rec starting at s best matches ref within [lo, hi). Another lag
// replaces cur only when cur lands in ref and the other matches clearly
// better: a frame past either end of ref keeps cur, so the frames around a
// play cannot claim its samples.
func bestFrameLag(ref, frame []float64, s, cur, lo, hi int) int {
	curC, ok := frameCorr(ref, frame, s, cur, lo, hi)
	if !ok || curC >= 1-trackMargin {
		return cur
	}
	best, bestC := cur, curC+trackMargin
	for k := -trackReach; k <= trackReach; k++ {
		if k == 0 {
			continue
		}
		l := cur + k*trackFrame
		if c, ok := frameCorr(ref, frame, s, l, lo, hi); ok && c > bestC {
			best, bestC = l, c
		}
	}
	return best
}

// frameCorr is the normalized correlation of frame, at rec sample s, with
// ref read from lag, over the samples that land in [lo, hi); false when
// fewer than half of them do or either side is silent there.
func frameCorr(ref, frame []float64, s, lag, lo, hi int) (float64, bool) {
	var xy, xx, yy float64
	n := 0
	for j, y := range frame {
		r := s + j - lag
		if r < lo || r >= hi {
			continue
		}
		x := ref[r]
		xy, xx, yy = xy+x*y, xx+x*x, yy+y*y
		n++
	}
	if 2*n < len(frame) || xx == 0 || yy == 0 {
		return 0, false
	}
	return xy / math.Sqrt(xx*yy), true
}

func frameEnergy(x []float64) float64 {
	var e float64
	for _, v := range x {
		e += v * v
	}
	return e / float64(max(len(x), 1))
}
