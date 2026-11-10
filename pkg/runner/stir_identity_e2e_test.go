package runner

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// TestRunnerIdentityAssertionPipeline drives @assert.identity.* through
// the full pipeline: Mermaid source → parser → runner → EvaluateIdentity.
// Closes Round 13 Finding #8 — until now, parser had the branch but no
// scenario test demonstrated the assertion flows correctly end-to-end.
func TestRunnerIdentityAssertionPipeline(t *testing.T) {
	t.Parallel()

	source := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @timeout 5s

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %% @assert.identity.verified equals true
  %% @assert.identity.attestation equals A
  %% @assert.identity.origid equals abc-123
  UAS->>UAC: 200 OK
`
	td, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	// Confirm the parser actually produced 3 identity assertions on the
	// INVITE step — anchors the test against the parser branch.
	if len(td.Steps[0].Assertions) != 3 {
		t.Fatalf("INVITE step should have 3 identity assertions, got %d", len(td.Steps[0].Assertions))
	}
	for i, rule := range td.Steps[0].Assertions {
		if rule.Domain != types.AssertIdentity {
			t.Errorf("assertion %d: Domain = %q, want AssertIdentity", i, rule.Domain)
		}
	}

	// Build mocks. UAS holds the verification result that came from the
	// (mock) inbound INVITE; this is what EvaluateIdentity will see.
	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	uas.SetLastReceivedSTIR(&types.STIRResult{
		Verified: true,
		Attest:   "A",
		Origid:   "abc-123",
		OrigTN:   "+15551234567",
		DestTNs:  []string{"+18005551234"},
	})
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, variables.New())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := r.Run(ctx)

	if !result.Passed {
		t.Fatalf("expected suite to pass; error=%v assertions=%+v", result.Error, result.Assertions)
	}
	identityCount := 0
	for _, ar := range result.Assertions {
		if ar.Result.Rule.Domain != types.AssertIdentity {
			continue
		}
		identityCount++
		if !ar.Result.Passed {
			t.Errorf("identity assertion failed: rule=%+v err=%q", ar.Result.Rule, ar.Result.Error)
		}
	}
	if identityCount != 3 {
		t.Fatalf("expected 3 identity assertions evaluated, got %d", identityCount)
	}
}

// TestRunnerIdentityAssertionFailsWhenWrong drives a scenario where the
// STIR result on the receiving endpoint disagrees with the assertion.
// The run must fail with the rule reporting Passed=false — proving the
// assertion is not silently passing.
func TestRunnerIdentityAssertionFailsWhenWrong(t *testing.T) {
	t.Parallel()

	source := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @timeout 5s

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %% @assert.identity.attestation equals A
  UAS->>UAC: 200 OK
`
	td, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	uas.SetLastReceivedSTIR(&types.STIRResult{
		Verified: true,
		Attest:   "C", // assertion says A — should fail.
		OrigTN:   "+15551234567",
		DestTNs:  []string{"+18005551234"},
	})
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, variables.New())
	result := r.Run(context.Background())

	if result.Passed {
		t.Fatalf("expected suite to fail because Attest=C != assertion's A")
	}
	var foundIdentityFail bool
	for _, ar := range result.Assertions {
		if ar.Result.Rule.Domain == types.AssertIdentity && !ar.Result.Passed {
			foundIdentityFail = true
			if ar.Result.Actual != "C" {
				t.Errorf("expected Actual=%q, got %q", "C", ar.Result.Actual)
			}
		}
	}
	if !foundIdentityFail {
		t.Fatalf("expected at least one failing identity assertion")
	}
}

// TestRunnerIdentityAssertionMissingResultFails confirms the friendly
// failure case: @assert.identity.verified on a step where the receiver
// never ran STIR verification (e.g. stir_trust_anchors not configured)
// must fail, not silently pass.
func TestRunnerIdentityAssertionMissingResultFails(t *testing.T) {
	t.Parallel()

	source := `sequenceDiagram
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @timeout 5s

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %% @assert.identity.verified equals true
  UAS->>UAC: 200 OK
`
	td, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")
	// UAS deliberately has NO STIR result (LastReceivedSTIR returns nil)
	uac.QueueResponse(types.Step{StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})

	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, variables.New())
	result := r.Run(context.Background())

	if result.Passed {
		t.Fatalf("expected suite to fail when no STIR verification ran")
	}
	// "Fail loud" means the assertion must carry an explanatory error
	// string pointing the user at the missing config, not just a quiet
	// Passed=false. EvaluateIdentity returns a specific message for
	// the nil-result case.
	const wantErrSubstr = "no STIR/SHAKEN verification ran"
	var sawIdentityFail, sawExplanatoryError bool
	for _, ar := range result.Assertions {
		if ar.Result.Rule.Domain == types.AssertIdentity {
			sawIdentityFail = sawIdentityFail || !ar.Result.Passed
			if !ar.Result.Passed && strings.Contains(ar.Result.Error, wantErrSubstr) {
				sawExplanatoryError = true
			}
		}
	}
	if !sawIdentityFail {
		t.Fatalf("identity assertion passed on nil STIR result — should have failed")
	}
	if !sawExplanatoryError {
		t.Errorf("expected identity assertion error containing %q — fail-loud diagnostic missing", wantErrSubstr)
	}
}
