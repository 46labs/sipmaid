package runner

import (
	"context"
	"sync"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// Responder runs a benchmark's server role: each call a server participant's
// shared endpoint creates for an inbound INVITE runs that participant's steps,
// judged as the client's are, on the benchmark run in progress.
type Responder struct {
	td   *types.TestDefinition
	bulk *types.TestDefinition // td without media work, for unsampled calls
	name string
	vars *variables.Variables // the run's; may be nil

	mu  sync.Mutex
	run *benchRun // nil between runs
}

// NewResponder returns the server role of td for participant name, with
// vars (may be nil) the run's variables.
func NewResponder(td *types.TestDefinition, name string, vars *variables.Variables) *Responder {
	return &Responder{td: td, bulk: stripMediaWork(td), name: name, vars: vars}
}

func (rs *Responder) attach(run *benchRun) {
	rs.mu.Lock()
	rs.run = run
	rs.mu.Unlock()
}

func (rs *Responder) detach() {
	rs.mu.Lock()
	rs.run = nil
	rs.mu.Unlock()
}

// Serve runs the server role on s, a server-created call, and stops s when
// done so it is deregistered and its RTP port released. A call that arrives
// between runs is answered but not judged.
func (rs *Responder) Serve(ctx context.Context, s *endpoint.Session) {
	rs.mu.Lock()
	run := rs.run
	if run != nil {
		run.served.Add(1)
		defer run.served.Done() // after Stop: a drained run has released its calls
		run.beginServed()
	}
	rs.mu.Unlock()
	defer func() { _ = s.Stop() }()

	// {from}/{to} are the INVITE's, not the UAC's: a DUT may rewrite them.
	// An INVITE without SDP is an unsampled call.
	from, to := s.InitialInviteUsers()
	withMedia := s.HasMedia()
	td := rs.bulk
	if withMedia {
		td = rs.td
	}
	result := runRole(ctx, td, map[string]endpoint.Endpoint{rs.name: s}, rs.vars, from, to, nil)
	if run != nil {
		run.endServed(func() report.CallResult { return judge(result, withMedia, run.server) })
	}
}
