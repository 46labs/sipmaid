package assert

import (
	"fmt"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

// EvaluateIdentity evaluates a STIR/SHAKEN identity assertion rule
// against the most recent Identity-header verification result captured
// on the receiving endpoint. A nil result means verification never ran
// — the rule fails with an explanatory message.
//
// Supported subjects:
//   - "verified":    equals true|false   (signature + cert chain check)
//   - "attestation": equals A|B|C        (ATIS-1000074 attest claim)
//   - "origid":      equals|present|matches the origid UUID
func EvaluateIdentity(rule types.AssertRule, result *types.STIRResult) Result {
	fail := func(msg string) Result {
		return Result{Rule: rule, Passed: false, Error: msg}
	}
	if result == nil {
		return fail("no STIR/SHAKEN verification ran on the receiving endpoint (missing stir_trust_anchors?)")
	}

	switch rule.Subject {
	case "verified":
		actual := boolStr(result.Verified)
		switch rule.Operator {
		case types.AssertEquals:
			passed := actual == strings.ToLower(rule.Value)
			r := Result{Rule: rule, Passed: passed, Actual: actual}
			if !passed && result.Error != nil {
				r.Error = result.Error.Error()
			}
			return r
		case types.AssertPresent:
			return Result{Rule: rule, Passed: result.Verified, Actual: actual}
		default:
			return fail(fmt.Sprintf("unsupported operator %q for identity.verified (valid: equals, present)", rule.Operator))
		}

	case "attestation":
		actual := result.Attest
		switch rule.Operator {
		case types.AssertEquals:
			passed := strings.EqualFold(actual, rule.Value)
			return Result{Rule: rule, Passed: passed, Actual: actual}
		case types.AssertPresent:
			return Result{Rule: rule, Passed: actual != "", Actual: actual}
		default:
			return fail(fmt.Sprintf("unsupported operator %q for identity.attestation (valid: equals, present)", rule.Operator))
		}

	case "origid":
		actual := result.Origid
		switch rule.Operator {
		case types.AssertEquals:
			return Result{Rule: rule, Passed: actual == rule.Value, Actual: actual}
		case types.AssertPresent:
			return Result{Rule: rule, Passed: actual != "", Actual: actual}
		case types.AssertMatches:
			return Result{Rule: rule, Passed: strings.Contains(actual, rule.Value), Actual: actual}
		default:
			return fail(fmt.Sprintf("unsupported operator %q for identity.origid (valid: equals, present, matches)", rule.Operator))
		}

	default:
		return fail(fmt.Sprintf("unknown identity subject %q (valid: verified, attestation, origid)", rule.Subject))
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
