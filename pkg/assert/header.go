package assert

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

// EvaluateHeader checks a header, or with a NAME[SEL].PART subject the
// parts of its values.
func EvaluateHeader(rule types.AssertRule, headers map[string]string) Result {
	if !Supported(rule) {
		return unsupported(rule)
	}
	hs, err := parseHeaderSubject(rule.Subject)
	if err != nil {
		return fail(rule, "", err.Error())
	}
	if hs.hasSelectorOrPart() {
		return evaluateHeaderValues(rule, hs, headers)
	}
	value, exists := HeaderValue(headers, rule.Subject)
	if rule.Operator != types.AssertCount {
		return compareHeader(rule, value, exists)
	}
	var values []string
	if exists {
		values = HeaderValues(rule.Subject, value)
	}
	return countValues(rule, rule.Subject, values)
}

func countValues(rule types.AssertRule, name string, values []string) Result {
	want, err := strconv.Atoi(rule.Value)
	if err != nil {
		return fail(rule, "", fmt.Sprintf("count needs an integer, got %q", rule.Value))
	}
	if got := len(values); got != want {
		return fail(rule, strconv.Itoa(got), fmt.Sprintf("expected %d %s value(s), got %d", want, name, got))
	}
	return pass(rule, strconv.Itoa(want))
}

// compareHeader applies a value operator to a header value, or to a part of
// one.
func compareHeader(rule types.AssertRule, value string, exists bool) Result {
	switch {
	case rule.Operator == types.AssertAbsent && exists:
		return fail(rule, value, fmt.Sprintf("header %q present but expected absent", rule.Subject))
	case rule.Operator == types.AssertAbsent:
		return pass(rule, "")
	case rule.Operator == types.AssertExcludes:
		return excludes(rule, value)
	case !exists:
		return fail(rule, "", fmt.Sprintf("header %q not present", rule.Subject))
	}
	if err := CheckPattern(rule); err != nil {
		return fail(rule, value, err.Error())
	}
	var ok bool
	switch rule.Operator {
	case types.AssertPresent:
		ok = true
	case types.AssertEquals:
		ok = value == rule.Value
	case types.AssertContains:
		ok = strings.Contains(value, rule.Value)
	case types.AssertMatches:
		ok, _ = filepath.Match(rule.Value, value)
	case types.AssertFormat:
		ok = regexp.MustCompile(rule.Value).MatchString(value)
	default:
		return unsupported(rule)
	}
	if !ok {
		return fail(rule, value, fmt.Sprintf("header %q value %q does not %s %q", rule.Subject, value, verbs[rule.Operator], rule.Value))
	}
	return pass(rule, value)
}

// excludes passes when no value of the header, its parameters dropped, is
// the rule's token. Values are HeaderValues': a list header's comma items,
// another header's rows.
func excludes(rule types.AssertRule, value string) Result {
	if !IsToken(rule.Value) {
		return fail(rule, value, fmt.Sprintf("excludes takes one token, got %q", rule.Value))
	}
	for _, v := range HeaderValues(rule.Subject, value) {
		if token, _, _ := strings.Cut(v, ";"); strings.TrimSpace(token) == rule.Value {
			return fail(rule, value, fmt.Sprintf("header %q value %q has %q", rule.Subject, value, rule.Value))
		}
	}
	return pass(rule, value)
}

// sipToken is RFC 3261 §25.1 token. A value outside it never equals a
// header value with its parameters dropped, so excludes would pass on
// anything.
var sipToken = regexp.MustCompile("^[A-Za-z0-9.!%*_+`'~-]+$")

// IsToken reports whether v is one SIP token.
func IsToken(v string) bool { return sipToken.MatchString(v) }

var verbs = map[types.AssertOp]string{
	types.AssertEquals: "equal", types.AssertContains: "contain",
	types.AssertMatches: "match pattern", types.AssertFormat: "match format",
}

// CSeqMethod is the method of a CSeq header value (RFC 3261 §20.16), upper
// case: "1 INVITE" gives "INVITE"; "" for a malformed or missing one.
func CSeqMethod(cseq string) string {
	if f := strings.Fields(cseq); len(f) >= 2 {
		return strings.ToUpper(f[len(f)-1])
	}
	return ""
}

// HeaderValue looks name up case-insensitively (RFC 3261 §7.3.1).
func HeaderValue(headers map[string]string, name string) (string, bool) {
	if v, ok := headers[name]; ok {
		return v, true
	}
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return "", false
}

// listHeaders are the headers whose grammar is a comma list (RFC 3261 §20
// and the extensions that define one), so repeated rows combine into one
// value with ", " (§7.3.1). Any other header keeps its rows apart: a comma
// can be part of its value (Date, the Digest auth headers).
var listHeaders = map[string]bool{
	"accept": true, "accept-encoding": true, "accept-language": true, "alert-info": true,
	"allow": true, "call-info": true, "contact": true, "content-encoding": true,
	"content-language": true, "error-info": true, "in-reply-to": true, "proxy-require": true,
	"record-route": true, "require": true, "route": true, "supported": true,
	"unsupported": true, "via": true, "warning": true,
	"allow-events": true, "path": true, "service-route": true, "history-info": true,
	"p-asserted-identity": true, "p-preferred-identity": true, "p-associated-uri": true,
	"reason": true, "accept-contact": true, "reject-contact": true, "request-disposition": true,
	"security-client": true, "security-server": true, "security-verify": true,
	"geolocation": true, "diversion": true, "feature-caps": true, "recv-info": true,
	"resource-priority": true, "accept-resource-priority": true, "user-to-user": true,
	"p-early-media": true, "p-visited-network-id": true, "p-media-authorization": true,
	"p-access-network-info": true, "policy-id": true, "permission-missing": true,
	"trigger-consent": true, "authentication-info": true,
}

// IsListHeader reports a header whose repeated rows combine with ", ".
func IsListHeader(name string) bool { return listHeaders[strings.ToLower(name)] }

// HeaderSeparator joins repeated rows of name in a captured value.
func HeaderSeparator(name string) string {
	if IsListHeader(name) {
		return ", "
	}
	return "\n"
}

// HeaderValues splits a present header's captured value into its values: a
// list header's comma list, any other header's rows, empty ones included.
func HeaderValues(name, value string) []string {
	if IsListHeader(name) {
		return splitHeaderValues(value)
	}
	return strings.Split(value, "\n")
}

// splitHeaderValues splits a header's comma list, ignoring commas inside
// quoted strings and angle brackets (RFC 3261 §7.3.1, §25.1).
func splitHeaderValues(v string) []string {
	var out []string
	start, quoted, angle := 0, false, false
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c == '\\' && quoted:
			i++
		case c == '"':
			quoted = !quoted
		case c == '<' && !quoted:
			angle = true
		case c == '>' && !quoted:
			angle = false
		case c == ',' && !quoted && !angle:
			out = append(out, strings.TrimSpace(v[start:i]))
			start = i + 1
		}
	}
	out = append(out, strings.TrimSpace(v[start:]))
	return slices.DeleteFunc(out, func(s string) bool { return s == "" })
}

func EvaluateAllow(rule types.AssertRule, allow string) Result {
	methods := splitHeaderValues(allow)
	switch rule.Operator {
	case types.AssertContains:
		missing := slices.DeleteFunc(splitHeaderValues(rule.Value), func(m string) bool { return slices.Contains(methods, m) })
		if len(missing) > 0 {
			return fail(rule, allow, "Allow missing: "+strings.Join(missing, ", "))
		}
		return pass(rule, allow)
	case types.AssertAbsent:
		if m := strings.TrimSpace(rule.Value); slices.Contains(methods, m) {
			return fail(rule, allow, fmt.Sprintf("Allow contains %q but expected absent", m))
		}
		return pass(rule, allow)
	default:
		return unsupported(rule)
	}
}
