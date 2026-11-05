package runner

import (
	"context"
	"sync"
	"time"

	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
)

// Server runs a benchmark's server role alone, its client dispatching from
// another host. Its responders count from Add, so add each before its
// endpoint listens.
type Server struct {
	td  *types.TestDefinition
	run *benchRun
	rs  []*Responder
}

// NewServer returns the server role of td, judged against its threshold.
func NewServer(td *types.TestDefinition) *Server {
	threshold := defaultPassThreshold
	if td.Benchmark != nil && td.Benchmark.PassThreshold != 0 {
		threshold = td.Benchmark.PassThreshold
	}
	return &Server{td: td, run: &benchRun{server: NewStatsAggregator(threshold), arrived: make(chan struct{}, 1)}}
}

// Add records the calls rs answers.
func (sv *Server) Add(rs *Responder) {
	rs.attach(sv.run)
	sv.rs = append(sv.rs, rs)
}

// Serve records calls until ctx ends, calls (0: no cap) are answered and
// ended, or duration (0: none) has passed since the first INVITE. Calls
// still in flight are then waited on, td's timeout at most, and those that
// outlast it fail. The result is the server role's, ServerOnly.
func (sv *Server) Serve(ctx context.Context, calls int, duration time.Duration) report.BenchmarkResult {
	run := sv.run
	timer := time.NewTimer(duration) // armed at the first INVITE
	timer.Stop()
	defer timer.Stop()
	var deadline <-chan time.Time
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-deadline:
			break loop
		case <-run.arrived:
			if first := sv.first(); deadline == nil && duration > 0 && !first.IsZero() {
				timer.Reset(duration - time.Since(first))
				deadline = timer.C
			}
			if total, _, _, _ := run.server.Snapshot(); calls > 0 && total >= calls {
				break loop
			}
		}
	}
	for _, rs := range sv.rs {
		rs.detach()
	}
	drain(&run.served, sv.td.Timeout)
	for range run.closeServed() {
		run.server.Record(report.CallResult{Category: report.FailCategoryRunner, Detail: "still in flight when the serve stopped"})
	}

	var elapsed time.Duration
	if first := sv.first(); !first.IsZero() {
		elapsed = time.Since(first)
	}
	bc := sv.td.Benchmark
	if bc == nil {
		bc = &types.BenchmarkConfig{}
	}
	res := run.server.Result(sv.td.Name, bc.CPS, bc.Concurrency, elapsed)
	res.ServerOnly = true
	return res
}

// first is the first call's arrival, zero before one.
func (sv *Server) first() time.Time {
	sv.run.srvMu.Lock()
	defer sv.run.srvMu.Unlock()
	return sv.run.first
}

// drain waits on wg, bound at most (0: no bound).
func drain(wg *sync.WaitGroup, bound time.Duration) {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	if bound <= 0 {
		<-done
		return
	}
	t := time.NewTimer(bound)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
}
