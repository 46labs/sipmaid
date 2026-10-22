package report

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Plan entry kinds and statuses.
const (
	PlanEntryScenario = "scenario"
	PlanEntryCheck    = "check"

	StatusPassed  = "passed"
	StatusFailed  = "failed"
	StatusSkipped = "skipped"
)

// PlanReport is one plan's outcome (docs/specs/2026-10-21-test-plans-design.md,
// section 5).
type PlanReport struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	Phase  string `json:"phase"` // preflight | setup | complete
	Passed bool   `json:"passed"`
	// Error holds the preflight errors.
	Error         string `json:"error,omitempty"`
	SetupError    string `json:"setup_error,omitempty"`
	AsyncError    string `json:"async_error,omitempty"`
	TeardownError string `json:"teardown_error,omitempty"`
	// SetupStatus and TeardownStatus are the plan's own statuses, the chart's
	// setup and teardown nodes; empty when the plan has no such hook.
	SetupStatus    string      `json:"setup_status,omitempty"`
	TeardownStatus string      `json:"teardown_status,omitempty"`
	Entries        []PlanEntry `json:"entries"`
}

// PlanEntry is one entry's outcome.
type PlanEntry struct {
	Kind string `json:"kind"` // scenario | check
	// Ref is a scenario's path relative to the plan's directory, or a check's
	// name.
	Ref  string `json:"ref"`
	Node string `json:"node"` // flowchart node id in this plan's chart
	// Include is the plan the entry was spliced from (the innermost) and
	// SourceNode its node there.
	Include    string `json:"include,omitempty"`
	SourceNode string `json:"source_node,omitempty"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
	DurationMS int64  `json:"duration_ms"` // entry wall time; 0 when skipped
}

// PlanReportMarker opens every plan report; a plan report replaces only a
// file that starts with it.
const PlanReportMarker = "<!-- sipmaid plan report; rewritten by each run -->\n"

// statusClasses are the classes the plan report appends to its chart.
var statusClasses = []struct{ status, class, style string }{
	{StatusPassed, "sipmaid_pass", "fill:#1f6f43,stroke:#2ea043,color:#fff"},
	{StatusFailed, "sipmaid_fail", "fill:#8b1e1e,stroke:#f85149,color:#fff"},
	{StatusSkipped, "sipmaid_skip", "fill:#3d3d3d,stroke:#8b949e,color:#ccc,stroke-dasharray:4 3"},
}

// NodeStatuses is each chart node's status. An include node is failed when
// any of its entries failed and skipped when all were.
func (p PlanReport) NodeStatuses() map[string]string {
	statuses := map[string]string{}
	if p.SetupStatus != "" {
		statuses["setup"] = p.SetupStatus
	}
	if p.TeardownStatus != "" {
		statuses["teardown"] = p.TeardownStatus
	}
	for _, e := range p.Entries {
		prev, seen := statuses[e.Node]
		switch {
		case !seen, e.Status == StatusFailed, prev == StatusSkipped:
			statuses[e.Node] = e.Status
		}
	}
	return statuses
}

// RenderPlan is the plan's markdown report: its chart with status classes
// appended, then a status table. setup and teardown are colored only when
// declared names them.
func RenderPlan(p PlanReport, chart string, declared map[string]bool) string {
	var b strings.Builder
	result := "PASS"
	if !p.Passed {
		result = "FAIL"
	}
	fmt.Fprintf(&b, "%s# Plan %s\n\n**Result:** %s\n**Phase:** %s\n", PlanReportMarker, p.Name, result, p.Phase)
	for _, f := range []struct{ label, msg string }{
		{"Preflight", p.Error}, {"Setup", p.SetupError}, {"Async job", p.AsyncError}, {"Teardown", p.TeardownError},
	} {
		if f.msg != "" {
			fmt.Fprintf(&b, "**%s error:** %s\n", f.label, f.msg)
		}
	}
	fence := chooseFence(chart)
	if chart != "" {
		b.WriteString("\n" + fence + "mermaid\n" + strings.TrimRight(chart, "\n") + "\n")
		statuses := p.NodeStatuses()
		var nodes []string // in table order, each once
		for _, n := range append(append([]string{"setup"}, entryNodes(p)...), "teardown") {
			lifecycle := n == "setup" || n == "teardown"
			if _, ok := statuses[n]; ok && (!lifecycle || declared[n]) && !slices.Contains(nodes, n) {
				nodes = append(nodes, n)
			}
		}
		for _, c := range statusClasses {
			fmt.Fprintf(&b, "  classDef %s %s\n", c.class, c.style)
		}
		for _, c := range statusClasses {
			var ids []string
			for _, n := range nodes {
				if statuses[n] == c.status {
					ids = append(ids, n)
				}
			}
			if len(ids) > 0 {
				fmt.Fprintf(&b, "  class %s %s\n", strings.Join(ids, ","), c.class)
			}
		}
		b.WriteString(fence + "\n")
	}
	b.WriteString("\n| Node | Include | Source node | Ref | Status | Duration | Reason |\n|---|---|---|---|---|---|---|\n")
	fmt.Fprintf(&b, "| setup | | | | %s | | %s |\n", orDash(p.SetupStatus), cell(p.SetupError))
	for _, e := range p.Entries {
		dur := ""
		if e.Status != StatusSkipped {
			dur = (time.Duration(e.DurationMS) * time.Millisecond).String()
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s |\n", e.Node, cell(e.Include), e.SourceNode, cell(e.Ref), e.Status, dur, cell(e.Reason))
	}
	fmt.Fprintf(&b, "| teardown | | | | %s | | %s |\n", orDash(p.TeardownStatus), cell(p.TeardownError))
	return b.String()
}

func entryNodes(p PlanReport) []string {
	nodes := make([]string, 0, len(p.Entries))
	for _, e := range p.Entries {
		nodes = append(nodes, e.Node)
	}
	return nodes
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
