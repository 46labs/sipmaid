package types

import (
	"encoding/json"
	"time"
)

// OnFailure is what a plan does with the entries after a failed one.
type OnFailure string

const (
	OnFailureContinue OnFailure = "continue"
	OnFailureStop     OnFailure = "stop"
)

// PlanEntryKind identifies a plan entry.
type PlanEntryKind string

const (
	PlanEntryRun     PlanEntryKind = "run"
	PlanEntryCheck   PlanEntryKind = "check"
	PlanEntryInclude PlanEntryKind = "include"
)

// Plan is a Mermaid flowchart that provisions once and runs its entries in
// order (docs/specs/2026-10-21-test-plans-design.md).
type Plan struct {
	// Name is the plan's @name; empty when the file sets none.
	Name string
	// Setup and Teardown keep a resolved params body in Params["_raw"], as a
	// scenario's do, so a named JSON block reaches the hook as its body.
	Setup    *SetupConfig
	Teardown *SetupConfig
	// TeardownTimeout is the @teardown.timeout bound; zero means the default.
	TeardownTimeout time.Duration
	OnFailure       OnFailure
	Entries         []PlanEntry
	// Chart is the flowchart body as written, which the plan report appends
	// status classes to; Declared the node ids it declares with a shape at the
	// start of a line.
	Chart    string
	Declared map[string]bool
}

// PlanEntry is one @run, @check or @include line.
type PlanEntry struct {
	Kind PlanEntryKind
	// Node is the flowchart node id declared on the line above the entry.
	Node string
	// Line is the entry's line in the plan file, from 1.
	Line int
	// Path is a @run scenario or @include plan, relative to the plan file.
	Path string
	// Check is a @check's registered name; Params its JSON, nil when absent.
	Check  string
	Params json.RawMessage
	// After names scenarios by @name; Tags selects a check without After.
	After []string
	Tags  []string
}

// SplicedEntry is a plan entry after its includes are spliced: what a plan
// runs, in order.
type SplicedEntry struct {
	PlanEntry
	// File is a run's scenario file, resolved against the directory of the
	// plan the entry is written in.
	File string
	// Scenario is a run's parsed scenario.
	Scenario *TestDefinition
	// Include is the plan file an include spliced the entry from, relative to
	// the top-level plan's directory with '/' separators; empty for the
	// top-level plan's own entries. Node is then the top-level @include node
	// and SourceNode the entry's node in Include's chart.
	Include    string
	SourceNode string
}
