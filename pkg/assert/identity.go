package assert

import (
	"fmt"
	"path/filepath"
	"strconv"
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
//   - "origid":      equals|present|matches (glob) the origid UUID
//   - "spc":         equals|present|matches (glob) the signing cert's SPC
func EvaluateIdentity(rule types.AssertRule, result *types.STIRResult) Result {
	if result == nil {
		return fail(rule, "", "no STIR/SHAKEN verification ran on the receiving endpoint (missing stir_trust_anchors?)")
	}

	switch rule.Subject {
	case "verified":
		actual := strconv.FormatBool(result.Verified)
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
			return fail(rule, "", fmt.Sprintf("unsupported operator %q for identity.verified (valid: equals, present)", rule.Operator))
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
			return fail(rule, "", fmt.Sprintf("unsupported operator %q for identity.attestation (valid: equals, present)", rule.Operator))
		}

	case "origid":
		return identityValue(rule, result.Origid)
	case "spc":
		return identityValue(rule, result.SPC)

	default:
		return fail(rule, "", fmt.Sprintf("unknown identity subject %q (valid: verified, attestation, origid, spc)", rule.Subject))
	}
}

// identityValue judges a string the verification reported: equals,
// present, or matches as a glob, as header values are.
func identityValue(rule types.AssertRule, actual string) Result {
	var ok bool
	switch rule.Operator {
	case types.AssertEquals:
		ok = actual == rule.Value
	case types.AssertPresent:
		ok = actual != ""
	case types.AssertMatches:
		if err := CheckPattern(rule); err != nil {
			return fail(rule, actual, err.Error())
		}
		ok, _ = filepath.Match(rule.Value, actual)
	default:
		return fail(rule, "", fmt.Sprintf("unsupported operator %q for identity.%s (valid: equals, present, matches)", rule.Operator, rule.Subject))
	}
	return Result{Rule: rule, Passed: ok, Actual: actual}
}
