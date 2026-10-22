package report

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestRenderPlanEscapes: a chart holding a backtick run gets a longer fence,
// and table cells keep their row.
func TestRenderPlanEscapes(t *testing.T) {
	md := RenderPlan(PlanReport{Name: "p", Passed: true, Entries: []PlanEntry{
		{Kind: PlanEntryScenario, Ref: "a|b.md", Node: "n", Include: "x|y.md", SourceNode: "s", Status: StatusPassed},
	}}, "flowchart LR\n  %% a ``` in a comment\n  n[\"x\"]", nil)
	assert.Contains(t, md, "\n````mermaid\nflowchart LR\n")
	assert.Contains(t, md, "\n````\n")
	assert.Contains(t, md, "| n | x&#124;y.md | s | a&#124;b.md | passed |")
}

// TestNodeStatuses: an include node is failed when any of its entries
// failed, skipped when all were, passed otherwise.
func TestNodeStatuses(t *testing.T) {
	entry := func(node, status string) PlanEntry { return PlanEntry{Node: node, Status: status} }
	got := PlanReport{SetupStatus: StatusPassed, Entries: []PlanEntry{
		entry("a", StatusPassed), entry("a", StatusFailed), entry("a", StatusPassed),
		entry("b", StatusSkipped), entry("b", StatusSkipped),
		entry("c", StatusSkipped), entry("c", StatusPassed), entry("c", StatusSkipped),
	}}.NodeStatuses()
	assert.Equal(t, map[string]string{"setup": StatusPassed, "a": StatusFailed, "b": StatusSkipped, "c": StatusPassed}, got)
	assert.False(t, strings.Contains(RenderPlan(PlanReport{Name: "p"}, "", nil), "mermaid"), "no chart, no block")
}

// TestRenderPlanLifecycleNodes: setup and teardown are colored only when the
// chart declares them.
func TestRenderPlanLifecycleNodes(t *testing.T) {
	p := PlanReport{Name: "p", SetupStatus: StatusPassed, TeardownStatus: StatusFailed,
		Entries: []PlanEntry{{Node: "a", Status: StatusPassed}}}
	md := RenderPlan(p, "flowchart LR\n  a[\"x\"]", map[string]bool{"a": true})
	assert.Contains(t, md, "  class a sipmaid_pass\n")
	assert.NotContains(t, md, "class setup")
	assert.NotContains(t, md, "sipmaid_fail\n```")
	md = RenderPlan(p, "flowchart LR\n  setup([\"s\"])\n  a[\"x\"]\n  teardown([\"t\"])", map[string]bool{"setup": true, "a": true, "teardown": true})
	assert.Contains(t, md, "  class setup,a sipmaid_pass\n  class teardown sipmaid_fail\n")
}
