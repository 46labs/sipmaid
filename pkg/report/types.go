package report

import (
	"time"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
)

// FunctionalResult is the outcome of one functional scenario run: what the
// runner records and the console, markdown and JSON reports render.
type FunctionalResult struct {
	Name     string
	Passed   bool
	Duration time.Duration
	// StepsDuration is the steps alone, before the audit and cleanup.
	StepsDuration     time.Duration
	Dialogs           []string // dialog names in declaration order
	Steps             []StepResult
	Assertions        []AssertionResult
	Media             []MediaResult
	DialogTransitions []DialogTransition
	Refreshes         []AutoAnswer // @session.refresh answer
	Options           []AutoAnswer // @options.answer
	CallIDs           []CallID
	Error             error
}

// CallID is the Call-ID one controlled participant's dialog carried, for a
// consumer to find the call in the system under test's records (its CDRs,
// its captures). A participant behind a B2BUA reports its own leg's.
type CallID struct {
	Participant string `json:"participant"`
	Dialog      string `json:"dialog"`
	CallID      string `json:"call_id"`
}

// AutoAnswer is a session refresh or an OPTIONS a participant answered
// without a step.
type AutoAnswer struct {
	Participant string
	Method      string
	CSeq        uint32
	At          time.Time
	Status      int   // what went out, 0 for none
	Err         error // it did not go out
}

// StepResult is one step's outcome.
type StepResult struct {
	Index      int
	Dialog     string
	Label      string // the step as written
	Passed     bool
	Skipped    bool // not run: an earlier step failed, or the step is another role's
	IsMedia    bool
	Duration   time.Duration
	AudioScore float64
	Error      error
}

// AssertionResult pairs a step-level assertion with its dialog context.
type AssertionResult struct {
	StepIndex int
	Dialog    string
	Result    assertpkg.Result
}

// MediaResult summarizes a media step for the report.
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

// RecordMedia appends the media summary of step, whose outcome is sr, read
// from the step's recorded @assert.media results: srtp and crypto join as
// SRTP, codec as Codec, and bidirectional and ssrc_stable as their flags.
func (r *FunctionalResult) RecordMedia(step types.Step, sr StepResult) {
	mr := MediaResult{
		Dialog:     sr.Dialog,
		Duration:   sr.Duration,
		AudioScore: sr.AudioScore,
	}
	if step.Media != nil {
		mr.Participants = step.From + " / " + step.To
	}
	for _, a := range r.Assertions {
		if a.StepIndex != step.Index || a.Result.Rule.Domain != types.AssertMedia {
			continue
		}
		switch a.Result.Rule.Subject {
		case "srtp":
			if a.Result.Passed {
				mr.SRTP = a.Result.Rule.Value
			}
		case "crypto":
			if a.Result.Passed {
				if mr.SRTP != "" {
					mr.SRTP += " " + a.Result.Rule.Value
				} else {
					mr.SRTP = a.Result.Rule.Value
				}
			}
		case "codec":
			if a.Result.Passed {
				mr.Codec = a.Result.Rule.Value
			}
		case "bidirectional":
			mr.Bidirectional = a.Result.Passed
		case "ssrc_stable":
			mr.SSRCStable = a.Result.Passed
		}
	}
	r.Media = append(r.Media, mr)
}

// errString is err's text, "" for nil.
func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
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

	// TimeSeries is a per-second snapshot of cumulative counters over the run,
	// exposing the steady-state window: aggregate numbers hide a run that
	// spikes then collapses.
	TimeSeries []TimeSample

	// Media sampling results (diagnostic, non-gating).
	MediaSampled int
	MediaPassed  int
	MediaFailed  int

	// Server is the calls the server participants answered, judged against
	// the same threshold. No call is matched to a client call, so they are
	// counted apart. Nil when no server call ran.
	Server *BenchmarkResult

	// ServerOnly marks a result served with no client on this host
	// (`--as` without the client): the result is the server role's.
	ServerOnly bool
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
