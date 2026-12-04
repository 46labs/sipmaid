package media

import (
	"fmt"
	"math"
	"regexp"
	"strconv"

	"github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
)

// PacketLevel is a received audio packet's level, and its SSRC and sequence
// number.
type PacketLevel struct {
	SSRC uint32
	Seq  uint16
	DBFS float64
}

// levelFloor is the level of a silent packet: 16-bit silence.
const levelFloor = -96.0

// soundLevel is soundRMS in dBFS: a packet at or below it has no sound.
var soundLevel = 20*math.Log10(float64(soundRMS)/32768) + 10*math.Log10(2)

// EvaluateLevelSteady checks `level_steady=BOUND`: the audio packets received
// in the step's first 200 ms, as no_clipping reads them, differ in level by at
// most BOUND dB. A steady tone keeps one level from packet to packet; a coder
// or resampler restarted mid-stream changes the level of the packet it
// restarts in, and a muted packet counts as silence (levelFloor). The tone
// must already be playing when the step starts; with no packet above silence
// (soundLevel) there is no tone, and the check fails. BOUND is a number of dB, with
// or without "dB".
func EvaluateLevelSteady(bound string, s Stats) assert.Result {
	rule := types.AssertRule{Domain: types.AssertMedia, Subject: "level_steady", Operator: types.AssertEquals, Value: bound}
	limit, err := ParseLevelBound(bound)
	if err != nil {
		return assert.Result{Rule: rule, Error: err.Error()}
	}
	levels := s.LevelsRecv
	if len(levels) < 2 {
		return assert.Result{Rule: rule, Actual: fmt.Sprintf("packets=%d", len(levels)),
			Error: "fewer than two audio packets in the first 200 ms"}
	}
	first := levels[0]
	lo, hi, far := first.DBFS, first.DBFS, first
	for _, l := range levels {
		lo, hi = min(lo, l.DBFS), max(hi, l.DBFS)
		if math.Abs(l.DBFS-first.DBFS) > math.Abs(far.DBFS-first.DBFS) {
			far = l
		}
	}
	res := assert.Result{Rule: rule, Actual: fmt.Sprintf("packets=%d min=%.2fdBFS max=%.2fdBFS spread=%.2fdB", len(levels), lo, hi, hi-lo)}
	if hi <= soundLevel {
		res.Error = fmt.Sprintf("no packet with sound in the first 200 ms: the loudest is %.2f dBFS", hi)
		return res
	}
	if hi-lo > limit {
		res.Error = fmt.Sprintf("level spread %.2f dB over %s dB: first packet seq %d ssrc %d at %.2f dBFS, seq %d ssrc %d at %.2f dBFS",
			hi-lo, strconv.FormatFloat(limit, 'f', -1, 64), first.Seq, first.SSRC, first.DBFS, far.Seq, far.SSRC, far.DBFS)
		return res
	}
	res.Passed = true
	return res
}

// levelBound is a decimal number of dB: 0.2, .5, 1dB, 0.2 dB.
var levelBound = regexp.MustCompile(`(?i)^\s*(\d+(?:\.\d*)?|\.\d+)\s*(?:db)?\s*$`)

// ParseLevelBound reads level_steady's bound: a positive decimal number of dB.
func ParseLevelBound(bound string) (float64, error) {
	m := levelBound.FindStringSubmatch(bound)
	if m == nil {
		return 0, fmt.Errorf("level_steady needs a positive level in dB, such as 0.2dB, got %q", bound)
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("level_steady needs a positive level in dB, such as 0.2dB, got %q", bound)
	}
	return v, nil
}
