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

func TestEvaluateCopies(t *testing.T) {
	for _, tc := range []struct {
		op    types.AssertOp
		value string
		n     int
		pass  bool
	}{
		{types.AssertEquals, "1", 1, true},
		{types.AssertEquals, "1", 2, false},
		{types.AssertEquals, "1", 0, false},
		{types.AssertCount, "2", 2, true},
		{types.AssertRange, ">=11", 11, true},
		{types.AssertRange, ">=11", 12, true},
		{types.AssertRange, ">=11", 5, false},
		{types.AssertRange, "2-3", 3, true},
		{types.AssertRange, "2-3", 4, false},
		{types.AssertEquals, "two", 2, false},
		{types.AssertContains, "2", 2, false},
	} {
		r := EvaluateCopies(types.AssertRule{Domain: types.AssertCopies, Operator: tc.op, Value: tc.value}, tc.n, "200 to INVITE CSeq 1")
		if r.Passed != tc.pass {
			t.Errorf("copies %s %s with %d: passed %v, want %v (%s)", tc.op, tc.value, tc.n, r.Passed, tc.pass, r.Error)
		}
	}
	r := EvaluateCopies(types.AssertRule{Domain: types.AssertCopies, Operator: types.AssertRange, Value: ">=11"}, 5, "200 to INVITE CSeq 1")
	if want := "200 to INVITE CSeq 1 arrived 5 times, want range >=11"; r.Error != want {
		t.Errorf("error %q, want %q", r.Error, want)
	}
}
