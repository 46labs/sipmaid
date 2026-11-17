package report

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

// chooseFence returns a backtick fence longer than any consecutive run of
// backticks in content, per CommonMark §4.5. Minimum width is three.
func chooseFence(content string) string {
	longest, current := 0, 0
	for _, r := range content {
		if r == '`' {
			current++
			if current > longest {
				longest = current
			}
		} else {
			current = 0
		}
	}
	n := max(longest+1, 3)
	return strings.Repeat("`", n)
}

// cell renders a value as written in a markdown table cell; entities, so a
// backslash cannot escape the pipe.
var cell = strings.NewReplacer(`\`, "&#92;", "|", "&#124;", "\r\n", "<br>", "\n", "<br>").Replace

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

	if r.Error != nil {
		errText := r.Error.Error()
		fence := chooseFence(errText)
		b.WriteString("\n## Error\n\n")
		b.WriteString(fence)
		b.WriteString("\n")
		b.WriteString(errText)
		if !strings.HasSuffix(errText, "\n") {
			b.WriteString("\n")
		}
		b.WriteString(fence)
		b.WriteString("\n")
	}

	b.WriteString("\n## Steps\n\n")
	b.WriteString("| # | Dialog | Step | Duration | Result |\n")
	b.WriteString("|---|--------|------|----------|--------|\n")
	for _, s := range r.Steps {
		result := "pass"
		switch {
		case s.Skipped:
			result = "skipped"
		case !s.Passed:
			result = "FAIL: " + errString(s.Error)
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n", s.Index, cell(s.Dialog), cell(s.Label), s.Duration, cell(result))
	}

	if len(r.Assertions) > 0 {
		b.WriteString("\n## Assertions\n\n")
		b.WriteString("| # | Dialog | Assertion | Expected | Actual | Result |\n")
		b.WriteString("|---|--------|-----------|----------|--------|--------|\n")
		for _, a := range r.Assertions {
			result := "pass"
			if !a.Result.Passed {
				result = "FAIL: " + a.Result.Error
			}
			expected := fmt.Sprintf("%s %s %s", a.Result.Rule.Subject, a.Result.Rule.Operator, a.Result.Rule.Value)
			if a.Result.Rule.Domain == types.AssertMedia && a.Result.Rule.Selector != "" {
				expected = a.Result.Rule.Selector + " " + expected
			}
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s |\n",
				a.StepIndex, cell(a.Dialog), a.Result.Rule.Domain, cell(expected), cell(a.Result.Actual), cell(result))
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
				cell(m.Dialog), cell(m.Participants), m.Duration, bidir, ssrc, cell(m.SRTP), cell(m.Codec), m.AudioScore)
		}
	}

	if len(r.Refreshes) > 0 {
		b.WriteString("\n## Session Refreshes Answered\n\n")
		b.WriteString("| Participant | Method | CSeq | At |\n")
		b.WriteString("|-------------|--------|------|----|\n")
		for _, rf := range r.Refreshes {
			fmt.Fprintf(&b, "| %s | %s | %d | %s |\n", cell(rf.Participant), rf.Method, rf.CSeq, rf.At.Format("15:04:05.000"))
		}
	}

	if len(r.Options) > 0 {
		b.WriteString("\n## OPTIONS Answered\n\n")
		b.WriteString("| Participant | CSeq | At | Sent |\n")
		b.WriteString("|-------------|------|----|------|\n")
		for _, o := range r.Options {
			sent := "none"
			if o.Status > 0 {
				sent = strconv.Itoa(o.Status)
			}
			fmt.Fprintf(&b, "| %s | %d | %s | %s |\n", cell(o.Participant), o.CSeq, o.At.Format("15:04:05.000"), sent)
		}
	}

	if len(r.DialogTransitions) > 0 {
		b.WriteString("\n## Dialog Transitions\n\n")
		b.WriteString("| Dialog | Transitions |\n")
		b.WriteString("|--------|------------|\n")
		for _, dt := range r.DialogTransitions {
			fmt.Fprintf(&b, "| %s | %s |\n", cell(dt.Name), cell(dt.Transitions))
		}
	}

	return b.String()
}
