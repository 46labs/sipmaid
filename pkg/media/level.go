package media

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
)

// EvaluateLevelSteady checks `level_steady=BOUND`: the packets with sound
// received in the step's first 200 ms, as no_clipping reads them, differ in
// level by at most BOUND dB. A steady tone keeps one level from packet to
// packet; a coder or resampler restarted mid-stream changes the level of the
// packet it restarts in. BOUND is a number of dB, with or without "dB".
func EvaluateLevelSteady(bound string, s Stats) assert.Result {
	rule := types.AssertRule{Domain: types.AssertMedia, Subject: "level_steady", Operator: types.AssertEquals, Value: bound}
	limit, err := ParseLevelBound(bound)
	if err != nil {
		return assert.Result{Rule: rule, Error: err.Error()}
	}
	if len(s.LevelsRecv) < 2 {
		return assert.Result{Rule: rule, Actual: fmt.Sprintf("packets=%d", len(s.LevelsRecv)),
			Error: "fewer than two packets with sound in the first 200 ms"}
	}
	lo, hi, at := s.LevelsRecv[0], s.LevelsRecv[0], 0
	for i, l := range s.LevelsRecv {
		if l < lo {
			lo = l
		}
		if l > hi {
			hi = l
		}
		if abs(l-s.LevelsRecv[0]) > abs(s.LevelsRecv[at]-s.LevelsRecv[0]) {
			at = i
		}
	}
	res := assert.Result{Rule: rule, Actual: fmt.Sprintf("packets=%d min=%.2fdBFS max=%.2fdBFS spread=%.2fdB", len(s.LevelsRecv), lo, hi, hi-lo)}
	if hi-lo > limit {
		res.Error = fmt.Sprintf("level spread %.2f dB over %s dB (first packet %.2f dBFS, packet %d at %.2f dBFS)",
			hi-lo, strconv.FormatFloat(limit, 'f', -1, 64), s.LevelsRecv[0], at+1, s.LevelsRecv[at])
		return res
	}
	res.Passed = true
	return res
}

// ParseLevelBound reads level_steady's bound: a positive number of dB.
func ParseLevelBound(bound string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(bound), "dB"), 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("level_steady needs a positive level in dB, got %q", bound)
	}
	return v, nil
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
