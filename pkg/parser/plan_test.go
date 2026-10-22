package parser

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// planDoc wraps flowchart lines in a fenced mermaid block, with extra after it.
func planDoc(extra string, lines ...string) string {
	return "# Plan\n\n```mermaid\nflowchart LR\n" + strings.Join(lines, "\n") + "\n```\n" + extra
}

func TestScanFences(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  string
		want []fencedBlock
	}{
		{"backticks", "x\n```mermaid\na\nb\n```\ny", []fencedBlock{{info: []string{"mermaid"}, body: "a\nb", line: 2}}},
		{"tildes", "~~~json t\n{}\n~~~", []fencedBlock{{info: []string{"json", "t"}, body: "{}", line: 1}}},
		{"longer fence hides a shorter one", "````markdown\n```mermaid\nflowchart\n```\n````", []fencedBlock{{info: []string{"markdown"}, body: "```mermaid\nflowchart\n```", line: 1}}},
		{"close at least as long", "```\na\n````\n", []fencedBlock{{body: "a", line: 1}}},
		{"text after a close keeps it open", "```\na\n``` x\n```", []fencedBlock{{body: "a\n``` x", line: 1}}},
		{"other character does not close", "```\n~~~\n```", []fencedBlock{{body: "~~~", line: 1}}},
		{"indent removed up to the fence's", "  ```mermaid\n    a\n b\n  ```", []fencedBlock{{info: []string{"mermaid"}, body: "  a\nb", line: 1}}},
		{"four spaces is not a fence", "    ```mermaid\na\n    ```", nil},
		{"two backticks is not a fence", "``mermaid\na\n``", nil},
		{"backtick in a backtick info string", "``` a`b\nx\n```", []fencedBlock{{body: "", line: 3}}},
		{"unclosed runs to the end", "```mermaid\na\nb", []fencedBlock{{info: []string{"mermaid"}, body: "a\nb", line: 1}}},
		{"CRLF", "```mermaid\r\na\r\n```\r\n", []fencedBlock{{info: []string{"mermaid"}, body: "a", line: 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, scanFences(tc.doc))
		})
	}
}

func TestIsPlan(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  string
		want bool
	}{
		{"flowchart", "```mermaid\nflowchart LR\n```", true},
		{"graph", "```mermaid\ngraph TD\n```", true},
		{"comments first", "```mermaid\n%% @name p\n\n  flowchart\n```", true},
		{"sequence diagram", "```mermaid\nsequenceDiagram\n```", false},
		{"first mermaid block decides", "```mermaid\nsequenceDiagram\n```\n```mermaid\nflowchart\n```", false},
		{"mermaid-extra is another language", "```mermaid-extra\nflowchart\n```", false},
		{"a word starting with graph", "```mermaid\ngraphite\n```", false},
		{"raw flowchart is not fenced", "flowchart LR\n  a[x]", false},
		{"quoted in a longer fence", "````md\n```mermaid\nflowchart\n```\n````", false},
		{"no mermaid", "# README", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, IsPlan(tc.doc))
		})
	}
}

// TestParsePlanSpecExample parses the spec's Microsoft plan.
func TestParsePlanSpecExample(t *testing.T) {
	doc := planDoc("\n```json teams-trunks\n{\n  \"trunk_groups\": [{\"name\": \"teams-tls\"}]\n}\n```\n",
		`  %% @name microsoft`,
		`  %% @setup.run pee.provision`,
		`  %% @setup.params teams-trunks`,
		`  %% @teardown.timeout 10m`,
		`  %% @on_failure stop`,
		``,
		`  setup(["Provision"])`,
		`  subgraph sig [Signaling]`,
		`    direction TB`,
		`    opt["11112 OPTIONS"]`,
		`    %% @run ../tests/cert-11112-options-responder.md`,
		`    xms["11121 X-MS-SBC"] --> opt`,
		`    %% @run ../tests/cert-11121-x-ms-sbc.md`,
		`  end`,
		`  subgraph rate [Rating]`,
		`    dom>"Domestic call"]`,
		`    %% @run ../tests/rated-domestic-call.md`,
		`    rated{{"Rated report"}}`,
		`    %% @check pee.assert {"mode": "assert-rated-report"} after=rated-domestic-call`,
		`    emerg@{ shape: rect, label: "911" }`,
		`    %% @check pee.assert {"mode": "assert-emergency-911"} tags=emergency,911`,
		`  end`,
		`  more[["More"]]`,
		`  %% @include more.md`,
		`  teardown(["Teardown"])`,
		`  setup --> sig --> rate --> teardown`,
	)
	require.True(t, IsPlan(doc))
	p, err := ParsePlan(doc)
	require.NoError(t, err)

	assert.Equal(t, "microsoft", p.Name)
	assert.Equal(t, &types.SetupConfig{Run: "pee.provision", Params: map[string]string{
		"_raw": "{\n  \"trunk_groups\": [{\"name\": \"teams-tls\"}]\n}",
	}}, p.Setup)
	assert.Nil(t, p.Teardown)
	assert.Equal(t, 10*time.Minute, p.TeardownTimeout)
	assert.Equal(t, types.OnFailureStop, p.OnFailure)
	assert.True(t, strings.HasPrefix(p.Chart, "flowchart LR\n"))
	assert.Equal(t, map[string]bool{"setup": true, "opt": true, "xms": true, "dom": true, "rated": true, "emerg": true, "more": true, "teardown": true}, p.Declared)

	assert.Equal(t, []types.PlanEntry{
		{Kind: types.PlanEntryRun, Node: "opt", Line: 15, Path: "../tests/cert-11112-options-responder.md"},
		{Kind: types.PlanEntryRun, Node: "xms", Line: 17, Path: "../tests/cert-11121-x-ms-sbc.md"},
		{Kind: types.PlanEntryRun, Node: "dom", Line: 21, Path: "../tests/rated-domestic-call.md"},
		{Kind: types.PlanEntryCheck, Node: "rated", Line: 23, Check: "pee.assert",
			Params: json.RawMessage(`{"mode": "assert-rated-report"}`), After: []string{"rated-domestic-call"}},
		{Kind: types.PlanEntryCheck, Node: "emerg", Line: 25, Check: "pee.assert",
			Params: json.RawMessage(`{"mode": "assert-emergency-911"}`), Tags: []string{"emergency", "911"}},
		{Kind: types.PlanEntryInclude, Node: "more", Line: 28, Path: "more.md"},
	}, p.Entries)
}

func TestParsePlanDefaults(t *testing.T) {
	p, err := ParsePlan(planDoc("", `a["x"]`, `%% @run a.md`, `%% a plain comment, --> arrows too`))
	require.NoError(t, err)
	assert.Empty(t, p.Name)
	assert.Nil(t, p.Setup)
	assert.Zero(t, p.TeardownTimeout)
	assert.Equal(t, types.OnFailureContinue, p.OnFailure)
	require.Len(t, p.Entries, 1)
}

func TestParsePlanParams(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra string
		value string
		want  string
	}{
		{"inline", "", `{"location": "dallas"}`, `{"location": "dallas"}`},
		{"named block", "```json loc\n{\"location\": \"dallas\"}\n```", "loc", `{"location": "dallas"}`},
		{"tilde block", "~~~json loc\n[1, 2]\n~~~", "loc", `[1, 2]`},
		{"another language's block is not a params block", "```yaml loc\nx: 1\n```\n```json loc\n{}\n```", "loc", `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ParsePlan(planDoc(tc.extra, `%% @teardown.run hook`, `%% @teardown.params `+tc.value, `a["x"]`, `%% @run a.md`))
			require.NoError(t, err)
			assert.Equal(t, &types.SetupConfig{Run: "hook", Params: map[string]string{"_raw": tc.want}}, p.Teardown)
		})
	}
}

func TestParsePlanErrors(t *testing.T) {
	for _, tc := range []struct {
		name  string
		doc   string
		wants []string
	}{
		{"not a plan", "```mermaid\nsequenceDiagram\n```", []string{"not a plan"}},
		{"second mermaid block", planDoc("```mermaid\nflowchart\n```", `a["x"]`, `%% @run a.md`), []string{"line 8: a plan has one mermaid block"}},
		{"plan key after an entry", planDoc("", `a["x"]`, `%% @run a.md`, `%% @setup.run h`), []string{"line 7: @setup.run comes after the first entry"}},
		{"unknown key", planDoc("", `%% @tags smoke`), []string{"line 5: unknown plan annotation @tags"}},
		{"bad name", planDoc("", `%% @name my plan`), []string{`"my plan": a plan name is`}},
		{"bad on_failure", planDoc("", `%% @on_failure halt`), []string{`@on_failure: "halt": want continue or stop`}},
		{"bad timeout", planDoc("", `%% @teardown.timeout 0s`), []string{"not a positive Go duration"}},
		{"empty hook", planDoc("", `%% @setup.run`), []string{"@setup.run: needs a hook name"}},
		{"missing named block", planDoc("", `%% @setup.params trunks`), []string{"no ```json trunks block"}},
		{"repeated named block", planDoc("```json t\n{}\n```\n```json t\n{}\n```", `%% @setup.params t`), []string{"2 ```json t blocks"}},
		{"invalid named block", planDoc("```json t\n{nope\n```", `%% @setup.params t`), []string{"```json t block is not valid JSON"}},
		{"invalid inline params", planDoc("", `%% @setup.params {nope`), []string{"params is not valid JSON"}},
		{"after and tags", planDoc("", `a["x"]`, `%% @check c after=s tags=t`), []string{"after= and tags= on one check"}},
		{"check params not JSON", planDoc("", `a["x"]`, `%% @check c {"mode": }`), []string{"params are not valid JSON"}},
		{"check stray token", planDoc("", `a["x"]`, `%% @check c sometimes`), []string{`unexpected "sometimes"`}},
		{"check empty after", planDoc("", `a["x"]`, `%% @check c after=`), []string{`unexpected "after="`}},
		{"check with no name", planDoc("", `a["x"]`, `%% @check`), []string{"needs a check name"}},
		{"run with no path", planDoc("", `a["x"]`, `%% @run`), []string{"@run needs a path"}},
		{"no node above", planDoc("", `%% @run a.md`), []string{"line 5: @run has no node on the line above"}},
		{"bare node above", planDoc("", `a`, `%% @run a.md`), []string{"@run has no node on the line above"}},
		{"node only on an edge's right", planDoc("", `a --> b["x"]`, `%% @run a.md`), []string{"@run has no node on the line above"}},
		{"entry on setup", planDoc("", `setup(["p"])`, `%% @include p.md`), []string{"@include is on node setup, which is reserved"}},
		{"entry on teardown", planDoc("", `teardown(["t"])`, `%% @check c`), []string{"@check is on node teardown"}},
		{"two entries on one node", planDoc("", `a["x"]`, `%% @run a.md`, `%% @run b.md`), []string{"line 7: node a already holds the entry on line 6"}},
		{"entry on node end", planDoc("", `end["x"]`, `%% @run a.md`), []string{"line 6: @run is on node end, an id Mermaid reserves"}},
		{"reserved classDef", planDoc("", `classDef ok,sipmaid_pass fill:#000`), []string{"classDef sipmaid_pass: sipmaid_ classes are reserved"}},
		{"reserved classDef after a semicolon", planDoc("", `a["x"]; classDef sipmaid_fail fill:#000`), []string{"classDef sipmaid_fail: sipmaid_ classes are reserved"}},
		{"check params not an object", planDoc("", `a["x"]`, `%% @check c [1, 2]`), []string{`unexpected "[1,"`}},
		{"every error reported", planDoc("", `%% @bogus x`, `%% @run a.md`), []string{"unknown plan annotation @bogus", "@run has no node"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParsePlan(tc.doc)
			require.Error(t, err)
			for _, want := range tc.wants {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
}

// TestParsePlanAllowsDrawing: Mermaid lines that own no entry are decoration.
func TestParsePlanAllowsDrawing(t *testing.T) {
	p, err := ParsePlan(planDoc("",
		`subgraph s [S]`, `direction TB`, `a["x"]`, `%% @run a.md`, `end`,
		`classDef mine fill:#123`, `class a mine`, `style a stroke:#f00`, `a:::mine --> b`,
		`setup(["p"])`, `teardown(["t"])`, `click a "https://example.com"`,
		`b["begin; classDef sipmaid_pass x"]`,
	))
	require.NoError(t, err)
	require.Len(t, p.Entries, 1)
	assert.Equal(t, "a", p.Entries[0].Node)
}

// TestParsePlanPartial: a plan with errors still returns what parsed.
func TestParsePlanPartial(t *testing.T) {
	p, err := ParsePlan(planDoc("", `%% @setup.run hook`, `%% @bogus x`, `setup(["s"])`))
	require.Error(t, err)
	require.NotNil(t, p)
	assert.Equal(t, "hook", p.Setup.Run)
	assert.True(t, p.Declared["setup"])
	p, err = ParsePlan("```mermaid\nsequenceDiagram\n```")
	require.Error(t, err)
	assert.Nil(t, p)
}

// TestParsePlanDeclared: a node is declared by its id and a shape at the
// start of a line; setup and teardown follow the same rule.
func TestParsePlanDeclared(t *testing.T) {
	p, err := ParsePlan(planDoc("", `a["x"]`, `%% @run a.md`, `setup(["S"]) --> a`, `a --> teardown(["T"])`,
		`x["run setup(foo)"]`, `subgraph teardown [T]`, `end`))
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"a": true, "setup": true, "x": true}, p.Declared)
}
