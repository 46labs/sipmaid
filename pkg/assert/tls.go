package assert

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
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
	if !Supported(rule) {
		return unsupported(rule)
	}

	switch rule.Subject {
	case "version":
		return evaluateTLSVersion(rule, state, fail)
	case "cipher":
		return evaluateTLSCipher(rule, state, fail)
	case "sni":
		return evaluateTLSSNI(rule, state, fail)
	case "cert_valid_for", "cert_names":
		return evaluateTLSCert(rule, state)
	default:
		return fail(fmt.Sprintf("unknown TLS subject %q (valid: version, cipher, sni, cert_valid_for, cert_names)", rule.Subject))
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

// evaluateTLSCert checks the peer certificate: cert_valid_for HOST matches a
// DNS SAN or the CN with the one-label wildcard rule (RFC 6125), an IP host
// failing; cert_names contains NAME finds it among the CN and DNS SANs.
func evaluateTLSCert(rule types.AssertRule, state *tls.ConnectionState) Result {
	if len(state.PeerCertificates) == 0 {
		return Result{Rule: rule, Error: "the peer presented no certificate"}
	}
	cert := state.PeerCertificates[0]
	names := certNames(cert)
	actual := strings.Join(names, ", ")
	if rule.Subject == "cert_names" {
		ok := slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, rule.Value) })
		res := Result{Rule: rule, Passed: ok, Actual: actual}
		if !ok {
			res.Error = fmt.Sprintf("certificate names do not include %q", rule.Value)
		}
		return res
	}
	host := rule.Value
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return Result{Rule: rule, Actual: actual, Error: fmt.Sprintf("%s is an IP address, not an FQDN", host)}
	}
	if cert.VerifyHostname(host) == nil {
		return Result{Rule: rule, Passed: true, Actual: actual}
	}
	// VerifyHostname reads SANs only; the CN goes through it as the sole name.
	cn := *cert
	cn.DNSNames, cn.IPAddresses = []string{cert.Subject.CommonName}, nil
	if cert.Subject.CommonName != "" && cn.VerifyHostname(host) == nil {
		return Result{Rule: rule, Passed: true, Actual: actual}
	}
	return Result{Rule: rule, Actual: actual, Error: fmt.Sprintf("certificate is not valid for %s", host)}
}

func certNames(cert *x509.Certificate) []string {
	var names []string
	if cert.Subject.CommonName != "" {
		names = append(names, cert.Subject.CommonName)
	}
	return append(names, cert.DNSNames...)
}
