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
	Refreshes         []Refresh
	Error             error
}

// Refresh is a session refresh answered without a step.
type Refresh struct {
	Participant string
	Method      string
	CSeq        uint32
	At          time.Time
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

// FailDetail is one distinct failure message within a category and the number
// of calls that hit it.
type FailDetail struct {
	Detail string
	Count  int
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

	// FailureDetails carries the distinct error messages behind each category
	// count, most frequent first. The category alone ("sip: 179") says a
	// benchmark broke but not why, which forces a temporary debug print into
	// the runner every time a load failure needs diagnosing.
	FailureDetails map[FailCategory][]FailDetail

	RampProfile []RampPoint

	// TimeSeries is a per-second snapshot of cumulative counters over the run,
	// exposing the steady-state window: aggregate numbers hide a run that
	// spikes then collapses.
	TimeSeries []TimeSample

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

// TimeSample is a ~1-second snapshot of the benchmark's cumulative counters.
// Elapsed is the ACTUAL wall-clock time since start at the snapshot (not an
// assumed tick index) — Go's ticker coalesces ticks when the sampler is delayed
// under load, so rates must be computed over the real interval between samples.
// Per-second rates (dispatch/success/timeout) are derived at render from
// consecutive samples; InFlight is the instantaneous in-flight call count.
type TimeSample struct {
	Elapsed    time.Duration
	Dispatched int
	Succeeded  int
	Failed     int
	XportFail  int // transport failures (dial/timeout/refused) — the drop signal
	InFlight   int
	// Host kernel-net counters (Linux; 0 when unavailable): UDPDrops is
	// cumulative UDP receive-buffer-overrun drops (snmp Udp:RcvbufErrors — the
	// "SIP dropped because the socket wasn't read fast enough" signal, NOT
	// summed with InErrors which counts the same drop again), Conntrack the
	// instantaneous nf_conntrack table occupancy.
	UDPDrops  int
	Conntrack int
	// Harness self-health (for harness-vs-DUT attribution): Goroutines is the
	// live goroutine count (≈ in-flight calls at the stress target), RSSMB the
	// resident memory in MiB.
	Goroutines int
	RSSMB      int
}
