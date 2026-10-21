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
	"github.com/46labs/sipmaid/pkg/variables"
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
		conn, err := net.ListenPacket("udp", addr)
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
// OpenCall session and the UAS answering every inbound INVITE in an
// OnNewCall session. The scenario text takes the UAC and UAS binds as its two
// %s verbs. It returns the result, the UAS-side failures, and how many
// sessions the client opened.
func loopbackBench(t *testing.T, scenario string) (result report.BenchmarkResult, uasFailures []string, opened int) {
	t.Helper()
	uacAddr, uasAddr := loopbackAddr(t), loopbackAddr(t)
	td, err := parser.Parse(fmt.Sprintf(scenario, uacAddr, uasAddr))
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// The resolver and the new-call hook are set before Start. run.go sets
	// them after, and the race detector flags that: the request handler reads
	// both fields with no lock.
	var served sync.WaitGroup
	var mu sync.Mutex
	addrs := map[string]string{"UAC": uacAddr, "UAS": uasAddr}
	shared := map[string]*endpoint.Diago{}
	for _, p := range td.Participants {
		ep := endpoint.NewDiago(p.Name)
		ep.SetTargetResolver(func(name string) string { return addrs[name] })
		if p.Name == "UAS" {
			ep.OnNewCall(func(s *endpoint.Session) {
				served.Add(1)
				defer served.Done()
				defer func() { _ = s.Stop() }()
				res := New(td, map[string]endpoint.Endpoint{"UAS": s}, variables.New()).SkipForeignSteps().Run(ctx)
				if !res.Passed {
					mu.Lock()
					uasFailures = append(uasFailures, describeFailure(res))
					mu.Unlock()
				}
			})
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

	result = NewBenchmarkRunner(td, factory, nil).Run(ctx)
	served.Wait()
	return result, uasFailures, opened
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
// BYE, 200, with header assertions on both sides.
func TestBenchmarkRunner_Loopback(t *testing.T) {
	result, uasFailures, opened := loopbackBench(t, `sequenceDiagram
  %%%% @name bench-loopback
  %%%% @timeout 10s
  %%%% @cps 2
  %%%% @calls 5
  %%%% @concurrency 5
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
	assert.Empty(t, uasFailures, "the UAS side of every call ran its steps")
}

// TestBenchmarkRunner_LoopbackMedia: every call is media-sampled, so the
// client session opens an RTP socket and the UAS session answers the offer;
// the UAC plays a tone and both sides verify the audio.
func TestBenchmarkRunner_LoopbackMedia(t *testing.T) {
	result, uasFailures, opened := loopbackBench(t, `sequenceDiagram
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
  %%%% @media.play ../../audio/tone-440.wav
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
	assert.Empty(t, uasFailures)
}
