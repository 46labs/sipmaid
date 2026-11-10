package runner

import (
	"context"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/types"
)

const testMermaid = `
sequenceDiagram
  %% @name integration-basic-call
  %% @description Integration test: INVITE/200/ACK/BYE flow
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15080 transport=udp
  %% @participant.UAS bind=127.0.0.1:15082 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK
  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
`

//nolint:paralleltest // binds the fixed 127.0.0.1:15080/15082, as the other test here does
func TestRunnerDiagoIntegration(t *testing.T) {
	td, err := parser.Parse(testMermaid)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Create real Diago endpoints for controlled participants.
	endpoints := make(map[string]endpoint.Endpoint)
	for _, p := range td.Participants {
		if p.IsControlled() {
			ep := endpoint.NewDiago(p.Name)
			endpoints[p.Name] = ep
		}
	}

	// Build address map from participant configs.
	addrMap := make(map[string]string)
	for _, p := range td.Participants {
		if p.Bind != "" {
			addrMap[p.Name] = p.Bind
		}
		if p.Target != "" {
			addrMap[p.Name] = p.Target
		}
	}

	// Start endpoints and set up target resolution.
	for _, p := range td.Participants {
		ep, ok := endpoints[p.Name]
		if !ok {
			continue
		}
		if err := ep.Start(ctx, p); err != nil {
			t.Fatalf("start %s: %v", p.Name, err)
		}
		if dep, ok := ep.(*endpoint.Diago); ok {
			dep.SetTargetResolver(func(name string) string {
				return addrMap[name]
			})
		}
	}
	defer func() {
		for _, ep := range endpoints {
			_ = ep.Stop()
		}
	}()

	// Run the test through the runner.
	r := New(td, endpoints, nil)
	result := r.Run(ctx)

	// Log step results for debugging.
	for _, sr := range result.Steps {
		status := "PASS"
		if sr.Skipped {
			status = "SKIP"
		} else if !sr.Passed {
			status = "FAIL"
		}
		t.Logf("  Step %d: %s [%s] (%v) err=%v", sr.Index, sr.Label, status, sr.Duration, sr.Error)
	}

	if !result.Passed {
		t.Fatalf("test %q failed (duration: %v)", result.Name, result.Duration)
	}

	// Verify all steps passed.
	for _, sr := range result.Steps {
		if !sr.Passed && !sr.Skipped {
			t.Errorf("step %d failed: %s (err: %v)", sr.Index, sr.Label, sr.Error)
		}
	}

	t.Logf("Integration test %q passed in %v", result.Name, result.Duration)
}

//nolint:paralleltest // binds the fixed 127.0.0.1:15080/15082, as the other test here does
func TestRunnerDiagoTargetResolution(t *testing.T) {
	// Verify that target resolution works: endpoints can resolve each
	// other's names to addresses via the address map.
	td := &types.TestDefinition{
		Name:    "target-resolution",
		Timeout: 10 * time.Second,
		Participants: []types.Participant{
			{Name: "Alice", Bind: "127.0.0.1:15080", Transport: "udp"},
			{Name: "Bob", Bind: "127.0.0.1:15082", Transport: "udp"},
		},
		Steps: []types.Step{
			{Index: 0, From: "Alice", To: "Bob", Method: "OPTIONS", Type: types.StepTypeSend},
			{Index: 1, From: "Bob", To: "Alice", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	endpoints := make(map[string]endpoint.Endpoint)
	for _, p := range td.Participants {
		ep := endpoint.NewDiago(p.Name)
		endpoints[p.Name] = ep
	}

	addrMap := make(map[string]string)
	for _, p := range td.Participants {
		addrMap[p.Name] = p.Bind
	}

	for _, p := range td.Participants {
		ep := endpoints[p.Name]
		if err := ep.Start(ctx, p); err != nil {
			t.Fatalf("start %s: %v", p.Name, err)
		}
		if dep, ok := ep.(*endpoint.Diago); ok {
			dep.SetTargetResolver(func(name string) string {
				return addrMap[name]
			})
		}
	}
	defer func() {
		for _, ep := range endpoints {
			_ = ep.Stop()
		}
	}()

	r := New(td, endpoints, nil)
	result := r.Run(ctx)

	for _, sr := range result.Steps {
		status := "PASS"
		if !sr.Passed {
			status = "FAIL"
		}
		t.Logf("  Step %d: %s [%s] (%v) err=%v", sr.Index, sr.Label, status, sr.Duration, sr.Error)
	}

	if !result.Passed {
		t.Fatalf("target resolution test failed: %v", result.Error)
	}

	t.Logf("Target resolution test passed in %v", result.Duration)
}
