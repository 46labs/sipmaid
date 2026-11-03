package assert

import (
	"testing"

	"github.com/46labs/sipmaid/pkg/types"
)

func TestEvaluateRefreshes(t *testing.T) {
	for _, tc := range []struct {
		op    types.AssertOp
		value string
		n     int
		pass  bool
	}{
		{types.AssertCount, "2", 2, true},
		{types.AssertCount, "2", 1, false},
		{types.AssertRange, ">=1", 3, true},
		{types.AssertRange, ">=1", 0, false},
		{types.AssertRange, "1-2", 2, true},
		{types.AssertRange, "1-2", 3, false},
		{types.AssertCount, "x", 0, false},
		{types.AssertRange, "2-1", 2, false},
		{types.AssertEquals, "2", 2, false},
	} {
		r := EvaluateRefreshes(types.AssertRule{Domain: types.AssertRefreshes, Subject: "refreshes", Operator: tc.op, Value: tc.value}, tc.n)
		if r.Passed != tc.pass {
			t.Errorf("refreshes %s %s with %d: passed %v, want %v (%s)", tc.op, tc.value, tc.n, r.Passed, tc.pass, r.Error)
		}
	}
}
