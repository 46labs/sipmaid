package sipmaid

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/setup"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/validate"
)

// plannedEntry is a spliced plan entry and whether the tag filter selected it.
type plannedEntry struct {
	types.SplicedEntry
	selected bool
}

// preflightPlan checks everything the plan at path needs before its setup
// runs: parse, includes, benchmark overrides, validation, tag selection and
// the registry (docs/specs/2026-10-21-test-plans-design.md, section 4). Any
// error means no hook may be called; the plan comes back named either way
// when it parsed.
func preflightPlan(cfg *runConfig, path string, data []byte) (*types.Plan, []plannedEntry, []string) {
	p, err := parser.ParsePlan(string(data))
	if err != nil {
		return nil, nil, strings.Split(err.Error(), "\n")
	}
	if p.Name == "" {
		p.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	spliced, valErrs := validate.ValidatePlan(path, p, func(td *types.TestDefinition) {
		applyBenchmarkOverrides(td, cfg)
	})
	var errs []string
	for _, e := range valErrs {
		errs = append(errs, e.String())
	}
	errs = append(errs, resolvePlanHooks(cfg.registry, p, spliced)...)
	if len(errs) > 0 {
		return p, nil, errs
	}
	return p, selectEntries(spliced, cfg.tags), nil
}

// resolvePlanHooks names every hook and check the plan calls that the
// registry lacks.
func resolvePlanHooks(reg *setup.Registry, p *types.Plan, spliced []types.SplicedEntry) []string {
	var errs []string
	need := func(where string, c *types.SetupConfig) {
		if c == nil || c.Run == "" {
			return
		}
		if _, ok := reg.Get(c.Run); !ok {
			errs = append(errs, fmt.Sprintf("%s: setup function %q not registered", where, c.Run))
		}
	}
	need("@setup.run", p.Setup)
	need("@teardown.run", p.Teardown)
	for _, e := range spliced {
		switch {
		case e.Kind == types.PlanEntryRun && e.Scenario != nil:
			need(e.Path+": @setup.run", e.Scenario.Setup)
			need(e.Path+": @teardown.run", e.Scenario.Teardown)
		case e.Kind == types.PlanEntryCheck:
			if _, ok := reg.GetCheck(e.Check); !ok {
				errs = append(errs, fmt.Sprintf("@check %s: check not registered", e.Check))
			}
		}
	}
	return errs
}

// selectEntries applies the tag filter: a scenario by its own @tags, a check
// with after= when all its scenarios are selected, any other check by its
// tags= (an untagged one only with no filter).
func selectEntries(spliced []types.SplicedEntry, filter []string) []plannedEntry {
	out := make([]plannedEntry, len(spliced))
	selected := map[string]bool{}
	for i, e := range spliced {
		sel := len(filter) == 0
		switch {
		case e.Kind == types.PlanEntryRun:
			sel = sel || matchesTags(e.Scenario.Tags, filter)
			if sel {
				selected[e.Scenario.Name] = true
			}
		case len(e.After) > 0:
			sel = true
			for _, a := range e.After {
				sel = sel && selected[a]
			}
		default:
			sel = sel || matchesTags(e.Tags, filter)
		}
		out[i] = plannedEntry{SplicedEntry: e, selected: sel}
	}
	return out
}
