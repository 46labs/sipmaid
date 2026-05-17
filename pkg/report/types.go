package report

import (
	"time"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
)

type FunctionalResult struct {
	Name              string
	Passed            bool
	Duration          time.Duration
	Dialogs           []string
	Steps             []StepResult
	Assertions        []AssertionResult
	Media             []MediaResult
	DialogTransitions []DialogTransition
	Error             error
}

type StepResult struct {
	Index    int
	Dialog   string
	Label    string
	Duration time.Duration
	Passed   bool
	Error    string
}

type AssertionResult struct {
	StepIndex int
	Dialog    string
	Result    assertpkg.Result
}

type MediaResult struct {
	Dialog        string
	Participants  string
	Duration      time.Duration
	Bidirectional bool
	SSRCStable    bool
	SRTP          string
	Codec         string
	AudioScore    float64
}

type DialogTransition struct {
	Name        string
	Transitions string
}

// FailCategory classifies benchmark call failures.
type FailCategory string

const (
	FailCategorySIP       FailCategory = "sip"
	FailCategoryAssert    FailCategory = "assertion"
	FailCategoryTransport FailCategory = "transport"
	FailCategoryRunner    FailCategory = "runner"
)

// CallResult is the outcome of a single benchmark call.
type CallResult struct {
	Passed   bool
	Duration time.Duration
	Category FailCategory
	Detail   string
}

// LatencyStats holds latency percentiles.
type LatencyStats struct {
	P50 time.Duration
	P95 time.Duration
	P99 time.Duration
	Max time.Duration
}

// BenchmarkResult is the aggregate outcome of a benchmark run.
type BenchmarkResult struct {
	Name        string
	Passed      bool
	Duration    time.Duration
	TotalCalls  int
	Successful  int
	Failed      int
	PassPercent float64
	Threshold   float64

	CPSTarget   int
	CPSAchieved float64
	Concurrency int
	PeakConc    int

	Latency  LatencyStats
	Failures map[FailCategory]int

	RampProfile []RampPoint

	// Media sampling results (diagnostic, non-gating).
	MediaSampled int
	MediaPassed  int
	MediaFailed  int
}

// RampPoint records CPS at a point in time during ramp-up.
type RampPoint struct {
	Elapsed time.Duration
	CPS     float64
}
