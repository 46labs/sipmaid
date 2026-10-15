package report

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestRenderFunctionalEscapesCells: a value with a pipe or a line break stays
// in its table cell.
func TestRenderFunctionalEscapesCells(t *testing.T) {
	out := RenderFunctional(FunctionalResult{Name: "t", Assertions: []AssertionResult{{
		Result: assertpkg.Result{
			Rule:   types.AssertRule{Domain: types.AssertSDP, Subject: "crypto", Operator: types.AssertFormat, Value: `a\|b`},
			Actual: "inline:abc|2^31\nsecond",
			Passed: true,
		},
	}}})
	row := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "inline:abc") {
			row = l
		}
	}
	assert.Equal(t, `| 0 |  | sdp | crypto format a&#92;&#124;b | inline:abc&#124;2^31<br>second | pass |`, row)
}
