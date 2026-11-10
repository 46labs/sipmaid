package sipmaid

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/setup"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

type nopCheck struct{}

func (nopCheck) Check(context.Context, json.RawMessage, *variables.Variables) error { return nil }

// planScenario is a valid scenario with tags and optional extra annotations.
func planScenario(name, tags string, extra ...string) string {
	return "```mermaid\nsequenceDiagram\n  %% @name " + name + "\n  %% @tags " + tags + "\n" +
		strings.Join(extra, "\n") + `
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

// preflightAt writes files to a temp dir and preflights dir/plan.md.
func preflightAt(t *testing.T, cfg *runConfig, files map[string]string) (*types.Plan, []plannedEntry, []string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	path := filepath.Join(dir, "plan.md")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return preflightPlan(cfg, path, data)
}

func TestPreflightPlanNamesAndResolves(t *testing.T) {
	t.Parallel()
	reg := setup.NewRegistry()
	reg.Register("hook", &failingSetup{})
	reg.RegisterCheck("verify", nopCheck{})
	files := map[string]string{
		"plan.md": "```mermaid\nflowchart LR\n%% @setup.run hook\n" +
			"a[\"A\"]\n%% @run a.md\nv{{\"V\"}}\n%% @check verify after=a\n```\n",
		"a.md": planScenario("a", "smoke", "  %% @setup.run hook"),
	}
	p, entries, errs := preflightAt(t, &runConfig{registry: reg}, files)
	require.Empty(t, errs)
	assert.Equal(t, "plan", p.Name, "the file's base name when @name is absent")
	require.Len(t, entries, 2)
	assert.True(t, entries[0].selected && entries[1].selected)

	_, entries, errs = preflightAt(t, &runConfig{registry: setup.NewRegistry()}, files)
	assert.Nil(t, entries)
	assert.ElementsMatch(t, []string{
		`@setup.run: setup function "hook" not registered`,
		`a.md: @setup.run: setup function "hook" not registered`,
		`@check verify: check not registered`,
	}, errs)
}

// TestPreflightPlanActions: a scenario's unregistered @action fails the plan's
// preflight, before its setup.
func TestPreflightPlanActions(t *testing.T) {
	t.Parallel()
	scenario := planScenario("a", "smoke")
	scenario = strings.Replace(scenario, "  UAC->>UAS: BYE\n", "  %% @action flip\n  UAC->>UAS: BYE\n", 1)
	files := map[string]string{
		"plan.md": "```mermaid\nflowchart LR\na[\"A\"]\n%% @run a.md\n```\n",
		"a.md":    scenario,
	}
	_, entries, errs := preflightAt(t, &runConfig{registry: setup.NewRegistry()}, files)
	assert.Nil(t, entries)
	assert.Equal(t, []string{`a.md: @action "flip" not registered`}, errs)

	reg := setup.NewRegistry()
	reg.RegisterAction("flip", &phaseAction{})
	_, _, errs = preflightAt(t, &runConfig{registry: reg}, files)
	assert.Empty(t, errs)
}

func TestPreflightPlanErrors(t *testing.T) {
	t.Parallel()
	reg := setup.NewRegistry()
	p, entries, errs := preflightAt(t, &runConfig{registry: reg}, map[string]string{
		"plan.md": "```mermaid\nflowchart LR\n%% @bogus x\n%% @run a.md\n```\n",
	})
	require.NotNil(t, p, "the partial plan")
	assert.Equal(t, "plan", p.Name)
	assert.Nil(t, entries)
	assert.Equal(t, []string{
		"line 3: unknown plan annotation @bogus",
		`line 4: @run has no node on the line above; declare one there, as id["label"]`,
	}, errs)

	p, _, errs = preflightAt(t, &runConfig{registry: reg}, map[string]string{
		"plan.md": "```mermaid\nflowchart LR\n%% @name named\na[\"A\"]\n%% @run gone.md\n```\n",
	})
	require.NotNil(t, p)
	assert.Equal(t, "named", p.Name)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0], "@run gone.md")
}

// TestPreflightPlanBenchmarkOverrides: --calls supplies a plan scenario's stop
// condition before validation, as it does for a scenario run alone.
func TestPreflightPlanBenchmarkOverrides(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"plan.md": "```mermaid\nflowchart LR\nb[\"B\"]\n%% @run b.md\n```\n",
		"b.md": planScenario("b", "bench", "  %% @cps 2", "  %% @concurrency 2",
			"  %% @from random +1NXXNXXXXXX", "  %% @to random +1NXXNXXXXXX"),
	}
	_, _, errs := preflightAt(t, &runConfig{registry: setup.NewRegistry()}, files)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0], "stop condition")

	_, entries, errs := preflightAt(t, &runConfig{registry: setup.NewRegistry(), benchCalls: 5}, files)
	require.Empty(t, errs)
	assert.Equal(t, 5, entries[0].Scenario.Benchmark.Calls)
}

func TestSelectEntries(t *testing.T) {
	t.Parallel()
	run := func(name string, tags ...string) types.SplicedEntry {
		return types.SplicedEntry{
			PlanEntry: types.PlanEntry{Kind: types.PlanEntryRun},
			Scenario:  &types.TestDefinition{Name: name, Tags: tags},
		}
	}
	check := func(after, tags []string) types.SplicedEntry {
		return types.SplicedEntry{PlanEntry: types.PlanEntry{Kind: types.PlanEntryCheck, After: after, Tags: tags}}
	}
	entries := []types.SplicedEntry{
		run("basic", "smoke"),
		run("rated", "rating"),
		check([]string{"rated"}, nil),
		check([]string{"basic", "rated"}, nil),
		check(nil, []string{"emergency"}),
		check(nil, nil),
	}
	for _, tc := range []struct {
		name   string
		filter []string
		want   []bool
	}{
		{"no filter selects everything", nil, []bool{true, true, true, true, true, true}},
		{"scenario tag", []string{"rating"}, []bool{false, true, true, false, false, false}},
		{"after needs every scenario", []string{"smoke", "rating"}, []bool{true, true, true, true, false, false}},
		{"check tag alone", []string{"emergency"}, []bool{false, false, false, false, true, false}},
		{"nothing matches", []string{"none"}, []bool{false, false, false, false, false, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []bool
			for _, e := range selectEntries(entries, tc.filter) {
				got = append(got, e.selected)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestErrText(t *testing.T) {
	t.Parallel()
	assert.Empty(t, errText(nil))
	assert.Equal(t, "failed with an empty error", errText(errors.New(" \n")))
	assert.Equal(t, "boom", errText(errors.New("boom\nmore")))
}
