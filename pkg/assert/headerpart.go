package assert

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/emiago/sipgo/sip"

	"github.com/46labs/sipmaid/pkg/types"
)

// requestURI is the subject name @assert.ruri evaluates under.
const requestURI = "Request-URI"

var headerParts = []string{"uri", "scheme", "user", "host", "port", "hosttype", "display"}

// headerSubject is a header assertion subject, NAME[SEL].PART. sel is "" for
// the first value, "*" for every value, or a 1-based index; part is "" for
// the whole value.
type headerSubject struct {
	name, sel, part string
}

// token is an RFC 3261 §25.1 token, the grammar of a parameter name.
var token = regexp.MustCompile("^[A-Za-z0-9.!%*_+`'~-]+$")

func isPart(p string) bool {
	if name, ok := strings.CutPrefix(p, "param."); ok {
		return token.MatchString(name)
	}
	if name, ok := strings.CutPrefix(p, "uriparam."); ok {
		return token.MatchString(name)
	}
	return slices.Contains(headerParts, p)
}

// parseHeaderSubject splits a subject into name, selector and part. A
// subject with neither is a plain header name. Before a selector the name
// may hold dots (`X-A.B[1]`); without one a dot starts a part, so a
// misspelled part cannot pass as an absent header named after it.
func parseHeaderSubject(s string) (headerSubject, error) {
	if i := strings.IndexByte(s, '['); i >= 0 {
		j := strings.IndexByte(s[i:], ']')
		if j < 0 {
			return headerSubject{}, fmt.Errorf("subject %q: unclosed [", s)
		}
		hs := headerSubject{name: s[:i], sel: s[i+1 : i+j]}
		if hs.name == "" {
			return headerSubject{}, fmt.Errorf("subject %q: no header name", s)
		}
		if n, err := strconv.Atoi(hs.sel); hs.sel != "*" && (err != nil || n < 1) {
			return headerSubject{}, fmt.Errorf("subject %q: selector is * or an index from 1", s)
		}
		rest := s[i+j+1:]
		if rest != "" {
			hs.part = strings.TrimPrefix(rest, ".")
			if !strings.HasPrefix(rest, ".") || !isPart(hs.part) {
				return headerSubject{}, fmt.Errorf("subject %q: unknown part %q", s, rest)
			}
		}
		return hs, nil
	}
	name, part, dotted := strings.Cut(s, ".")
	if name == "" {
		return headerSubject{}, fmt.Errorf("subject %q: no header name", s)
	}
	if !dotted {
		return headerSubject{name: s}, nil
	}
	if !isPart(part) {
		return headerSubject{}, fmt.Errorf("subject %q: unknown part %q (a header name with a dot takes a selector: %s[1])", s, part, s)
	}
	return headerSubject{name: name, part: part}, nil
}

// hasSelectorOrPart reports a subject that reads values, not the header.
func (hs headerSubject) hasSelectorOrPart() bool { return hs.sel != "" || hs.part != "" }

// errAbsent is a part the value does not carry: a parameter, or an omitted
// user, port, display name or host.
var errAbsent = errors.New("not present")

// headerPart extracts part from one value of header name.
func headerPart(name, value, part string) (string, error) {
	value = strings.TrimSpace(value)
	if part == "" {
		return value, nil
	}
	var uri sip.Uri
	var params sip.HeaderParams
	display := ""
	switch {
	case strings.EqualFold(name, requestURI):
		if err := sip.ParseUri(value, &uri); err != nil {
			return "", err
		}
		params = uri.UriParams
	case strings.EqualFold(name, "Via"):
		h, err := sip.DefaultHeadersParser()["via"]([]byte("via"), value)
		if err != nil {
			return "", err
		}
		via := h.(*sip.ViaHeader)
		uri, params = sip.Uri{Scheme: via.Transport, Host: via.Host, Port: via.Port}, via.Params
	default:
		d, err := sip.ParseAddressValue(value, &uri, &params)
		if err != nil {
			return "", err
		}
		display = d
	}
	wildcard := uri.Wildcard || uri.Host == "*"
	// Bare, as sipgo's Via parser gives it, so hosts compare across headers.
	uri.Host = strings.Trim(uri.Host, "[]")
	switch {
	case wildcard && part == "uri":
		return "*", nil
	case wildcard && !strings.Contains(part, "param."):
		return "", errAbsent // Contact: * carries no URI parts
	case part == "uri":
		return uri.String(), nil
	case part == "scheme":
		return uri.Scheme, nil
	case part == "user":
		return present(uri.User)
	case part == "host":
		return present(uri.Host)
	case part == "port":
		if uri.Port == 0 {
			return "", errAbsent
		}
		return strconv.Itoa(uri.Port), nil
	case part == "hosttype" && uri.Host == "":
		return "", errAbsent
	case part == "hosttype":
		ip := net.ParseIP(uri.Host)
		switch {
		case ip != nil && strings.Contains(uri.Host, ":"):
			return "ipv6", nil // a mapped ::ffff:a.b.c.d is still an IPv6 literal
		case ip != nil:
			return "ipv4", nil
		case isDNSName(uri.Host):
			return "fqdn", nil
		}
		return "", fmt.Errorf("host %q is neither an IP address nor a DNS name", uri.Host)
	case part == "display":
		return present(strings.Trim(display, `"`))
	case strings.HasPrefix(part, "uriparam."):
		return param(uri.UriParams, strings.TrimPrefix(part, "uriparam."))
	default:
		return param(params, strings.TrimPrefix(part, "param."))
	}
}

var dnsLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func present(v string) (string, error) {
	if v == "" {
		return "", errAbsent
	}
	return v, nil
}

// isDNSName reports a host that is a DNS name (RFC 1123 §2.1 labels).
func isDNSName(h string) bool {
	h = strings.TrimSuffix(h, ".")
	if h == "" || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

// param looks a parameter up case-insensitively (RFC 3261 §19.1.4).
func param(params sip.HeaderParams, name string) (string, error) {
	for _, kv := range params {
		if strings.EqualFold(kv.K, name) {
			return kv.V, nil
		}
	}
	return "", errAbsent
}

// evaluateHeaderValues checks a NAME[SEL].PART subject: the selected value,
// or with [*] every value (none passes: presence is its own assertion).
func evaluateHeaderValues(rule types.AssertRule, hs headerSubject, headers map[string]string) Result {
	if err := ambiguous(rule.Subject, hs, headers); err != nil {
		return Result{Rule: rule, Error: err.Error()}
	}
	raw, exists := HeaderValue(headers, hs.name)
	var values []string
	if exists {
		values = HeaderValues(hs.name, raw)
	}
	if hs.sel == "*" && hs.part == "" && rule.Operator == types.AssertCount {
		return countValues(rule, hs.name, values)
	}
	if hs.sel == "*" {
		if len(values) == 0 {
			if err := CheckPattern(rule); err != nil {
				return Result{Rule: rule, Error: err.Error()}
			}
			return Result{Rule: rule, Passed: true, Actual: "no values"}
		}
		actual := make([]string, 0, len(values))
		for i, v := range values {
			res := evaluateHeaderValue(rule, hs, v, true)
			actual = append(actual, res.Actual)
			if !res.Passed {
				res.Error = fmt.Sprintf("value %d: %s", i+1, res.Error)
				return res
			}
		}
		return Result{Rule: rule, Passed: true, Actual: strings.Join(actual, ", ")}
	}
	n := 1
	if hs.sel != "" {
		n, _ = strconv.Atoi(hs.sel)
	}
	switch {
	case n <= len(values):
	case hs.sel != "":
		// An explicit index names a value that must exist.
		return Result{Rule: rule, Error: fmt.Sprintf("%s has %d value(s), no value %d", hs.name, len(values), n)}
	default:
		return compareHeader(rule, "", false)
	}
	return evaluateHeaderValue(rule, hs, values[n-1], true)
}

func evaluateHeaderValue(rule types.AssertRule, hs headerSubject, value string, exists bool) Result {
	got, err := headerPart(hs.name, value, hs.part)
	switch {
	case errors.Is(err, errAbsent):
		return compareHeader(rule, "", false)
	case err != nil:
		return Result{Rule: rule, Actual: value, Error: fmt.Sprintf("%s value %q: %v", hs.name, value, err)}
	}
	return compareHeader(rule, got, exists)
}

// CheckPattern reports a matches glob or format regex that does not compile.
func CheckPattern(rule types.AssertRule) error {
	switch rule.Operator {
	case types.AssertMatches:
		if _, err := filepath.Match(rule.Value, ""); err != nil {
			return fmt.Errorf("invalid glob pattern %q: %w", rule.Value, err)
		}
	case types.AssertFormat:
		if _, err := regexp.Compile(rule.Value); err != nil {
			return fmt.Errorf("invalid format regex %q: %w", rule.Value, err)
		}
	}
	return nil
}

// ambiguous reports a NAME.PART subject the message also carries as a header
// literally named that: it could mean either.
func ambiguous(subject string, hs headerSubject, headers map[string]string) error {
	if hs.sel != "" || hs.part == "" {
		return nil
	}
	if _, ok := HeaderValue(headers, subject); ok {
		return fmt.Errorf("subject %q is ambiguous: the message has a header of that name; write %s[1] for it or %s[1].%s for the part", subject, subject, hs.name, hs.part)
	}
	return nil
}

var msgRef = regexp.MustCompile(`\{msg\.([^}]+)\}`)

// incompleteRef reports a {msg. that is not a whole {msg.SUBJECT}.
func incompleteRef(value string) error {
	if strings.Count(value, "{msg.") != len(msgRef.FindAllString(value, -1)) {
		return fmt.Errorf("%q has an incomplete {msg.…} reference", value)
	}
	return nil
}

// ResolveMessageRefs replaces each {msg.SUBJECT} in value with that subject's
// value in headers (one value: no [*]).
func ResolveMessageRefs(value string, headers map[string]string) (string, error) {
	if err := incompleteRef(value); err != nil {
		return value, err
	}
	var firstErr error
	out := msgRef.ReplaceAllStringFunc(value, func(ref string) string {
		subject := msgRef.FindStringSubmatch(ref)[1]
		got, err := resolveMessageRef(subject, headers)
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", ref, err)
		}
		return got
	})
	return out, firstErr
}

func resolveMessageRef(subject string, headers map[string]string) (string, error) {
	hs, err := parseHeaderSubject(subject)
	if err != nil {
		return "", err
	}
	if hs.sel == "*" {
		return "", errors.New("a reference names one value, not [*]")
	}
	if err := ambiguous(subject, hs, headers); err != nil {
		return "", err
	}
	raw, ok := HeaderValue(headers, hs.name)
	if !ok {
		return "", fmt.Errorf("no %s header", hs.name)
	}
	values := HeaderValues(hs.name, raw)
	n := 1
	if hs.sel != "" {
		n, _ = strconv.Atoi(hs.sel)
	}
	if n > len(values) {
		return "", fmt.Errorf("%s has %d value(s), no value %d", hs.name, len(values), n)
	}
	return headerPart(hs.name, values[n-1], hs.part)
}

// CheckHeaderSubject reports a malformed NAME[SEL].PART subject, or for the
// Request-URI anything but Request-URI[.PART], for validate.
func CheckHeaderSubject(domain types.AssertDomain, subject string) error {
	hs, err := parseHeaderSubject(subject)
	if err == nil && domain == types.AssertRURI && (hs.name != requestURI || hs.sel != "") {
		err = fmt.Errorf("subject %q: the Request-URI takes a part, not a selector", subject)
	}
	return err
}

// CheckMessageRefs reports a {msg.…} reference in value that could never
// resolve, for validate.
func CheckMessageRefs(value string) error {
	if err := incompleteRef(value); err != nil {
		return err
	}
	for _, m := range msgRef.FindAllStringSubmatch(value, -1) {
		hs, err := parseHeaderSubject(m[1])
		if err != nil {
			return fmt.Errorf("%s: %w", m[0], err)
		}
		if hs.sel == "*" {
			return fmt.Errorf("%s: a reference names one value, not [*]", m[0])
		}
	}
	return nil
}
