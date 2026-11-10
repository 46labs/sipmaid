package runner

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestServer drives Server's stop rules with calls begun and ended on its
// run, as a Responder does.
func TestServer(t *testing.T) {
	t.Parallel()

	pass := func() report.CallResult { return report.CallResult{Passed: true} }
	for _, tc := range []struct {
		name   string
		calls  int
		dur    time.Duration
		cancel bool
		// begun calls, of which ended end before the serve stops
		begun, ended int
		total, fail  int
		passed       bool
	}{
		{"calls answered and ended", 2, 0, false, 2, 2, 2, 0, true},
		{"duration since the first INVITE", 0, 10 * time.Millisecond, false, 1, 1, 1, 0, true},
		{"cancelled: a call outlasting the drain fails", 0, 0, true, 2, 1, 2, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			td := &types.TestDefinition{Name: "s", Timeout: 10 * time.Millisecond, Benchmark: &types.BenchmarkConfig{PassThreshold: 100}}
			sv := NewServer(td)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			for i := range tc.begun {
				sv.run.served.Add(1)
				sv.run.beginServed()
				if i < tc.ended {
					sv.run.endServed(pass)
					sv.run.served.Done()
				}
			}
			if tc.cancel {
				cancel()
			}
			res := sv.Serve(ctx, tc.calls, tc.dur)
			if res.TotalCalls != tc.total || res.Failed != tc.fail || res.Passed != tc.passed || !res.ServerOnly {
				t.Errorf("result = total %d failed %d passed %v server-only %v, want %d %d %v true",
					res.TotalCalls, res.Failed, res.Passed, res.ServerOnly, tc.total, tc.fail, tc.passed)
			}
			// A call ending after the serve closed is not recorded.
			if tc.begun > tc.ended {
				sv.run.endServed(pass)
				if total, _, _, _ := sv.run.server.Snapshot(); total != tc.total {
					t.Errorf("late call recorded: total %d, want %d", total, tc.total)
				}
			}
		})
	}
}
