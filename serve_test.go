package sipmaid

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/setup"
	"github.com/46labs/sipmaid/pkg/types"
)

// serveScenario is a UAC to UAS benchmark at uac and uas, limits its stop
// annotations; each side asserts a header the other sets.
func serveScenario(uac, uas, limits string) string {
	return "```mermaid\nsequenceDiagram\n  %% @name serve\n  %% @timeout 5s\n" +
		limits + "  %% @pass.threshold 100\n" +
		"  %% @from random +1NXXNXXXXXX\n  %% @to random +1NXXNXXXXXX\n" +
		"  %% @participant.UAC bind=" + uac + " transport=udp\n" +
		"  %% @participant.UAS bind=" + uas + " transport=udp\n" +
		"  participant UAC\n  participant UAS\n" +
		"  %% @header X-Side: uac\n" +
		"  UAC->>UAS: INVITE\n" +
		"  %% @assert.header X-Side equals uac\n" +
		"  %% @header X-Side: uas\n" +
		"  UAS->>UAC: 200 OK\n" +
		"  %% @assert.header X-Side equals uas\n" +
		"  UAC->>UAS: ACK\n  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n"
}

// serveSide runs path as one side, its JSON report read back.
type serveSide struct {
	err error
	out string
	rep report.RunReport
}

func runSide(t *testing.T, ctx context.Context, path, as string) serveSide {
	t.Helper()
	dir := t.TempDir()
	js := filepath.Join(dir, "run.json")
	var out bytes.Buffer
	err := Run(ctx, []string{path}, WithAs(as), WithOutput(&out), WithResultsDir(dir), WithJSON(js))
	s := serveSide{err: err, out: out.String()}
	if b, rerr := os.ReadFile(js); rerr == nil {
		_ = json.Unmarshal(b, &s.rep)
	}
	return s
}

// awaitBound waits until addr's UDP port is taken, the serving side up.
func awaitBound(t *testing.T, addr string) {
	t.Helper()
	require.Eventually(t, func() bool {
		c, err := net.ListenPacket("udp", addr)
		if err != nil {
			return true
		}
		_ = c.Close()
		return false
	}, 5*time.Second, 10*time.Millisecond, "UAS never bound %s", addr)
}

// TestRun_AsServe: --as without the benchmark's client serves its calls,
// stopping on @calls answered or @duration since the first INVITE, while
// the client dispatches from another Run; each judges its own side.
func TestRun_AsServe(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits string
		calls  int // the server's, 0 for any
	}{
		{"calls", "  %% @cps 100\n  %% @calls 300\n  %% @concurrency 50\n", 300},
		{"duration", "  %% @cps 50\n  %% @duration 1s\n  %% @concurrency 20\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			used := map[string]bool{}
			uac, uas := freeUDPAddr(t, used), freeUDPAddr(t, used)
			p := filepath.Join(t.TempDir(), "serve.md")
			require.NoError(t, os.WriteFile(p, []byte(serveScenario(uac, uas, tc.limits)), 0o644))

			served := make(chan serveSide, 1)
			go func() { served <- runSide(t, context.Background(), p, "UAS") }()
			awaitBound(t, uas)
			client := runSide(t, context.Background(), p, "UAC")
			server := <-served

			require.NoError(t, client.err, client.out)
			require.NoError(t, server.err, server.out)
			require.Len(t, server.rep.Scenarios, 1, server.out)
			b := server.rep.Scenarios[0].Benchmark
			require.NotNil(t, b, server.out)
			require.True(t, b.ServerOnly)
			require.Equal(t, 100.0, b.PassPercent, server.out)
			if tc.calls > 0 {
				require.Equal(t, tc.calls, b.TotalCalls, server.out)
			} else {
				require.Equal(t, client.rep.Scenarios[0].Benchmark.TotalCalls, b.TotalCalls, server.out)
			}
			require.Contains(t, server.out, "server only")
		})
	}
}

// TestRun_AsServeStop: a cancelled serve (the CLI's SIGINT) stops taking
// calls and reports; with none answered it fails.
func TestRun_AsServeStop(t *testing.T) {
	used := map[string]bool{}
	uac, uas := freeUDPAddr(t, used), freeUDPAddr(t, used)
	p := filepath.Join(t.TempDir(), "serve.md")
	require.NoError(t, os.WriteFile(p, []byte(serveScenario(uac, uas, "  %% @cps 10\n  %% @calls 10\n  %% @concurrency 5\n")), 0o644))

	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan serveSide, 1)
	go func() { served <- runSide(t, ctx, p, "UAS") }()
	awaitBound(t, uas)
	cancel()
	s := <-served
	require.Error(t, s.err)
	require.Len(t, s.rep.Scenarios, 1, s.out)
	require.True(t, s.rep.Scenarios[0].Benchmark.ServerOnly)
	require.Zero(t, s.rep.Scenarios[0].Benchmark.TotalCalls)
}

func TestServeLimits(t *testing.T) {
	ramp := []types.RampTier{{CPS: 10, Duration: time.Second}, {CPS: 20, Duration: 2 * time.Second}}
	for _, tc := range []struct {
		name     string
		bc       types.BenchmarkConfig
		override time.Duration
		calls    int
		duration time.Duration
	}{
		{"plain", types.BenchmarkConfig{Calls: 5, Duration: time.Minute}, 0, 5, time.Minute},
		{"ramp: the tiers summed", types.BenchmarkConfig{Calls: 5, Tiers: ramp}, 0, 0, 3 * time.Second},
		{"ramp: each tier the override", types.BenchmarkConfig{Tiers: ramp}, 10 * time.Second, 0, 20 * time.Second},
	} {
		calls, duration := serveLimits(&types.TestDefinition{Benchmark: &tc.bc}, tc.override)
		if calls != tc.calls || duration != tc.duration {
			t.Errorf("%s: limits = %d, %s, want %d, %s", tc.name, calls, duration, tc.calls, tc.duration)
		}
	}
}

// deadlineHook records whether its teardown's context carries a deadline.
type deadlineHook struct{ deadline bool }

func (h *deadlineHook) Setup(context.Context, json.RawMessage) (*setup.SetupResult, error) {
	return &setup.SetupResult{}, nil
}

func (h *deadlineHook) Teardown(ctx context.Context) error {
	_, h.deadline = ctx.Deadline()
	return nil
}

// TestCallTeardownKeepsDeadline: a plan's @teardown.timeout bound reaches
// the hook; only scenario call sites drop the run's cancel.
func TestCallTeardownKeepsDeadline(t *testing.T) {
	h := &deadlineHook{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	require.NoError(t, callTeardown(ctx, h, nil, setup.NewRegistry()))
	require.True(t, h.deadline)
}
