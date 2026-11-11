package runner

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
)

// Loopback benchmark ports come from 17000-17999: no other test package
// allocates there (endpoint takes 20000-24999, the root package 25000-29999,
// the fixed-port runner tests 15080-15082).
const (
	loopbackPortMin = 17000
	loopbackPortMax = 17999
)

var (
	loopbackMu    sync.Mutex
	loopbackTaken = map[int]bool{}
)

// loopbackAddr returns a free 127.0.0.1 UDP address from the range, never one
// handed out earlier in this process.
func loopbackAddr(t *testing.T) string {
	t.Helper()
	loopbackMu.Lock()
	defer loopbackMu.Unlock()
	for range 256 {
		port := loopbackPortMin + rand.IntN(loopbackPortMax-loopbackPortMin+1)
		if loopbackTaken[port] {
			continue
		}
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		// Probed on every address: a port held on another interface is free
		// on loopback but not to a wildcard bind.
		conn, err := net.ListenPacket("udp", net.JoinHostPort("0.0.0.0", strconv.Itoa(port)))
		if err != nil {
			continue
		}
		_ = conn.Close()
		loopbackTaken[port] = true
		return addr
	}
	t.Fatal("no free loopback UDP port")
	return ""
}

// loopbackBench runs a benchmark scenario the way run.go builds it, without a
// DUT: one shared Diago per participant, the UAC driven per call through an
// OpenCall session and the UAS answering every inbound INVITE through a
// Responder. A passthrough DUT resolves to the UAS. The scenario text takes
// the UAC and UAS binds as its two %s verbs; edit adjusts the parsed scenario.
// It returns the result and how many sessions the client opened.
func loopbackBench(t *testing.T, scenario string, edit ...func(*types.TestDefinition)) (result report.BenchmarkResult, opened int) {
	t.Helper()
	uacAddr, uasAddr := loopbackAddr(t), loopbackAddr(t)
	td, err := parser.Parse(fmt.Sprintf(scenario, uacAddr, uasAddr))
	require.NoError(t, err)
	for _, e := range edit {
		e(td)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// The resolver and the new-call hook are set before Start: the request
	// handler reads both fields with no lock.
	var mu sync.Mutex
	addrs := map[string]string{"UAC": uacAddr, "UAS": uasAddr, "DUT": uasAddr}
	shared := map[string]*endpoint.Diago{}
	var responders []*Responder
	for _, p := range td.Participants {
		if p.Type == types.ParticipantTypeDUT {
			continue
		}
		ep := endpoint.NewDiago(p.Name)
		ep.SetTargetResolver(func(name string) string { return addrs[name] })
		if p.Name == "UAS" {
			rs := NewResponder(td, p.Name, nil)
			responders = append(responders, rs)
			ep.OnNewCall(func(s *endpoint.Session) { rs.Serve(ctx, s) })
		}
		require.NoError(t, ep.Start(ctx, p), p.Name)
		t.Cleanup(func() { _ = ep.Stop() })
		shared[p.Name] = ep
	}

	factory := func(_, _ string, withMedia bool) (map[string]endpoint.Endpoint, error) {
		mu.Lock()
		opened++
		mu.Unlock()
		return map[string]endpoint.Endpoint{"UAC": shared["UAC"].OpenCall("default", withMedia)}, nil
	}

	result = NewBenchmarkRunner(td, factory, nil).WithResponders(responders...).Run(ctx)
	return result, opened
}

// serverCalls asserts the server role answered n calls and returns them.
func serverCalls(t *testing.T, result report.BenchmarkResult, n int) report.BenchmarkResult {
	t.Helper()
	require.NotNil(t, result.Server, "the server role's calls are recorded")
	assert.Equal(t, n, result.Server.TotalCalls)
	return *result.Server
}

// describeFailure names a failed result's error and failed steps.
func describeFailure(res report.FunctionalResult) string {
	var out strings.Builder
	fmt.Fprint(&out, res.Error)
	for _, st := range res.Steps {
		if !st.Passed && !st.Skipped {
			fmt.Fprintf(&out, "; step %d %q: %v", st.Index, st.Label, st.Error)
		}
	}
	return out.String()
}

// TestBenchmarkRunner_Loopback: five calls at 2 CPS, each INVITE, 200, ACK,
// BYE, 200, with header assertions on both sides. With no media step no call
// is sampled, whatever @media.sample says.
func TestBenchmarkRunner_Loopback(t *testing.T) {
	t.Parallel()

	result, opened := loopbackBench(t, `sequenceDiagram
  %%%% @name bench-loopback
  %%%% @timeout 10s
  %%%% @cps 2
  %%%% @calls 5
  %%%% @concurrency 5
  %%%% @media.sample 100
  %%%% @pass.threshold 100
  %%%% @participant.UAC bind=%s transport=udp
  %%%% @participant.UAS bind=%s transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %%%% @assert.header Call-ID present
  UAS->>UAC: 200 OK
  %%%% @assert.header Contact present
  UAC->>UAS: ACK
  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`)
	assert.Equal(t, 5, result.TotalCalls)
	assert.Equal(t, 5, result.Successful, "failures: %v", result.FailureDetails)
	assert.Equal(t, 0, result.Failed)
	assert.True(t, result.Passed)
	assert.Equal(t, 5, opened, "one session per call")
	assert.Zero(t, result.MediaSampled, "no media step, nothing to sample")
	server := serverCalls(t, result, 5)
	assert.Equal(t, 5, server.Successful, "the UAS side of every call ran its steps: %v", server.FailureDetails)
}

// TestBenchmarkRunner_LoopbackMedia: every call is media-sampled, so the
// client session opens an RTP socket and the UAS session answers the offer;
// each side plays a tone and verifies the other's.
func TestBenchmarkRunner_LoopbackMedia(t *testing.T) {
	t.Parallel()

	result, opened := loopbackBench(t, `sequenceDiagram
  %%%% @name bench-loopback-media
  %%%% @timeout 20s
  %%%% @cps 2
  %%%% @calls 3
  %%%% @concurrency 3
  %%%% @media.sample 100
  %%%% @pass.threshold 100
  %%%% @participant.UAC bind=%s transport=udp
  %%%% @participant.UAS bind=%s transport=udp

  participant UAC
  participant UAS

  %%%% @sdp.codec PCMU
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %%%% @assert.sdp.codec contains PCMU
  UAC->>UAS: ACK

  %%%% @media sendrecv 1s
  %%%% @media.play UAC=../../audio/tone-440.wav
  %%%% @media.play UAS=../../audio/tone-880.wav
  %%%% @media.verify both
  Note over UAC,UAS: RTP Media

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`)
	assert.Equal(t, 3, result.TotalCalls)
	assert.Equal(t, 3, result.Successful, "failures: %v", result.FailureDetails)
	assert.Equal(t, 3, result.MediaSampled, "every call carries media")
	assert.Equal(t, 3, result.MediaPassed, "media failures are non-gating, so check them here")
	assert.Equal(t, 3, opened)
	server := serverCalls(t, result, 3)
	assert.Equal(t, 3, server.Successful, "failures: %v", server.FailureDetails)
	assert.Equal(t, 3, server.MediaPassed, "the UAS verifies what it received")
}

// TestBenchmarkRunner_ServerRoleJudged: a check only the UAS runs fails every
// call's server role, which fails the benchmark though every client call
// passes.
func TestBenchmarkRunner_ServerRoleJudged(t *testing.T) {
	t.Parallel()

	result, _ := loopbackBench(t, `sequenceDiagram
  %%%% @name bench-server-judged
  %%%% @timeout 10s
  %%%% @cps 5
  %%%% @calls 3
  %%%% @concurrency 3
  %%%% @pass.threshold 100
  %%%% @participant.UAC bind=%s transport=udp
  %%%% @participant.UAS bind=%s transport=udp
  %%%% @participant.DUT type=passthrough

  participant UAC
  participant DUT
  participant UAS

  UAC->>DUT: INVITE
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK
  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  %%%% @assert.header X-Never-Sent present
  DUT->>UAC: 200 OK
`)
	assert.Equal(t, 3, result.Successful, "the client side passes: %v", result.FailureDetails)
	server := serverCalls(t, result, 3)
	assert.Equal(t, 3, server.Failed)
	assert.Equal(t, 3, server.Failures[report.FailCategoryAssert], "%v", server.FailureDetails)
	assert.False(t, result.Passed, "a failing server role fails the benchmark")
}

// TestBenchmarkRunner_UnsampledServerMedia: an unsampled call carries no SDP,
// so neither role plays, records or verifies; both still hold the media step.
func TestBenchmarkRunner_UnsampledServerMedia(t *testing.T) {
	t.Parallel()

	result, _ := loopbackBench(t, `sequenceDiagram
  %%%% @name bench-unsampled-media
  %%%% @timeout 10s
  %%%% @cps 5
  %%%% @calls 3
  %%%% @concurrency 3
  %%%% @media.sample 0
  %%%% @pass.threshold 100
  %%%% @participant.UAC bind=%s transport=udp
  %%%% @participant.UAS bind=%s transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %%%% @media sendrecv 300ms
  %%%% @media.play UAC=../../audio/tone-440.wav
  %%%% @media.verify uas
  Note over UAC,UAS: RTP Media

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`)
	assert.Equal(t, 3, result.Successful, "failures: %v", result.FailureDetails)
	assert.Zero(t, result.MediaSampled)
	server := serverCalls(t, result, 3)
	assert.Equal(t, 3, server.Successful, "failures: %v", server.FailureDetails)
	assert.Zero(t, server.MediaSampled)
	assert.GreaterOrEqual(t, result.Latency.P50, 300*time.Millisecond, "the hold is kept")
}

// TestBenchmarkRunner_MediaFailureKeepsSignaling: a sampled call's failed
// media step is a media sample, and the signaling after it still runs and is
// judged.
func TestBenchmarkRunner_MediaFailureKeepsSignaling(t *testing.T) {
	t.Parallel()

	result, _ := loopbackBench(t, `sequenceDiagram
  %%%% @name bench-media-failure
  %%%% @timeout 10s
  %%%% @cps 5
  %%%% @calls 3
  %%%% @concurrency 3
  %%%% @media.sample 100
  %%%% @pass.threshold 100
  %%%% @participant.UAC bind=%s transport=udp
  %%%% @participant.UAS bind=%s transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %%%% @media sendrecv 300ms
  %%%% @media.play UAC=../../audio/missing.wav
  Note over UAC,UAS: RTP Media

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
  %%%% @assert.header X-Never-Sent present
`)
	assert.Equal(t, 3, result.MediaFailed, "the missing file fails each sample")
	assert.Equal(t, 3, result.Failed, "the BYE's 200 is still judged")
	assert.Equal(t, 3, result.Failures[report.FailCategoryAssert], "%v", result.FailureDetails)
}

// TestBenchmarkRunner_AuditOffTheClock: a call's latency is its steps, and its
// concurrency slot frees once its dialogs end, not after the audit's quiet
// wait, so one slot runs calls back to back.
func TestBenchmarkRunner_AuditOffTheClock(t *testing.T) {
	t.Parallel()

	const calls = 10
	result, _ := loopbackBench(t, `sequenceDiagram
  %%%% @name bench-audit-off-clock
  %%%% @timeout 10s
  %%%% @cps 1000
  %%%% @calls 10
  %%%% @concurrency 1
  %%%% @pass.threshold 100
  %%%% @participant.UAC bind=%s transport=udp
  %%%% @participant.UAS bind=%s transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK
  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`)
	require.Equal(t, calls, result.Successful, "failures: %v", result.FailureDetails)
	t.Logf("P50 %s max %s run %s", result.Latency.P50, result.Latency.Max, result.Duration)
	assert.Less(t, result.Latency.P50, auditQuiet, "latency leaves out the audit's quiet wait")
	// Holding the slot through the wait spaces calls auditQuiet apart, so the
	// run would take at least calls*auditQuiet however fast the runner.
	assert.Less(t, result.Duration, calls*auditQuiet, "calls run back to back")
}

// TestBenchmarkRunner_SampledMediaChecks: each role's media checks read its
// own call's RTP, however many calls share the endpoint.
func TestBenchmarkRunner_SampledMediaChecks(t *testing.T) {
	t.Parallel()

	result, _ := loopbackBench(t, `sequenceDiagram
  %%%% @name bench-media-checks
  %%%% @timeout 10s
  %%%% @cps 5
  %%%% @calls 3
  %%%% @concurrency 3
  %%%% @media.sample 100
  %%%% @pass.threshold 100
  %%%% @participant.UAC bind=%s transport=udp
  %%%% @participant.UAS bind=%s transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %%%% @media sendrecv 1s
  %%%% @media.play UAC=../../audio/tone-440.wav
  %%%% @media.play UAS=../../audio/tone-440.wav
  %%%% @assert.media both bidirectional
  Note over UAC,UAS: RTP Media

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`)
	assert.Equal(t, 3, result.Successful, "failures: %v", result.FailureDetails)
	assert.Equal(t, 3, result.MediaPassed, "the client's checks see its call's RTP")
	server := serverCalls(t, result, 3)
	assert.Equal(t, 3, server.MediaPassed, "the server's checks see its call's RTP")
}
