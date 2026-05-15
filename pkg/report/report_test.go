package report

import (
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
			{Index: 2, Label: "DUT -> UAS: INVITE", Passed: false, Error: "timeout"},
		},
	}

	md := RenderFunctional(result)
	assert.Contains(t, md, "**Result:** FAIL")
	assert.Contains(t, md, "timeout")
}
