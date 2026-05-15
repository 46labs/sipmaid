package report

import (
	"time"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
)

type FunctionalResult struct {
	Name              string
	Passed            bool
	Duration          time.Duration
	Dialogs           []string
	Steps             []StepResult
	Assertions        []AssertionResult
	Media             []MediaResult
	DialogTransitions []DialogTransition
	Error             error
}

type StepResult struct {
	Index    int
	Dialog   string
	Label    string
	Duration time.Duration
	Passed   bool
	Error    string
}

type AssertionResult struct {
	StepIndex int
	Dialog    string
	Result    assertpkg.Result
}

type MediaResult struct {
	Dialog        string
	Participants  string
	Duration      time.Duration
	Bidirectional bool
	SSRCStable    bool
	SRTP          string
	Codec         string
	AudioScore    float64
}

type DialogTransition struct {
	Name        string
	Transitions string
}
