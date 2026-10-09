package assert

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/46labs/sipmaid/pkg/sipmime"
	"github.com/46labs/sipmaid/pkg/types"
)

// EvaluateBody evaluates an assertion rule against a message body.
func EvaluateBody(rule types.AssertRule, contentType, content string) Result {
	if rule.Subject == "parts" || rule.Selector != "" {
		return EvaluateBodyPart(rule, contentType, []byte(content))
	}
	switch rule.Subject {
	case "type":
		return bodyType(rule, contentType)
	case "content":
		return bodyContent(rule, content)
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported body subject %q", rule.Subject)}
	}
}

func bodyType(rule types.AssertRule, contentType string) Result {
	switch rule.Operator {
	case types.AssertEquals:
		// A bare expected type compares against the base type, so
		// "equals multipart/mixed" holds against a generated boundary.
		// Naming a parameter opts into an exact match.
		if contentType == rule.Value ||
			(!strings.Contains(rule.Value, ";") && sipmime.BaseType(contentType) == sipmime.BaseType(rule.Value)) {
			return Result{Rule: rule, Passed: true, Actual: contentType}
		}
		return Result{Rule: rule, Passed: false, Actual: contentType, Error: fmt.Sprintf("expected content-type %q, got %q", rule.Value, contentType)}
	case types.AssertContains:
		if strings.Contains(contentType, rule.Value) {
			return Result{Rule: rule, Passed: true, Actual: contentType}
		}
		return Result{Rule: rule, Passed: false, Actual: contentType, Error: fmt.Sprintf("content-type %q does not contain %q", contentType, rule.Value)}
	case types.AssertPresent:
		if contentType != "" {
			return Result{Rule: rule, Passed: true, Actual: contentType}
		}
		return Result{Rule: rule, Passed: false, Error: "content-type not present"}
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for body type", rule.Operator)}
	}
}

func bodyContent(rule types.AssertRule, content string) Result {
	switch rule.Operator {
	case types.AssertEquals:
		if content == rule.Value {
			return Result{Rule: rule, Passed: true, Actual: content}
		}
		return Result{Rule: rule, Passed: false, Actual: content, Error: fmt.Sprintf("expected body %q, got %q", rule.Value, content)}
	case types.AssertContains:
		if strings.Contains(content, rule.Value) {
			return Result{Rule: rule, Passed: true, Actual: content}
		}
		return Result{Rule: rule, Passed: false, Actual: content, Error: fmt.Sprintf("body does not contain %q", rule.Value)}
	case types.AssertAbsent:
		// `absent <text>`: the body must not contain the text, so an SDP
		// can be checked for attributes a DUT was meant to strip.
		if rule.Value == "" {
			if content == "" {
				return Result{Rule: rule, Passed: true}
			}
			return Result{Rule: rule, Passed: false, Actual: content, Error: "body present but expected absent"}
		}
		if strings.Contains(content, rule.Value) {
			return Result{Rule: rule, Passed: false, Actual: content, Error: fmt.Sprintf("body contains %q", rule.Value)}
		}
		return Result{Rule: rule, Passed: true, Actual: content}
	case types.AssertMatches:
		matched, err := filepath.Match(rule.Value, content)
		if err != nil {
			return Result{Rule: rule, Passed: false, Actual: content, Error: fmt.Sprintf("invalid glob pattern: %v", err)}
		}
		if !matched {
			return Result{Rule: rule, Passed: false, Actual: content, Error: fmt.Sprintf("body does not match pattern %q", rule.Value)}
		}
		return Result{Rule: rule, Passed: true, Actual: content}
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for body content", rule.Operator)}
	}
}
