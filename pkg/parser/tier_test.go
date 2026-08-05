package parser

import (
	"testing"
	"time"
)

func TestParseTier(t *testing.T) {
	// parseTier never drops a line — missing/invalid cps or duration leave the
	// field zero for validation to reject, so a malformed @tier is surfaced,
	// not silently skipped.
	tests := []struct {
		name      string
		value     string
		cps, conc int
		dur       time.Duration
	}{
		{"full", "cps=1000 concurrency=10000 duration=60s", 1000, 10000, 60 * time.Second},
		{"no concurrency (defaults to cps at run)", "cps=500 duration=30s", 500, 0, 30 * time.Second},
		{"missing cps → 0 (validation rejects)", "concurrency=100 duration=60s", 0, 100, 60 * time.Second},
		{"missing duration → 0 (validation rejects)", "cps=1000 concurrency=100", 1000, 100, 0},
		{"empty → zero tier (validation rejects)", "", 0, 0, 0},
		{"unitless duration → 0 (validation rejects)", "cps=1000 duration=60", 1000, 0, 0},
		{"malformed cps → 0 (validation rejects)", "cps=10O0 duration=60s", 0, 0, 60 * time.Second},
		{"malformed concurrency → -1 (validation rejects)", "cps=1000 concurrency=100O duration=60s", 1000, -1, 60 * time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseTier(tc.value)
			if got.CPS != tc.cps || got.Concurrency != tc.conc || got.Duration != tc.dur {
				t.Errorf("parseTier = {CPS:%d Conc:%d Dur:%v}, want {CPS:%d Conc:%d Dur:%v}",
					got.CPS, got.Concurrency, got.Duration, tc.cps, tc.conc, tc.dur)
			}
		})
	}
}
