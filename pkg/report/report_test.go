package report

import (
	"errors"
	"strings"
	"testing"
	"time"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
)

func TestFunctionalReportMarkdown(t *testing.T) {
	result := FunctionalResult{
		Name:     "basic-call",
		Passed:   true,
		Duration: 2 * time.Second,
		Dialogs:  []string{"default"},
		Steps: []StepResult{
			{Index: 1, Dialog: "default", Label: "UAC -> DUT: INVITE", Duration: 2 * time.Millisecond, Passed: true},
			{Index: 2, Dialog: "default", Label: "DUT -> UAS: INVITE", Duration: 45 * time.Millisecond, Passed: true},
		},
		Assertions: []AssertionResult{
			{StepIndex: 2, Dialog: "default", Result: assertpkg.Result{
				Rule:   types.AssertRule{Domain: types.AssertHeader, Subject: "Contact", Operator: types.AssertPresent},
				Passed: true,
				Actual: "<sip:foo@bar.com>",
			}},
		},
		DialogTransitions: []DialogTransition{
			{Name: "default", Transitions: "init -> dialing -> answered -> terminating -> terminated"},
		},
	}

	md := RenderFunctional(result)
	assert.Contains(t, md, "# basic-call")
	assert.Contains(t, md, "**Result:** PASS")
	assert.Contains(t, md, "UAC -> DUT: INVITE")
	assert.Contains(t, md, "Contact")
	assert.Contains(t, md, "init -> dialing")
}

func TestFunctionalReportFailed(t *testing.T) {
	result := FunctionalResult{
		Name:   "failed-test",
		Passed: false,
		Steps: []StepResult{
			{Index: 1, Label: "UAC -> DUT: INVITE", Passed: true},
			{Index: 2, Label: "DUT -> UAS: INVITE", Passed: false, Error: errors.New("timeout")},
		},
	}

	md := RenderFunctional(result)
	assert.Contains(t, md, "**Result:** FAIL")
	assert.Contains(t, md, "timeout")
}

func TestFunctionalReportRendersError(t *testing.T) {
	t.Run("multi-line audit error rendered in fenced code block", func(t *testing.T) {
		result := FunctionalResult{
			Name:   "audit-failure",
			Passed: false,
			Error:  errors.New("audit failed:\n  UAC: expected 9 messages, got 10 (unexpected: [inbound 200])"),
		}
		md := RenderFunctional(result)
		assert.Contains(t, md, "## Error")
		assert.Contains(t, md, "```\naudit failed:")
		assert.Contains(t, md, "UAC: expected 9 messages, got 10")
		assert.Contains(t, md, "(unexpected: [inbound 200])")
	})

	t.Run("nil Error omits the section", func(t *testing.T) {
		result := FunctionalResult{Name: "clean-pass", Passed: true}
		md := RenderFunctional(result)
		assert.NotContains(t, md, "## Error")
	})

	t.Run("error without trailing newline still produces closing fence", func(t *testing.T) {
		result := FunctionalResult{Name: "trim", Passed: false, Error: errors.New("oops")}
		md := RenderFunctional(result)
		assert.Contains(t, md, "## Error\n\n```\noops\n```\n")
	})

	t.Run("triple-backtick in error widens fence to four backticks", func(t *testing.T) {
		result := FunctionalResult{
			Name:   "fence-evil",
			Passed: false,
			Error:  errors.New("payload was ```code``` and broke things"),
		}
		md := RenderFunctional(result)
		// Inner triple-backtick must not corrupt outer fence.
		assert.Contains(t, md, "## Error\n\n````\n")
		assert.Contains(t, md, "```code```")
		assert.Contains(t, md, "\n````\n")
	})

	t.Run("error section appears before steps section", func(t *testing.T) {
		result := FunctionalResult{
			Name:   "ordering",
			Passed: false,
			Error:  errors.New("audit failed"),
			Steps:  []StepResult{{Index: 1, Label: "step", Passed: true}},
		}
		md := RenderFunctional(result)
		errIdx := strings.Index(md, "## Error")
		stepsIdx := strings.Index(md, "## Steps")
		assert.True(t, errIdx > 0 && stepsIdx > errIdx,
			"Error section must precede Steps; got errIdx=%d stepsIdx=%d", errIdx, stepsIdx)
	})
}

func TestChooseFence(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"no backticks → 3", "plain text", "```"},
		{"single backtick → 3", "use `foo` inline", "```"},
		{"two consecutive → 3", "uses ``raw`` style", "```"},
		{"three consecutive → 4", "broken ``` fence", "````"},
		{"four consecutive → 5", "evil ```` fence", "`````"},
		{"non-adjacent runs don't accumulate", "a``b``c", "```"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, chooseFence(tt.content))
		})
	}
}
