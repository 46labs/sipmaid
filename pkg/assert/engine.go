package assert

import "github.com/46labs/sipmaid/pkg/types"

// Result is one assertion's verdict: what was found, and why it failed.
type Result struct {
	Rule   types.AssertRule
	Passed bool
	Actual string
	Error  string
}

// pass is a passed result with what was found.
func pass(rule types.AssertRule, actual string) Result {
	return Result{Rule: rule, Passed: true, Actual: actual}
}

// fail is a failed result: what was found, and why it fails.
func fail(rule types.AssertRule, actual, err string) Result {
	return Result{Rule: rule, Actual: actual, Error: err}
}
