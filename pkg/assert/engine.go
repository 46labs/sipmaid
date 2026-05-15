package assert

import "github.com/46labs/sipmaid/pkg/types"

type Result struct {
	Rule   types.AssertRule
	Passed bool
	Actual string
	Error  string
}
