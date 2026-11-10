package runner

import (
	"errors"
	"testing"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// TestGetSTIRResultRouting exercises Round 13 Finding #7: a STIR
// verification result must come from the endpoint that actually
// VERIFIED the INVITE, not whichever endpoint happens to have a
// stale LastReceivedSTIR. The router uses RFC 3261 §8.1.1.5 CSeq
// on the receiver to distinguish "200 to INVITE" from "200 to BYE".
func TestGetSTIRResultRouting(t *testing.T) {
	t.Parallel()

	uac := endpoint.NewMock("UAC")
	uas := endpoint.NewMock("UAS")

	// Plant DIFFERENT STIR results so misrouting picks distinguishable values.
	uacStaleResult := &types.STIRResult{
		Verified: true,
		Attest:   "C",
		OrigTN:   "+19998887777", // attacker number from hypothetical earlier call
	}
	uasFreshResult := &types.STIRResult{
		Verified: true,
		Attest:   "A",
		OrigTN:   "+15551234567",
	}
	uac.SetLastReceivedSTIR(uacStaleResult)
	uas.SetLastReceivedSTIR(uasFreshResult)

	endpoints := map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}
	r := New(&types.TestDefinition{}, endpoints, variables.New())

	tests := []struct {
		name         string
		step         types.Step
		recvHeaders  map[string]string // headers on the response receiver
		recvEndpoint string
		wantNil      bool
		wantOrigTN   string
		wantAttest   string
	}{
		{
			name:       "INVITE request step routes to step.To (UAS)",
			step:       types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			wantOrigTN: uasFreshResult.OrigTN,
			wantAttest: uasFreshResult.Attest,
		},
		{
			name:         "200 OK to INVITE routes to step.From (UAS)",
			step:         types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse},
			recvHeaders:  map[string]string{"CSeq": "1 INVITE"},
			recvEndpoint: "UAC",
			wantOrigTN:   uasFreshResult.OrigTN,
			wantAttest:   uasFreshResult.Attest,
		},
		{
			name:         "180 Ringing (provisional to INVITE) also routes via CSeq",
			step:         types.Step{From: "UAS", To: "UAC", StatusCode: 180, Type: types.StepTypeResponse},
			recvHeaders:  map[string]string{"CSeq": "1 INVITE"},
			recvEndpoint: "UAC",
			wantOrigTN:   uasFreshResult.OrigTN,
			wantAttest:   uasFreshResult.Attest,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.recvEndpoint != "" {
				endpoints[tc.recvEndpoint].(*endpoint.Mock).SetLastReceived(tc.recvHeaders, nil)
			}
			got := r.getSTIRResult(tc.step)
			if tc.wantNil {
				if got != nil {
					t.Errorf("got %+v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("getSTIRResult = nil, want OrigTN=%q Attest=%q", tc.wantOrigTN, tc.wantAttest)
			}
			if got.OrigTN != tc.wantOrigTN {
				t.Errorf("OrigTN = %q, want %q (routing leaked the wrong endpoint's stale result)", got.OrigTN, tc.wantOrigTN)
			}
			if got.Attest != tc.wantAttest {
				t.Errorf("Attest = %q, want %q (misrouted?)", got.Attest, tc.wantAttest)
			}
		})
	}
}

// TestGetSTIRResultResponseToBYE is the codex-flagged case: a 200 OK
// response whose CSeq says "BYE" must NOT surface the responder's
// STIR result from the earlier INVITE. The runner reads the CSeq
// header per RFC 3261 §8.1.1.5 / §17.1.3 to disambiguate.
func TestGetSTIRResultResponseToBYE(t *testing.T) {
	t.Parallel()

	uas := endpoint.NewMock("UAS")
	uac := endpoint.NewMock("UAC")
	// UAS holds a STIR result from when it verified the INVITE earlier
	// in the same call.
	uas.SetLastReceivedSTIR(&types.STIRResult{
		Verified: true, OrigTN: "+15551234567", Attest: "A",
	})

	endpoints := map[string]endpoint.Endpoint{"UAS": uas, "UAC": uac}
	r := New(&types.TestDefinition{}, endpoints, variables.New())

	cases := []struct {
		name     string
		cseq     string
		wantNil  bool
		wantOrig string
	}{
		{
			name:     "CSeq 1 INVITE — surface result",
			cseq:     "1 INVITE",
			wantOrig: "+15551234567",
		},
		{
			name:    "CSeq 2 BYE — return nil (stale STIR not surfaced)",
			cseq:    "2 BYE",
			wantNil: true,
		},
		{
			name:    "CSeq 3 OPTIONS — return nil",
			cseq:    "3 OPTIONS",
			wantNil: true,
		},
		{
			name:    "missing CSeq header — return nil",
			cseq:    "",
			wantNil: true,
		},
		{
			name:    "malformed CSeq — return nil",
			cseq:    "garbage",
			wantNil: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			headers := map[string]string{}
			if tc.cseq != "" {
				headers["CSeq"] = tc.cseq
			}
			uac.SetLastReceived(headers, nil)
			step := types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}
			got := r.getSTIRResult(step)
			if tc.wantNil {
				if got != nil {
					t.Errorf("got %+v on CSeq %q, want nil (stale STIR leak)", got, tc.cseq)
				}
				return
			}
			if got == nil {
				t.Fatalf("getSTIRResult = nil on CSeq %q, want a result", tc.cseq)
			}
			if got.OrigTN != tc.wantOrig {
				t.Errorf("OrigTN = %q, want %q", got.OrigTN, tc.wantOrig)
			}
		})
	}
}

// TestGetSTIRResultResponseToDUT covers passthrough flows where the
// response is sent to an uncontrolled DUT (so step.To is not in
// r.endpoints). The CSeq must still be discoverable from the
// controlled SENDER's LastSentHeaders — mirroring the fallback the
// rest of the assertion pipeline already uses (getAssertionContext).
func TestGetSTIRResultResponseToDUT(t *testing.T) {
	t.Parallel()

	uas := endpoint.NewMock("UAS")
	uas.SetLastReceivedSTIR(&types.STIRResult{
		Verified: true, OrigTN: "+15551234567", Attest: "A",
	})

	t.Run("UAS->>DUT: 200 OK (response to INVITE) — uses sender's CSeq", func(t *testing.T) {
		// Only UAS is controlled; DUT is uncontrolled (not in map).
		uas.SetLastSent(map[string]string{"CSeq": "1 INVITE"}, nil)

		r := New(&types.TestDefinition{},
			map[string]endpoint.Endpoint{"UAS": uas},
			variables.New())

		step := types.Step{From: "UAS", To: "DUT", StatusCode: 200, Type: types.StepTypeResponse}
		got := r.getSTIRResult(step)
		if got == nil {
			t.Fatalf("DUT-as-receiver should fall back to sender's LastSentHeaders for CSeq; got nil")
		}
		if got.OrigTN != "+15551234567" {
			t.Errorf("OrigTN = %q, want +15551234567", got.OrigTN)
		}
	})

	t.Run("UAS->>DUT: 200 OK (response to BYE) — still gates correctly", func(t *testing.T) {
		// Sender CSeq says BYE, so even though receiver is DUT, we
		// must NOT surface the STIR result.
		uas.SetLastSent(map[string]string{"CSeq": "2 BYE"}, nil)

		r := New(&types.TestDefinition{},
			map[string]endpoint.Endpoint{"UAS": uas},
			variables.New())

		step := types.Step{From: "UAS", To: "DUT", StatusCode: 200, Type: types.StepTypeResponse}
		if got := r.getSTIRResult(step); got != nil {
			t.Errorf("DUT-receiver BYE response surfaced STIR: %+v, want nil", got)
		}
	})
}

// TestGetSTIRResultUnknownEndpoint confirms routing returns nil
// rather than panicking when the target endpoint name is unknown.
func TestGetSTIRResultUnknownEndpoint(t *testing.T) {
	t.Parallel()

	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{}, variables.New())
	got := r.getSTIRResult(types.Step{From: "Nope", To: "AlsoNope", Method: "INVITE", Type: types.StepTypeSend})
	if got != nil {
		t.Errorf("getSTIRResult on unknown endpoints = %+v, want nil", got)
	}
}

// TestGetSTIRResultNoVerification confirms the runner surfaces a
// rejection result (Verified=false) intact — the @assert.identity.verified
// equals false path.
func TestGetSTIRResultNoVerification(t *testing.T) {
	t.Parallel()

	uas := endpoint.NewMock("UAS")
	uas.SetLastReceivedSTIR(&types.STIRResult{Verified: false, Error: errors.New("no Identity header")})
	uac := endpoint.NewMock("UAC")
	uac.SetLastReceived(map[string]string{"CSeq": "1 INVITE"}, nil)

	r := New(&types.TestDefinition{},
		map[string]endpoint.Endpoint{"UAS": uas, "UAC": uac},
		variables.New())
	got := r.getSTIRResult(types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse})
	if got == nil {
		t.Fatalf("expected the rejection result, got nil")
	}
	if got.Verified {
		t.Fatalf("got Verified=true on a rejection result")
	}
	if got.Error == nil {
		t.Fatalf("expected Error to be propagated")
	}
}

// TestGetSTIRResultNonInviteRequestReturnsNil enforces that a non-INVITE
// request step does NOT surface the endpoint's prior INVITE verification
// result. STIR Identity headers only ride on INVITE.
func TestGetSTIRResultNonInviteRequestReturnsNil(t *testing.T) {
	t.Parallel()

	uas := endpoint.NewMock("UAS")
	uas.SetLastReceivedSTIR(&types.STIRResult{Verified: true, OrigTN: "+15551234567"})

	r := New(&types.TestDefinition{},
		map[string]endpoint.Endpoint{"UAS": uas},
		variables.New())

	nonInvite := []string{"BYE", "OPTIONS", "INFO", "CANCEL", "REGISTER"}
	for _, m := range nonInvite {
		t.Run(m, func(t *testing.T) {
			step := types.Step{From: "UAC", To: "UAS", Method: m, Type: types.StepTypeSend}
			if got := r.getSTIRResult(step); got != nil {
				t.Errorf("got %+v on non-INVITE %s, want nil (stale STIR leakage)", got, m)
			}
		})
	}
}
