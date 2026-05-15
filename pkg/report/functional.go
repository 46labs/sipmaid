package report

import (
	"fmt"
	"strings"
)

func RenderFunctional(r FunctionalResult) string {
	var b strings.Builder

	fmt.Fprintf(&b, "# %s\n\n", r.Name)
	if r.Passed {
		b.WriteString("**Result:** PASS\n")
	} else {
		b.WriteString("**Result:** FAIL\n")
	}
	fmt.Fprintf(&b, "**Duration:** %s\n", r.Duration)
	if len(r.Dialogs) > 0 {
		fmt.Fprintf(&b, "**Dialogs:** %s\n", strings.Join(r.Dialogs, ", "))
	}

	b.WriteString("\n## Steps\n\n")
	b.WriteString("| # | Dialog | Step | Duration | Result |\n")
	b.WriteString("|---|--------|------|----------|--------|\n")
	for _, s := range r.Steps {
		result := "pass"
		if !s.Passed {
			result = fmt.Sprintf("FAIL: %s", s.Error)
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n", s.Index, s.Dialog, s.Label, s.Duration, result)
	}

	if len(r.Assertions) > 0 {
		b.WriteString("\n## Assertions\n\n")
		b.WriteString("| # | Dialog | Assertion | Expected | Actual | Result |\n")
		b.WriteString("|---|--------|-----------|----------|--------|--------|\n")
		for _, a := range r.Assertions {
			result := "pass"
			if !a.Result.Passed {
				result = fmt.Sprintf("FAIL: %s", a.Result.Error)
			}
			expected := fmt.Sprintf("%s %s %s", a.Result.Rule.Subject, a.Result.Rule.Operator, a.Result.Rule.Value)
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s |\n",
				a.StepIndex, a.Dialog, a.Result.Rule.Domain, expected, a.Result.Actual, result)
		}
	}

	if len(r.Media) > 0 {
		b.WriteString("\n## Media\n\n")
		b.WriteString("| Dialog | Participants | Duration | Bidirectional | SSRC Stable | SRTP | Codec | Audio Score |\n")
		b.WriteString("|--------|-------------|----------|---------------|-------------|------|-------|-------------|\n")
		for _, m := range r.Media {
			bidir := "no"
			if m.Bidirectional {
				bidir = "yes"
			}
			ssrc := "no"
			if m.SSRCStable {
				ssrc = "yes"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %.2f |\n",
				m.Dialog, m.Participants, m.Duration, bidir, ssrc, m.SRTP, m.Codec, m.AudioScore)
		}
	}

	if len(r.DialogTransitions) > 0 {
		b.WriteString("\n## Dialog Transitions\n\n")
		b.WriteString("| Dialog | Transitions |\n")
		b.WriteString("|--------|------------|\n")
		for _, dt := range r.DialogTransitions {
			fmt.Fprintf(&b, "| %s | %s |\n", dt.Name, dt.Transitions)
		}
	}

	return b.String()
}
