package audio

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// slipped is tone as a far end records it after a B2BUA dropped or
// repeated whole 20 ms frames and kept its outbound RTP timestamps
// contiguous, so the recorder has no gap to fill: drop lists frames left
// out, repeat frames sent twice.
func slipped(tone []int16, drop, repeat []int) []int16 {
	const frame = 160
	var out []int16
	for f := 0; f*frame < len(tone); f++ {
		chunk := tone[f*frame : min((f+1)*frame, len(tone))]
		if slices.Contains(drop, f) {
			continue
		}
		out = append(out, chunk...)
		if slices.Contains(repeat, f) {
			out = append(out, chunk...)
		}
	}
	return out
}

// A frame slip shifts the phase of a pure tone for the rest of the
// recording. The score follows the slip; it does not depend on where in
// the window the slip lands.
func TestCompareFrameSlips(t *testing.T) {
	t.Parallel()
	for _, freq := range []float64{440, 880} {
		tone := generateSine(freq, playsRate, 1.5)
		ref := samplesToBytes(tone)
		lead := make([]int16, 480) // the recording starts a few frames early
		for _, tc := range []struct {
			name         string
			drop, repeat []int
		}{
			{name: "one frame dropped mid-tone", drop: []int{37}},
			{name: "one frame repeated mid-tone", repeat: []int{37}},
			{name: "one frame dropped near the start", drop: []int{5}},
			{name: "one frame dropped near the end", drop: []int{70}},
			{name: "three frames dropped", drop: []int{18, 37, 56}},
			{name: "a drop and a repeat", drop: []int{20}, repeat: []int{50}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				rec := append(append([]int16{}, lead...), slipped(tone, tc.drop, tc.repeat)...)
				got, err := ComparePCM(ref, samplesToBytes(rec), playsRate)
				require.NoError(t, err)
				assert.Greater(t, got, 0.95, "%v Hz", freq)

				plays := recordPlays(slipped(tone, tc.drop, tc.repeat), 2, func(int) int { return 160 })
				got, err = ComparePlays(ref, plays, playsRate, Playback{Count: 2})
				require.NoError(t, err)
				assert.Greater(t, got, 0.9, "%v Hz, two plays", freq)
			})
		}
	}
}

// A relay that drops or fills frames moves the rest of a back-to-back stream,
// and a seamless tone gives no play boundary to find again: each play is
// found where the one before ended as tracked, not where it would end
// without the slips.
func TestComparePlaysFollowSlipsAcrossPlays(t *testing.T) {
	t.Parallel()
	tone := generateSine(440, playsRate, 1.5)
	ref := samplesToBytes(tone)
	filled := func(play []int16, at ...int) []int16 {
		var out []int16
		for f := 0; f*160 < len(play); f++ {
			if slices.Contains(at, f) {
				out = append(out, make([]int16, 320)...) // two frames of silence
			}
			out = append(out, play[f*160:min((f+1)*160, len(play))]...)
		}
		return out
	}
	for _, tc := range []struct {
		name  string
		slip  func(play []int16) []int16
		floor float64
	}{
		{"60 ms dropped from each of ten plays", func(p []int16) []int16 { return slipped(p, []int{20, 40, 60}, nil) }, 0.9},
		{"40 ms of silence in each of ten plays", func(p []int16) []int16 { return filled(p, 30) }, 0.85},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := make([]int16, 0, 20*len(tone))
			for i := range 20 {
				play := tone
				if i >= 3 && i < 13 {
					play = tc.slip(tone)
				}
				rec = append(rec, play...)
			}
			got, err := ComparePlays(ref, samplesToBytes(rec), playsRate, Playback{Count: 20})
			require.NoError(t, err)
			assert.Greater(t, got, tc.floor)
		})
	}
}

// Reaching back for a play that starts early must not let the last play
// overlap the one before over a seamless tone and so cover audio missing from
// its own end, whatever pause the recorder left between them.
func TestComparePlaysMissingTailNotCoveredByOverlap(t *testing.T) {
	t.Parallel()
	tone := generateSine(440, playsRate, 1.5)
	for _, pause := range []int{0, 160, 320} {
		rec := append(append(append([]int16{}, tone...), make([]int16, pause)...), tone[:len(tone)-4000]...)
		got, err := ComparePlays(samplesToBytes(tone), samplesToBytes(rec), playsRate, Playback{Count: 2})
		require.NoError(t, err)
		assert.Less(t, got, 0.3, "pause %d, 500 ms of the last play missing", pause)
	}
}

// Following slips does not excuse audio that is missing or wrong.
func TestCompareFrameSlipsStillFail(t *testing.T) {
	t.Parallel()
	tone := generateSine(440, playsRate, 1.5)
	ref := samplesToBytes(tone)
	var drop []int
	for f := 0; f < 75; f += 3 {
		drop = append(drop, f) // a third of the frames
	}
	t.Run("a third of the frames dropped", func(t *testing.T) {
		t.Parallel()
		got, err := ComparePCM(ref, samplesToBytes(slipped(tone, drop, nil)), playsRate)
		require.NoError(t, err)
		assert.Less(t, got, 0.85)
	})
	t.Run("a third of the frames silent", func(t *testing.T) {
		t.Parallel()
		rec := append([]int16{}, tone...)
		for _, f := range drop {
			clear(rec[f*160 : (f+1)*160])
		}
		got, err := ComparePCM(ref, samplesToBytes(rec), playsRate)
		require.NoError(t, err)
		assert.Less(t, got, 0.85)
	})
	half := len(tone) / 2
	t.Run("the tone cuts out halfway", func(t *testing.T) {
		t.Parallel()
		rec := append(append([]int16{}, tone[:half]...), make([]int16, len(tone)-half)...)
		got, err := ComparePCM(ref, samplesToBytes(rec), playsRate)
		require.NoError(t, err)
		assert.Less(t, got, 0.9)
	})
	t.Run("the tone starts halfway", func(t *testing.T) {
		t.Parallel()
		rec := append(make([]int16, half), tone[half:]...)
		got, err := ComparePCM(ref, samplesToBytes(rec), playsRate)
		require.NoError(t, err)
		assert.Less(t, got, 0.9)
	})
	t.Run("one frame looped", func(t *testing.T) {
		t.Parallel()
		var rec []int16
		for len(rec) < len(tone) {
			rec = append(rec, tone[:160]...)
		}
		got, err := ComparePCM(ref, samplesToBytes(rec), playsRate)
		require.NoError(t, err)
		assert.Less(t, got, 0.3)
	})
	t.Run("another tone", func(t *testing.T) {
		t.Parallel()
		got, err := ComparePCM(ref, samplesToBytes(generateSine(880, playsRate, 1.5)), playsRate)
		require.NoError(t, err)
		assert.Less(t, got, 0.3)
	})
	t.Run("the second half another tone", func(t *testing.T) {
		t.Parallel()
		rec := append(append([]int16{}, tone[:6000]...), generateSine(880, playsRate, 0.75)...)
		got, err := ComparePCM(ref, samplesToBytes(rec), playsRate)
		require.NoError(t, err)
		assert.Less(t, got, 0.8)
	})
}

// A far end that generates the tone itself, as a media server's dial tone,
// starts at its own phase and a few frames into the recording; following
// slips must not cost it anything against the reference file.
func TestCompareGeneratedTone(t *testing.T) {
	t.Parallel()
	dial := func(seconds, phase float64) []int16 {
		n := int(playsRate * seconds)
		out := make([]int16, n)
		for i := range n {
			t := float64(i)/playsRate + phase
			out[i] = int16(8000 * (math.Sin(2*math.Pi*350*t) + math.Sin(2*math.Pi*440*t)) / 2)
		}
		return out
	}
	ref := samplesToBytes(dial(4, 0))
	for _, phase := range []float64{0, 0.0013, 0.37} {
		for _, lead := range []int{0, 480, 1000} {
			t.Run(fmt.Sprintf("phase %v lead %d", phase, lead), func(t *testing.T) {
				t.Parallel()
				rec := samplesToBytes(append(make([]int16, lead), dial(4.2, phase)...))
				got, err := ComparePlays(ref, rec, playsRate, Playback{Count: 3, Window: 4 * time.Second})
				require.NoError(t, err)
				assert.Greater(t, got, 0.99)
				got, err = ComparePCM(ref, rec, playsRate)
				require.NoError(t, err)
				assert.Greater(t, got, 0.99, "one play")
			})
		}
	}
}

// A B2BUA that fills two frames with silence and loses the one between moves
// the rest of a sweep a frame later. No start lines up the whole play, so
// the lag the search picks can be a frame or two off where the track starts;
// it is still the same play, scored as the 40 ms it lost.
func TestComparePlaysSweepFilledAndSlipped(t *testing.T) {
	t.Parallel()
	const n = 12000
	sweep := make([]int16, n)
	for i := range sweep {
		ts := float64(i) / playsRate
		phase := 2 * math.Pi * (300*ts + (3400-300)/(2*1.5)*ts*ts)
		sweep[i] = int16(19660 * math.Sin(phase))
	}
	ref := samplesToBytes(sweep)
	for _, at := range []int{3, 28, 50} {
		t.Run(fmt.Sprintf("frames %d to %d", at, at+1), func(t *testing.T) {
			t.Parallel()
			// The far end hears a frame of silence first, as a call's media starts.
			rec := make([]int16, 160)
			for i := range 3 {
				play := sweep
				if i == 0 {
					play = append(append(append([]int16{}, sweep[:at*160]...), make([]int16, 320)...), sweep[(at+1)*160:]...)
				}
				rec = append(rec, play...)
			}
			got, err := ComparePlays(ref, samplesToBytes(rec), playsRate, Playback{Count: 3, Window: 4500 * time.Millisecond})
			require.NoError(t, err)
			assert.Greater(t, got, 0.9)
		})
	}
}

// An echo two frames later moves the anchor only where it matches
// trackMargin better than the sound: at 1.2 times the level it is about
// 0.13 better, at 3 times about 0.6.
func TestAnchorLagMovesOnlyOnClearMatch(t *testing.T) {
	t.Parallel()
	const echo = 2 * trackFrame
	for _, tc := range []struct {
		name  string
		level float64
		want  int
	}{
		{"close match keeps the lag", 1.2, 0},
		{"clear match moves", 3, echo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewSource(3))
			src := make([]float64, trackRefine*trackFrame+echo)
			for i := range src {
				src[i] = rng.NormFloat64()
			}
			ref, span := src[echo:], make([]float64, trackRefine*trackFrame)
			for i := range span {
				span[i] = src[i+echo] + tc.level*src[i]
			}
			assert.Equal(t, tc.want, anchorLag(ref, span, 0, 0, 0, len(ref)))
		})
	}
}
