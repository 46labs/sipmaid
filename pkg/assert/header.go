package assert

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

func EvaluateHeader(rule types.AssertRule, headers map[string]string) Result {
	value, exists := headers[rule.Subject]

	switch rule.Operator {
	case types.AssertPresent:
		if !exists {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("header %q not present", rule.Subject)}
		}
		return Result{Rule: rule, Passed: true, Actual: value}

	case types.AssertAbsent:
		if exists {
			return Result{Rule: rule, Passed: false, Actual: value, Error: fmt.Sprintf("header %q present but expected absent", rule.Subject)}
		}
		return Result{Rule: rule, Passed: true}

	case types.AssertEquals:
		if !exists {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("header %q not present", rule.Subject)}
		}
		if value != rule.Value {
			return Result{Rule: rule, Passed: false, Actual: value, Error: fmt.Sprintf("expected %q, got %q", rule.Value, value)}
		}
		return Result{Rule: rule, Passed: true, Actual: value}

	case types.AssertContains:
		if !exists {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("header %q not present", rule.Subject)}
		}
		if !strings.Contains(value, rule.Value) {
			return Result{Rule: rule, Passed: false, Actual: value, Error: fmt.Sprintf("header %q does not contain %q", rule.Subject, rule.Value)}
		}
		return Result{Rule: rule, Passed: true, Actual: value}

	case types.AssertMatches:
		if !exists {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("header %q not present", rule.Subject)}
		}
		matched, err := filepath.Match(rule.Value, value)
		if err != nil {
			return Result{Rule: rule, Passed: false, Actual: value, Error: fmt.Sprintf("invalid glob pattern: %v", err)}
		}
		if !matched {
			return Result{Rule: rule, Passed: false, Actual: value, Error: fmt.Sprintf("header %q value %q does not match pattern %q", rule.Subject, value, rule.Value)}
		}
		return Result{Rule: rule, Passed: true, Actual: value}

	case types.AssertFormat:
		if !exists {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("header %q not present", rule.Subject)}
		}
		matched, err := regexp.MatchString(rule.Value, value)
		if err != nil {
			return Result{Rule: rule, Passed: false, Actual: value, Error: fmt.Sprintf("invalid format regex: %v", err)}
		}
		if !matched {
			return Result{Rule: rule, Passed: false, Actual: value, Error: fmt.Sprintf("header %q value %q does not match format %q", rule.Subject, value, rule.Value)}
		}
		return Result{Rule: rule, Passed: true, Actual: value}

	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for header assertion", rule.Operator)}
	}
}

func EvaluateAllow(rule types.AssertRule, allow string) Result {
	methods := parseCSV(allow)

	switch rule.Operator {
	case types.AssertContains:
		required := parseCSV(rule.Value)
		var missing []string
		for _, r := range required {
			found := false
			for _, m := range methods {
				if m == r {
					found = true
					break
				}
			}
			if !found {
				missing = append(missing, r)
			}
		}
		if len(missing) > 0 {
			return Result{Rule: rule, Passed: false, Actual: allow, Error: fmt.Sprintf("Allow missing: %s", strings.Join(missing, ", "))}
		}
		return Result{Rule: rule, Passed: true, Actual: allow}

	case types.AssertAbsent:
		check := strings.TrimSpace(rule.Value)
		for _, m := range methods {
			if m == check {
				return Result{Rule: rule, Passed: false, Actual: allow, Error: fmt.Sprintf("Allow contains %q but expected absent", check)}
			}
		}
		return Result{Rule: rule, Passed: true, Actual: allow}

	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for allow assertion", rule.Operator)}
	}
}

func parseCSV(s string) []string {
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}
