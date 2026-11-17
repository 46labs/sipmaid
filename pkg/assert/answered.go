package assert

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

// EvaluateAnswered judges n, the messages answered without a step (what:
// "session refreshes", "OPTIONS"), against `count N` or `range >=N` /
// `range LO-HI`.
func EvaluateAnswered(rule types.AssertRule, n int, what string) Result {
	lo, hi, err := countBounds(rule, string(rule.Domain))
	if err != nil {
		return fail(rule, "", err.Error())
	}
	actual := strconv.Itoa(n)
	if n < lo || hi >= 0 && n > hi {
		return fail(rule, actual, fmt.Sprintf("answered %d %s, want %s %s", n, what, rule.Operator, rule.Value))
	}
	return pass(rule, actual)
}

// CheckAnswered reports a refreshes or options rule no count could pass. A
// {var} bound is judged once it resolves; its operator now.
func CheckAnswered(rule types.AssertRule) error {
	if strings.Contains(rule.Value, "{") && (rule.Operator == types.AssertCount || rule.Operator == types.AssertRange) {
		return nil
	}
	_, _, err := countBounds(rule, string(rule.Domain))
	return err
}

// EvaluateCopies judges n, the arrivals of a step's message, against `N`,
// `count N` or `range >=N` / `range LO-HI`; what names the message in the
// failure.
func EvaluateCopies(rule types.AssertRule, n int, what string) Result {
	lo, hi, err := copiesBounds(rule)
	if err != nil {
		return fail(rule, "", err.Error())
	}
	actual := strconv.Itoa(n)
	if n < lo || hi >= 0 && n > hi {
		want := rule.Value
		if rule.Operator != types.AssertEquals && rule.Operator != "" {
			want = string(rule.Operator) + " " + rule.Value
		}
		return fail(rule, actual, fmt.Sprintf("%s arrived %d times, want %s", what, n, want))
	}
	return pass(rule, actual)
}

// CheckCopies reports a copies rule no count could pass: an operator other
// than count or range, a malformed bound, or an upper bound of 0, since the
// counted message reached its step and so arrived at least once. A value
// with a {var} has only its operator checked; the rest is judged once it
// resolves.
func CheckCopies(rule types.AssertRule) error {
	if types.WellFormedPlaceholder(rule.Value) {
		switch rule.Operator {
		case types.AssertEquals, "", types.AssertCount, types.AssertRange:
			return nil
		}
		return fmt.Errorf("unsupported operator %q for copies (valid: count, range)", rule.Operator)
	}
	_, hi, err := copiesBounds(rule)
	if err == nil && hi == 0 {
		return errors.New("0 cannot pass: the step received its message, so it arrived at least once")
	}
	return err
}

// copiesBounds reads a bare count (`@assert.copies 2`, parsed as equals, or
// a rule built with no operator) as `count`.
func copiesBounds(rule types.AssertRule) (lo, hi int, err error) {
	if rule.Operator == types.AssertEquals || rule.Operator == "" {
		rule.Operator = types.AssertCount
	}
	return countBounds(rule, "copies")
}

// countBounds is the rule's inclusive bounds, hi -1 for none.
func countBounds(rule types.AssertRule, domain string) (lo, hi int, err error) {
	switch rule.Operator {
	case types.AssertCount:
		n, err := strconv.Atoi(rule.Value)
		if err != nil || n < 0 {
			return 0, 0, fmt.Errorf("count needs a non-negative integer, got %q", rule.Value)
		}
		return n, n, nil
	case types.AssertRange:
		if at, ok := strings.CutPrefix(rule.Value, ">="); ok {
			n, err := strconv.Atoi(at)
			if err != nil || n < 0 {
				return 0, 0, fmt.Errorf("range needs >=N or LO-HI, got %q", rule.Value)
			}
			return n, -1, nil
		}
		lo, hi, err := parseRange(rule.Value)
		if err != nil || lo < 0 || hi < lo {
			return 0, 0, fmt.Errorf("range needs >=N or LO-HI, got %q", rule.Value)
		}
		return lo, hi, nil
	}
	return 0, 0, fmt.Errorf("unsupported operator %q for %s (valid: count, range)", rule.Operator, domain)
}
