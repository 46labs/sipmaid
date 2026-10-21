package validate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/types"
)

// scenarioDoc is a valid two-party scenario named name.
func scenarioDoc(name string, extra ...string) string {
	return "```mermaid\nsequenceDiagram\n  %% @name " + name + "\n" + strings.Join(extra, "\n") + `
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK
  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
` + "```\n"
}

// planFile is a plan whose flowchart holds lines.
func planFile(lines ...string) string {
	return "```mermaid\nflowchart LR\n" + strings.Join(lines, "\n") + "\n```\n"
}

// writeTree writes files under a temp dir and returns it.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	return dir
}

// validatePlanAt parses dir/name and validates it.
func validatePlanAt(t *testing.T, dir, name string, prepare func(*types.TestDefinition)) ([]types.SplicedEntry, []Error) {
	t.Helper()
	path := filepath.Join(dir, name)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	p, err := parser.ParsePlan(string(data))
	require.NoError(t, err)
	return ValidatePlan(path, p, prepare)
}

// TestValidatePlanSplices: nested includes splice in place, report under the
// top-level @include node and keep their own node and file.
func TestValidatePlanSplices(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"plans/top.md": planFile(
			`%% @setup.run hook`,
			`%% @setup.params {"location": "dallas"}`,
			`a["A"]`, `%% @run ../tests/a.md`,
			`m[["Mid"]]`, `%% @include mid.md`,
			`chk{{"after b"}}`, `%% @check verify after=b`,
			`z["Z"]`, `%% @run ../tests/z.md`,
		),
		"plans/mid.md": planFile(
			`%% @setup.params {"location":"dallas"}`,
			`b["B"]`, `%% @run ../tests/b.md`,
			`l[["Leaf"]]`, `%% @include sub/leaf.md`,
		),
		"plans/sub/leaf.md": planFile(
			`%% @setup.run hook`,
			`c["C"]`, `%% @run ../../tests/c.md`,
			`v{{"V"}}`, `%% @check verify {"mode": "x"}`,
		),
		"tests/a.md": scenarioDoc("a"),
		"tests/b.md": scenarioDoc("b"),
		"tests/c.md": scenarioDoc("c"),
		"tests/z.md": scenarioDoc("z"),
	})
	entries, errs := validatePlanAt(t, dir, "plans/top.md", nil)
	require.Empty(t, errs)

	type row struct{ kind, ref, node, include, source string }
	got := make([]row, 0, len(entries))
	for _, e := range entries {
		ref := e.Check
		if e.Kind == types.PlanEntryRun {
			ref = e.Scenario.Name
			assert.Equal(t, filepath.Join(dir, "tests", ref+".md"), e.File)
		}
		got = append(got, row{string(e.Kind), ref, e.Node, e.Include, e.SourceNode})
	}
	assert.Equal(t, []row{
		{"run", "a", "a", "", ""},
		{"run", "b", "m", "mid.md", "b"},
		{"run", "c", "m", "sub/leaf.md", "c"},
		{"check", "verify", "m", "sub/leaf.md", "v"},
		{"check", "verify", "chk", "", ""},
		{"run", "z", "z", "", ""},
	}, got)
}

// TestValidatePlanPrepare: prepare runs on each scenario before Validate.
func TestValidatePlanPrepare(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"p.md": planFile(`a["A"]`, `%% @run a.md`),
		"a.md": scenarioDoc("a", `  %% @session.refresh bogus`),
	})
	_, errs := validatePlanAt(t, dir, "p.md", nil)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Message, "@session.refresh")

	_, errs = validatePlanAt(t, dir, "p.md", func(td *types.TestDefinition) { td.SessionRefresh = "" })
	assert.Empty(t, errs)
}

func TestValidatePlanErrors(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"missing scenario", map[string]string{
			"p.md": planFile(`a["A"]`, `%% @run gone.md`),
		}, "line 4 [plan_run]: @run gone.md: open"},
		{"run of a plan", map[string]string{
			"p.md": planFile(`a["A"]`, `%% @run q.md`),
			"q.md": planFile(`b["B"]`, `%% @run a.md`),
		}, "@run q.md is a plan; include it with @include"},
		{"scenario that does not parse", map[string]string{
			"p.md": planFile(`a["A"]`, `%% @run a.md`),
			"a.md": "# prose",
		}, "@run a.md: no mermaid block found"},
		{"scenario that fails validation", map[string]string{
			"p.md": planFile(`a["A"]`, `%% @run a.md`),
			"a.md": scenarioDoc("a", `  %% @session.refresh bogus`),
		}, "[plan_scenario]: @run a.md: [session_refresh]"},
		{"missing include", map[string]string{
			"p.md": planFile(`i["I"]`, `%% @include gone.md`),
		}, "@include gone.md: open"},
		{"include of a scenario", map[string]string{
			"p.md": planFile(`i["I"]`, `%% @include a.md`),
			"a.md": scenarioDoc("a"),
		}, "@include a.md is not a plan"},
		{"include that does not parse", map[string]string{
			"p.md": planFile(`i["I"]`, `%% @include q.md`),
			"q.md": planFile(`%% @bogus x`),
		}, "@include q.md: line 3: unknown plan annotation @bogus"},
		{"empty include", map[string]string{
			"p.md": planFile(`i["I"]`, `%% @include q.md`),
			"q.md": planFile(`%% @name q`),
		}, "@include q.md splices no entries"},
		{"cycle", map[string]string{
			"p.md": planFile(`i["I"]`, `%% @include q.md`),
			"q.md": planFile(`j["J"]`, `%% @include p.md`),
		}, "q.md line 4: @include p.md is a cycle: p.md -> q.md -> p.md"},
		{"included twice", map[string]string{
			"p.md": planFile(`i["I"]`, `%% @include q.md`, `j["J"]`, `%% @include q.md`),
			"q.md": planFile(`c{{"C"}}`, `%% @check c`),
		}, "line 6 [plan_include]: @include q.md: the plan is already included"},
		{"included twice through nesting", map[string]string{
			"p.md": planFile(`i["I"]`, `%% @include q.md`, `j["J"]`, `%% @include r.md`),
			"q.md": planFile(`c{{"C"}}`, `%% @check c`),
			"r.md": planFile(`k["K"]`, `%% @include q.md`),
		}, "r.md line 4: @include q.md: the plan is already included"},
		{"different setup hook", map[string]string{
			"p.md": planFile(`%% @setup.run one`, `i["I"]`, `%% @include q.md`),
			"q.md": planFile(`%% @setup.run two`, `c{{"C"}}`, `%% @check c`),
		}, `@include q.md: @setup.run "two" differs from the top-level plan's "one"`},
		{"setup hook the top level lacks", map[string]string{
			"p.md": planFile(`i["I"]`, `%% @include q.md`),
			"q.md": planFile(`%% @setup.run two`, `c{{"C"}}`, `%% @check c`),
		}, `@setup.run "two" differs from the top-level plan's ""`},
		{"reordered params keys", map[string]string{
			"p.md": planFile(`%% @setup.params {"a": 1, "b": 2}`, `i["I"]`, `%% @include q.md`),
			"q.md": planFile(`%% @setup.params {"b": 2, "a": 1}`, `c{{"C"}}`, `%% @check c`),
		}, "@include q.md: @setup.params differs from the top-level plan's"},
		{"teardown params", map[string]string{
			"p.md": planFile(`i["I"]`, `%% @include q.md`),
			"q.md": planFile(`%% @teardown.params {}`, `c{{"C"}}`, `%% @check c`),
		}, "@teardown.params differs"},
		{"duplicate scenario name", map[string]string{
			"p.md": planFile(`a["A"]`, `%% @run a.md`, `b["B"]`, `%% @run a.md`),
			"a.md": scenarioDoc("a"),
		}, `line 6 [plan_names]: @run a.md: scenario "a" also runs from a.md`},
		{"duplicate scenario name across includes", map[string]string{
			"p.md": planFile(`a["A"]`, `%% @run a.md`, `i["I"]`, `%% @include q.md`),
			"q.md": planFile(`b["B"]`, `%% @run a.md`),
			"a.md": scenarioDoc("a"),
		}, `q.md line 4: @run a.md: scenario "a" also runs`},
		{"after a later scenario", map[string]string{
			"p.md": planFile(`c{{"C"}}`, `%% @check v after=a`, `a["A"]`, `%% @run a.md`),
			"a.md": scenarioDoc("a"),
		}, "line 4 [plan_after]: @check v after=a: no earlier @run has that @name"},
		{"after an unknown scenario", map[string]string{
			"p.md": planFile(`a["A"]`, `%% @run a.md`, `c{{"C"}}`, `%% @check v after=a,nope`),
			"a.md": scenarioDoc("a"),
		}, "@check v after=nope: no earlier @run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, tc.files)
			_, errs := validatePlanAt(t, dir, "p.md", nil)
			msgs := make([]string, 0, len(errs))
			for _, e := range errs {
				msgs = append(msgs, e.String())
			}
			assert.Contains(t, strings.Join(msgs, "\n"), tc.want)
		})
	}
}

// TestValidatePlanIncludeThroughSymlink: a plan reached through a linked
// directory is the same plan.
func TestValidatePlanIncludeThroughSymlink(t *testing.T) {
	for _, tc := range []struct {
		name, plan, want string
	}{
		{"included twice", planFile(`i["I"]`, `%% @include q.md`, `j["J"]`, `%% @include alias/q.md`), "@include alias/q.md: the plan is already included"},
		{"cycle", planFile(`i["I"]`, `%% @include alias/p.md`), "@include alias/p.md is a cycle: p.md -> alias/p.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{"p.md": tc.plan, "q.md": planFile(`c{{"C"}}`, `%% @check c`)})
			require.NoError(t, os.Symlink(".", filepath.Join(dir, "alias")))
			_, errs := validatePlanAt(t, dir, "p.md", nil)
			require.NotEmpty(t, errs)
			assert.Contains(t, errs[0].String(), tc.want)
		})
	}
}

// TestValidatePlanHooksMatch: absent keys and params equal after
// json.Compact are not differences.
func TestValidatePlanHooksMatch(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"p.md": planFile(`%% @setup.run hook`, `%% @setup.params {"a": 1}`, `%% @teardown.run hook`, `i["I"]`, `%% @include q.md`, `j["J"]`, `%% @include r.md`),
		"q.md": planFile(`%% @setup.run hook`, "%% @setup.params ab", `%% @teardown.timeout 1m`, `c{{"C"}}`, `%% @check c`) + "```json ab\n{\n  \"a\":  1\n}\n```\n",
		"r.md": planFile(`d{{"D"}}`, `%% @check d`),
	})
	_, errs := validatePlanAt(t, dir, "p.md", nil)
	assert.Empty(t, errs)
}
