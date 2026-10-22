package validate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/types"
)

// ValidatePlan splices the includes of the plan read from path, reads and
// validates every scenario it runs, and checks the rules that span files
// (docs/specs/2026-10-21-test-plans-design.md, section 1). prepare, when set,
// runs on each scenario before Validate: the run's benchmark overrides. It
// returns the entries in run order.
func ValidatePlan(path string, p *types.Plan, prepare func(*types.TestDefinition)) ([]types.SplicedEntry, []Error) {
	top, err := filepath.Abs(path)
	if err != nil {
		return nil, []Error{{Rule: "plan_path", Message: err.Error()}}
	}
	root := stackedPlan{path: top, id: fileID(top)}
	v := planValidator{top: p, file: top, dir: filepath.Dir(top), prepare: prepare, seen: map[string]bool{root.id: true}}
	entries := v.splice(top, p, "", []stackedPlan{root})
	v.checkNames(entries)
	return entries, v.errs
}

// stackedPlan is a plan on the include stack: its path as written, resolved,
// and its identity, which sees through symbolic links.
type stackedPlan struct{ path, id string }

// fileID is path with its symbolic links resolved; path itself when it
// cannot be (a missing file is reported when it is read).
func fileID(path string) string {
	if id, err := filepath.EvalSymlinks(path); err == nil {
		return id
	}
	return path
}

type planValidator struct {
	top     *types.Plan
	file    string // the top-level plan, absolute
	dir     string // its directory
	prepare func(*types.TestDefinition)
	seen    map[string]bool // fileID of every plan read
	errs    []Error
}

// fail records an error on line of file; one in an included plan names it.
func (v *planValidator) fail(file string, line int, rule, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if file != v.file {
		v.errs = append(v.errs, Error{Rule: rule, Message: fmt.Sprintf("%s line %d: %s", v.rel(file), line, msg)})
		return
	}
	v.errs = append(v.errs, Error{Line: line, Rule: rule, Message: msg})
}

// rel is file relative to the top-level plan's directory, '/'-separated.
func (v *planValidator) rel(file string) string {
	r, err := filepath.Rel(v.dir, file)
	if err != nil {
		return file
	}
	return filepath.ToSlash(r)
}

// splice returns p's entries with its includes spliced in place. file is p's
// path, node the top-level @include node when p is included, stack the plans
// that include p, p last.
func (v *planValidator) splice(file string, p *types.Plan, node string, stack []stackedPlan) []types.SplicedEntry {
	var out []types.SplicedEntry
	for _, e := range p.Entries {
		target := e.Path
		if target != "" && !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(file), target)
		}
		if e.Kind == types.PlanEntryInclude {
			top := node
			if top == "" {
				top = e.Node
			}
			inc := stackedPlan{path: target, id: fileID(target)}
			if child := v.include(file, e, inc, stack); child != nil {
				out = append(out, v.splice(target, child, top, append(slices.Clone(stack), inc))...)
			}
			continue
		}
		se := types.SplicedEntry{PlanEntry: e}
		if node != "" {
			se.Node, se.SourceNode, se.Include = node, e.Node, v.rel(file)
		}
		if e.Kind == types.PlanEntryRun {
			se.File = target
			se.Scenario = v.scenario(file, e, target)
		}
		out = append(out, se)
	}
	return out
}

// include reads and parses an included plan; nil when it cannot be spliced.
func (v *planValidator) include(file string, e types.PlanEntry, inc stackedPlan, stack []stackedPlan) *types.Plan {
	switch {
	case slices.ContainsFunc(stack, func(s stackedPlan) bool { return s.id == inc.id }):
		chain := make([]string, 0, len(stack)+1)
		for _, s := range append(slices.Clone(stack), inc) {
			chain = append(chain, v.rel(s.path))
		}
		v.fail(file, e.Line, "plan_include", "@include %s is a cycle: %s", e.Path, strings.Join(chain, " -> "))
		return nil
	case v.seen[inc.id]:
		v.fail(file, e.Line, "plan_include", "@include %s: the plan is already included; a plan file is included once", e.Path)
		return nil
	}
	v.seen[inc.id] = true
	data, err := os.ReadFile(inc.path)
	if err != nil {
		v.fail(file, e.Line, "plan_include", "@include %s: %v", e.Path, err)
		return nil
	}
	if !parser.IsPlan(string(data)) {
		v.fail(file, e.Line, "plan_include", "@include %s is not a plan (its mermaid block is not a flowchart)", e.Path)
		return nil
	}
	child, err := parser.ParsePlan(string(data))
	if err != nil {
		for msg := range strings.SplitSeq(err.Error(), "\n") {
			v.fail(file, e.Line, "plan_include", "@include %s: %s", e.Path, msg)
		}
		return nil
	}
	if len(child.Entries) == 0 {
		v.fail(file, e.Line, "plan_include", "@include %s splices no entries", e.Path)
	}
	v.sameHooks(file, e, child)
	return child
}

// sameHooks reports an included plan's setup or teardown key that is set and
// differs from the top-level plan's: only the top-level plan provisions.
func (v *planValidator) sameHooks(file string, e types.PlanEntry, child *types.Plan) {
	for _, h := range []struct {
		key      string
		top, inc *types.SetupConfig
	}{{"setup", v.top.Setup, child.Setup}, {"teardown", v.top.Teardown, child.Teardown}} {
		if run := hookRun(h.inc); run != "" && run != hookRun(h.top) {
			v.fail(file, e.Line, "plan_include", "@include %s: @%s.run %q differs from the top-level plan's %q", e.Path, h.key, run, hookRun(h.top))
		}
		if raw, ok := hookParams(h.inc); ok {
			if topRaw, topOK := hookParams(h.top); !topOK || !sameJSON(raw, topRaw) {
				v.fail(file, e.Line, "plan_include", "@include %s: @%s.params differs from the top-level plan's", e.Path, h.key)
			}
		}
	}
}

func hookRun(c *types.SetupConfig) string {
	if c == nil {
		return ""
	}
	return c.Run
}

func hookParams(c *types.SetupConfig) (string, bool) {
	if c == nil {
		return "", false
	}
	raw, ok := c.Params["_raw"]
	return raw, ok
}

// sameJSON compares two JSON bodies byte for byte after json.Compact:
// whitespace aside, exact, so reordered keys differ.
func sameJSON(a, b string) bool {
	var x, y bytes.Buffer
	if json.Compact(&x, []byte(a)) != nil || json.Compact(&y, []byte(b)) != nil {
		return false
	}
	return bytes.Equal(x.Bytes(), y.Bytes())
}

// scenario reads, parses and validates a @run scenario; nil when it cannot
// be parsed.
func (v *planValidator) scenario(file string, e types.PlanEntry, target string) *types.TestDefinition {
	data, err := os.ReadFile(target)
	if err != nil {
		v.fail(file, e.Line, "plan_run", "@run %s: %v", e.Path, err)
		return nil
	}
	if parser.IsPlan(string(data)) {
		v.fail(file, e.Line, "plan_run", "@run %s is a plan; include it with @include", e.Path)
		return nil
	}
	td, err := parser.Parse(string(data))
	if err != nil {
		v.fail(file, e.Line, "plan_run", "@run %s: %v", e.Path, err)
		return nil
	}
	if v.prepare != nil {
		v.prepare(td)
	}
	for _, ve := range Validate(td) {
		v.fail(file, e.Line, "plan_scenario", "@run %s: %s", e.Path, ve)
	}
	return td
}

// checkNames enforces unique scenario names and after= targets that name an
// earlier @run, over the spliced list.
func (v *planValidator) checkNames(entries []types.SplicedEntry) {
	ran := map[string]string{} // scenario @name to the @run that ran it
	for _, e := range entries {
		file := v.file
		if e.Include != "" {
			file = filepath.Join(v.dir, filepath.FromSlash(e.Include))
		}
		switch {
		case e.Kind == types.PlanEntryRun && e.Scenario != nil && e.Scenario.Name != "":
			if prev, dup := ran[e.Scenario.Name]; dup {
				v.fail(file, e.Line, "plan_names", "@run %s: scenario %q also runs from %s; scenario names are unique in a plan", e.Path, e.Scenario.Name, prev)
				continue
			}
			ran[e.Scenario.Name] = e.Path
		case e.Kind == types.PlanEntryCheck:
			for _, a := range e.After {
				if _, ok := ran[a]; !ok {
					v.fail(file, e.Line, "plan_after", "@check %s after=%s: no earlier @run has that @name", e.Check, a)
				}
			}
		}
	}
}
