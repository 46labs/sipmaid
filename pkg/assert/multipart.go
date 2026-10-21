package assert

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/46labs/sipmaid/pkg/sipmime"
	"github.com/46labs/sipmaid/pkg/types"
)

const headerSubjectPrefix = "header:"

// EvaluateBodyPart evaluates a multipart body assertion. Subject is
// "parts" for whole-body cardinality, otherwise "content" or
// "header:NAME" applied to the parts matching rule.Selector.
func EvaluateBodyPart(rule types.AssertRule, contentType string, body []byte) Result {
	if !Supported(rule) {
		return unsupported(rule)
	}
	isHeader := strings.HasPrefix(rule.Subject, headerSubjectPrefix)
	if !sipmime.IsMultipart(contentType) {
		return fail(rule, contentType, fmt.Sprintf("body is not multipart (Content-Type %q)", contentType))
	}

	parts, parseErr := sipmime.Parse(contentType, body)

	if rule.Subject == "parts" {
		return countResult(rule, len(parts), "body", parseErr)
	}

	matches := sipmime.Select(parts, rule.Selector)
	if rule.Operator == types.AssertCount {
		return countResult(rule, len(matches), rule.Selector, parseErr)
	}

	// Part-level existence needs no single match to resolve.
	if !isHeader {
		switch rule.Operator {
		case types.AssertPresent:
			if len(matches) > 0 {
				return pass(rule, strconv.Itoa(len(matches)))
			}
			return fail(rule, "0", partMissing(rule.Selector, parts, parseErr))
		case types.AssertAbsent:
			if len(matches) == 0 {
				return pass(rule, "0")
			}
			return fail(rule, strconv.Itoa(len(matches)), fmt.Sprintf("expected no %s part, found %d", rule.Selector, len(matches)))
		}
	}

	// Every remaining operator inspects one part's content or headers,
	// so two matches has no correct answer. Failing here is what makes a
	// duplicate part visible to a scenario that never counted.
	switch {
	case len(matches) == 0:
		return fail(rule, "", partMissing(rule.Selector, parts, parseErr))
	case len(matches) > 1:
		return fail(rule, strconv.Itoa(len(matches)), fmt.Sprintf("%d parts match %s; assertion is ambiguous (use count to assert the duplicate)", len(matches), rule.Selector))
	}

	part := matches[0]
	if !isHeader {
		return compareString(rule, string(part.Content), rule.Selector+" part content")
	}

	name := strings.TrimPrefix(rule.Subject, headerSubjectPrefix)
	value, ok := part.Header(name)
	label := fmt.Sprintf("%s part header %s", rule.Selector, name)

	switch rule.Operator {
	case types.AssertPresent:
		if ok {
			return pass(rule, value)
		}
		return fail(rule, "", label+" not present")
	case types.AssertAbsent:
		if !ok {
			return pass(rule, "")
		}
		return fail(rule, value, label+" is present")
	}
	if !ok {
		return fail(rule, "", label+" not present")
	}
	return compareString(rule, value, label)
}

// EvaluateSDPIn evaluates an SDP rule against a body that may be
// multipart, descending into the single application/sdp part. Zero or
// several SDP parts fail rather than guessing which one was meant.
func EvaluateSDPIn(rule types.AssertRule, contentType string, body []byte) Result {
	if !sipmime.IsMultipart(contentType) {
		return EvaluateSDP(rule, body)
	}

	parts, parseErr := sipmime.Parse(contentType, body)
	sdp := sipmime.Select(parts, sipmime.TypeSDP)

	switch len(sdp) {
	case 1:
		return EvaluateSDP(rule, sdp[0].Content)
	case 0:
		msg := "multipart body carries no application/sdp part"
		if parseErr != nil {
			msg += " (" + parseErr.Error() + ")"
		}
		return fail(rule, "", msg)
	default:
		return fail(rule, strconv.Itoa(len(sdp)), fmt.Sprintf("multipart body carries %d application/sdp parts; SDP assertions need exactly one", len(sdp)))
	}
}

func countResult(rule types.AssertRule, got int, label string, parseErr error) Result {
	if rule.Operator != types.AssertCount {
		return fail(rule, "", fmt.Sprintf("unsupported operator %q for %s count", rule.Operator, label))
	}
	want, err := strconv.Atoi(rule.Value)
	if err != nil {
		return fail(rule, "", fmt.Sprintf("count needs an integer, got %q", rule.Value))
	}
	if got == want {
		return pass(rule, strconv.Itoa(got))
	}
	msg := fmt.Sprintf("expected %d %s part(s), got %d", want, label, got)
	if parseErr != nil {
		msg += " (" + parseErr.Error() + ")"
	}
	return fail(rule, strconv.Itoa(got), msg)
}

// partMissing names the parts that are present, so a failure says what
// the body actually carried.
func partMissing(selector string, parts []sipmime.Part, parseErr error) string {
	present := make([]string, 0, len(parts))
	for _, p := range parts {
		present = append(present, sipmime.BaseType(p.ContentType))
	}
	msg := fmt.Sprintf("no %s part; body carries [%s]", selector, strings.Join(present, ", "))
	if parseErr != nil {
		msg += " (" + parseErr.Error() + ")"
	}
	return msg
}

func compareString(rule types.AssertRule, actual, label string) Result {
	switch rule.Operator {
	case types.AssertEquals:
		if actual == rule.Value {
			return pass(rule, actual)
		}
		return fail(rule, actual, fmt.Sprintf("expected %s %q, got %q", label, rule.Value, actual))
	case types.AssertContains:
		if strings.Contains(actual, rule.Value) {
			return pass(rule, actual)
		}
		return fail(rule, actual, fmt.Sprintf("%s does not contain %q", label, rule.Value))
	case types.AssertMatches:
		matched, err := filepath.Match(rule.Value, actual)
		if err != nil {
			return fail(rule, actual, fmt.Sprintf("invalid glob pattern: %v", err))
		}
		if !matched {
			return fail(rule, actual, fmt.Sprintf("%s does not match pattern %q", label, rule.Value))
		}
		return pass(rule, actual)
	default:
		return fail(rule, "", fmt.Sprintf("unsupported operator %q for %s", rule.Operator, label))
	}
}
