package assert

import (
	"crypto/tls"
	"fmt"
	"regexp"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

// tlsVersionName maps TLS version constants to human-readable names.
var tlsVersionName = map[uint16]string{
	tls.VersionTLS10: "1.0",
	tls.VersionTLS11: "1.1",
	tls.VersionTLS12: "1.2",
	tls.VersionTLS13: "1.3",
}

// tlsVersionNumber maps human-readable version strings to TLS version constants.
var tlsVersionNumber = map[string]uint16{
	"1.0": tls.VersionTLS10,
	"1.1": tls.VersionTLS11,
	"1.2": tls.VersionTLS12,
	"1.3": tls.VersionTLS13,
}

// EvaluateTLS evaluates a TLS assertion rule against a tls.ConnectionState.
// If state is nil, the assertion fails with "no TLS connection state available".
func EvaluateTLS(rule types.AssertRule, state *tls.ConnectionState) Result {
	fail := func(msg string) Result {
		return Result{Rule: rule, Passed: false, Error: msg}
	}

	if state == nil {
		return fail("no TLS connection state available")
	}

	switch rule.Subject {
	case "version":
		return evaluateTLSVersion(rule, state, fail)
	case "cipher":
		return evaluateTLSCipher(rule, state, fail)
	case "sni":
		return evaluateTLSSNI(rule, state, fail)
	default:
		return fail(fmt.Sprintf("unknown TLS subject %q (valid: version, cipher, sni)", rule.Subject))
	}
}

func evaluateTLSVersion(rule types.AssertRule, state *tls.ConnectionState, fail func(string) Result) Result {
	actual := tlsVersionName[state.Version]
	if actual == "" {
		actual = fmt.Sprintf("0x%04x", state.Version)
	}

	switch rule.Operator {
	case types.AssertEquals:
		passed := actual == rule.Value
		return Result{Rule: rule, Passed: passed, Actual: actual}

	case types.AssertRange:
		// Only ">=X.Y" is supported.
		if !strings.HasPrefix(rule.Value, ">=") {
			return fail(fmt.Sprintf("unsupported range expression %q — only >=X.Y is supported", rule.Value))
		}
		minStr := strings.TrimPrefix(rule.Value, ">=")
		minVer, ok := tlsVersionNumber[minStr]
		if !ok {
			return fail(fmt.Sprintf("unsupported range expression %q — unknown TLS version %q", rule.Value, minStr))
		}
		passed := state.Version >= minVer
		return Result{Rule: rule, Passed: passed, Actual: actual}

	default:
		return fail(fmt.Sprintf("unsupported operator %q for TLS subject \"version\" (valid: equals, range)", rule.Operator))
	}
}

func evaluateTLSCipher(rule types.AssertRule, state *tls.ConnectionState, fail func(string) Result) Result {
	actual := tls.CipherSuiteName(state.CipherSuite)

	switch rule.Operator {
	case types.AssertEquals:
		passed := actual == rule.Value
		return Result{Rule: rule, Passed: passed, Actual: actual}

	case types.AssertContains:
		passed := strings.Contains(actual, rule.Value)
		return Result{Rule: rule, Passed: passed, Actual: actual}

	default:
		return fail(fmt.Sprintf("unsupported operator %q for TLS subject \"cipher\" (valid: equals, contains)", rule.Operator))
	}
}

func evaluateTLSSNI(rule types.AssertRule, state *tls.ConnectionState, fail func(string) Result) Result {
	actual := state.ServerName

	switch rule.Operator {
	case types.AssertEquals:
		passed := actual == rule.Value
		return Result{Rule: rule, Passed: passed, Actual: actual}

	case types.AssertContains:
		passed := strings.Contains(actual, rule.Value)
		return Result{Rule: rule, Passed: passed, Actual: actual}

	case types.AssertMatches:
		re, err := regexp.Compile(rule.Value)
		if err != nil {
			return fail(fmt.Sprintf("invalid regex %q: %v", rule.Value, err))
		}
		passed := re.MatchString(actual)
		return Result{Rule: rule, Passed: passed, Actual: actual}

	default:
		return fail(fmt.Sprintf("unsupported operator %q for TLS subject \"sni\" (valid: equals, contains, matches)", rule.Operator))
	}
}
