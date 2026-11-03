package assert

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

// EvaluateRefreshes judges n, the session refreshes answered without a
// step, against `count N` or `range >=N` / `range LO-HI`.
func EvaluateRefreshes(rule types.AssertRule, n int) Result {
	lo, hi, err := refreshBounds(rule)
	if err != nil {
		return fail(rule, "", err.Error())
	}
	actual := strconv.Itoa(n)
	if n < lo || hi >= 0 && n > hi {
		return fail(rule, actual, fmt.Sprintf("answered %d session refreshes, want %s %s", n, rule.Operator, rule.Value))
	}
	return pass(rule, actual)
}

// CheckRefreshes reports a refreshes rule no count could pass.
func CheckRefreshes(rule types.AssertRule) error {
	_, _, err := refreshBounds(rule)
	return err
}

// refreshBounds is the rule's inclusive bounds, hi -1 for none.
func refreshBounds(rule types.AssertRule) (lo, hi int, err error) {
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
	return 0, 0, fmt.Errorf("unsupported operator %q for refreshes (valid: count, range)", rule.Operator)
}
