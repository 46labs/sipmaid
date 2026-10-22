package parser

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/46labs/sipmaid/pkg/types"
)

// fencedBlock is one CommonMark fenced code block.
type fencedBlock struct {
	info []string // the info string's words
	body string
	line int // file line of the opening fence, from 1
}

func (b fencedBlock) is(word string) bool { return len(b.info) > 0 && b.info[0] == word }

// scanFences reads doc's fenced code blocks as CommonMark does: a fence opens
// with three or more backticks or tildes after at most three spaces and closes
// on a line of the same character, at least as long, with nothing after it.
// Nothing inside an open fence is scanned; an unclosed fence runs to the end.
func scanFences(doc string) []fencedBlock {
	lines := strings.Split(doc, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	var blocks []fencedBlock
	for i := 0; i < len(lines); i++ {
		indent, fence, info, ok := openFence(lines[i])
		if !ok {
			continue
		}
		b := fencedBlock{line: i + 1}
		if words := strings.Fields(info); len(words) > 0 {
			b.info = words
		}
		var body []string
		for i++; i < len(lines) && !closesFence(lines[i], fence); i++ {
			body = append(body, dedent(lines[i], indent))
		}
		b.body = strings.Join(body, "\n")
		blocks = append(blocks, b)
	}
	return blocks
}

// openFence returns an opening fence's indentation, its run of fence
// characters and its info string.
func openFence(line string) (indent int, fence, info string, ok bool) {
	rest := strings.TrimLeft(line, " ")
	indent = len(line) - len(rest)
	if indent > 3 || rest == "" || (rest[0] != '`' && rest[0] != '~') {
		return 0, "", "", false
	}
	n := len(rest) - len(strings.TrimLeft(rest, rest[:1]))
	fence, info = rest[:n], strings.TrimSpace(rest[n:])
	// A backtick fence's info string cannot hold a backtick (CommonMark 4.5).
	if n < 3 || (fence[0] == '`' && strings.Contains(info, "`")) {
		return 0, "", "", false
	}
	return indent, fence, info, true
}

func closesFence(line, fence string) bool {
	rest := strings.TrimLeft(line, " ")
	if len(line)-len(rest) > 3 {
		return false
	}
	run := strings.TrimLeft(rest, fence[:1])
	return len(rest)-len(run) >= len(fence) && strings.TrimSpace(run) == ""
}

// dedent removes up to n leading spaces.
func dedent(line string, n int) string {
	for i := 0; i < n && strings.HasPrefix(line, " "); i++ {
		line = line[1:]
	}
	return line
}

// isFlowchart reports whether a Mermaid body's first line that is neither
// blank nor a %% comment declares a flowchart.
func isFlowchart(body string) bool {
	for l := range strings.SplitSeq(body, "\n") {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "%%") {
			continue
		}
		f := strings.Fields(t)[0]
		return f == "flowchart" || f == "graph"
	}
	return false
}

// IsPlan reports whether doc is a test plan: its first mermaid block is a
// flowchart. A scenario's is a sequenceDiagram.
func IsPlan(doc string) bool {
	for _, b := range scanFences(doc) {
		if b.is("mermaid") {
			return isFlowchart(b.body)
		}
	}
	return false
}

var (
	// nodeDecl matches a node declared with a shape at the start of a line.
	nodeDecl = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_]*)(\[|\(|\{|>|@\{)`)
	planName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// ParsePlan reads a test plan. It returns every parse error in the file,
// each with its line, joined, and the plan as far as it parsed (nil when the
// file is not a plan).
func ParsePlan(doc string) (*types.Plan, error) {
	blocks := scanFences(doc)
	var chart *fencedBlock
	var errs []error
	for i := range blocks {
		if !blocks[i].is("mermaid") {
			continue
		}
		if chart != nil {
			errs = append(errs, fmt.Errorf("line %d: a plan has one mermaid block", blocks[i].line))
			continue
		}
		chart = &blocks[i]
	}
	if chart == nil || !isFlowchart(chart.body) {
		return nil, errors.New("not a plan: no mermaid flowchart block")
	}
	ps := planParser{
		plan:   &types.Plan{OnFailure: types.OnFailureContinue, Chart: chart.body, Declared: map[string]bool{}},
		blocks: blocks,
		nodes:  map[string]int{},
	}
	for i, line := range strings.Split(chart.body, "\n") {
		ps.line(chart.line+1+i, strings.TrimSpace(line))
	}
	return ps.plan, errors.Join(append(errs, ps.errs...)...)
}

type planParser struct {
	plan    *types.Plan
	blocks  []fencedBlock
	drawing string         // the last line that is neither blank nor %%
	nodes   map[string]int // node id to the line of the entry on it
	started bool           // an entry line has been read
	errs    []error
}

func (ps *planParser) failf(line int, format string, args ...any) {
	ps.errs = append(ps.errs, fmt.Errorf("line %d: %s", line, fmt.Sprintf(format, args...)))
}

func (ps *planParser) line(n int, line string) {
	switch {
	case line == "":
	case strings.HasPrefix(line, "%%"):
		if attr, ok := parseAttribute(line); ok {
			ps.attr(n, attr)
		}
	default:
		ps.drawing = line
		if m := nodeDecl.FindStringSubmatch(line); m != nil {
			ps.plan.Declared[m[1]] = true
		}
		for _, stmt := range statements(line) {
			f := strings.Fields(stmt)
			if len(f) < 2 || f[0] != "classDef" {
				continue
			}
			for c := range strings.SplitSeq(f[1], ",") {
				if strings.HasPrefix(c, "sipmaid_") {
					ps.failf(n, "classDef %s: sipmaid_ classes are reserved for the plan report", c)
				}
			}
		}
	}
}

// statements splits a Mermaid line at the ';' separators outside quoted text.
func statements(line string) []string {
	var out []string
	quoted, start := false, 0
	for i, r := range line {
		switch {
		case r == '"':
			quoted = !quoted
		case r == ';' && !quoted:
			out = append(out, line[start:i])
			start = i + 1
		}
	}
	return append(out, line[start:])
}

func (ps *planParser) attr(n int, a attribute) {
	switch a.key {
	case "run", "include":
		ps.entry(n, types.PlanEntry{Kind: types.PlanEntryKind(a.key), Path: a.value})
	case "check":
		e, err := parseCheck(a.value)
		if err != nil {
			ps.started = true
			ps.failf(n, "@check: %v", err)
			return
		}
		ps.entry(n, e)
	default:
		set, ok := planKeys[a.key]
		switch {
		case !ok:
			ps.failf(n, "unknown plan annotation @%s", a.key)
		case ps.started:
			ps.failf(n, "@%s comes after the first entry; plan keys go before it", a.key)
		default:
			if err := set(ps, a.value); err != nil {
				ps.failf(n, "@%s: %v", a.key, err)
			}
		}
	}
}

// entry attaches e to the node declared on the line above it.
func (ps *planParser) entry(n int, e types.PlanEntry) {
	ps.started = true
	e.Line = n
	if e.Kind != types.PlanEntryCheck && e.Path == "" {
		ps.failf(n, "@%s needs a path", e.Kind)
		return
	}
	m := nodeDecl.FindStringSubmatch(ps.drawing)
	if m == nil {
		ps.failf(n, `@%s has no node on the line above; declare one there, as id["label"]`, e.Kind)
		return
	}
	switch id := m[1]; {
	case id == "end":
		ps.failf(n, "@%s is on node end, an id Mermaid reserves", e.Kind)
	case id == "setup" || id == "teardown":
		ps.failf(n, "@%s is on node %s, which is reserved for the plan's own %s", e.Kind, id, id)
	case ps.nodes[id] != 0:
		ps.failf(n, "node %s already holds the entry on line %d", id, ps.nodes[id])
	default:
		ps.nodes[id] = n
		e.Node = id
		ps.plan.Entries = append(ps.plan.Entries, e)
	}
}

// parseCheck reads "<name> [json] [after=<s>[,<s>]] [tags=<t>[,<t>]]".
func parseCheck(v string) (types.PlanEntry, error) {
	e := types.PlanEntry{Kind: types.PlanEntryCheck}
	name, rest, _ := strings.Cut(strings.TrimSpace(v), " ")
	if name == "" {
		return e, errors.New("needs a check name")
	}
	e.Check = name
	if rest = strings.TrimSpace(rest); strings.HasPrefix(rest, "{") {
		dec := json.NewDecoder(strings.NewReader(rest))
		if err := dec.Decode(&e.Params); err != nil {
			return e, fmt.Errorf("params are not valid JSON: %w", err)
		}
		rest = rest[dec.InputOffset():]
	}
	for f := range strings.FieldsSeq(rest) {
		key, val, _ := strings.Cut(f, "=")
		list := ParseTags(val)
		switch {
		case key == "after" && e.After == nil && list != nil:
			e.After = list
		case key == "tags" && e.Tags == nil && list != nil:
			e.Tags = list
		default:
			return e, fmt.Errorf("unexpected %q; want one after=<scenario>[,...] or tags=<tag>[,...]", f)
		}
	}
	if e.After != nil && e.Tags != nil {
		return e, errors.New("after= and tags= on one check; a check with after= is selected by its scenarios")
	}
	return e, nil
}

// planKeys set a plan-level annotation.
var planKeys = map[string]func(ps *planParser, v string) error{
	"name": func(ps *planParser, v string) error {
		if !planName.MatchString(v) {
			return fmt.Errorf("%q: a plan name is letters, digits, '.', '_' and '-'", v)
		}
		ps.plan.Name = v
		return nil
	},
	"setup.run": func(ps *planParser, v string) error {
		return setRun(&ps.plan.Setup, v)
	},
	"setup.params": func(ps *planParser, v string) error {
		return ps.setParams(&ps.plan.Setup, v)
	},
	"teardown.run": func(ps *planParser, v string) error {
		return setRun(&ps.plan.Teardown, v)
	},
	"teardown.params": func(ps *planParser, v string) error {
		return ps.setParams(&ps.plan.Teardown, v)
	},
	"teardown.timeout": func(ps *planParser, v string) error {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return fmt.Errorf("%q is not a positive Go duration", v)
		}
		ps.plan.TeardownTimeout = d
		return nil
	},
	"on_failure": func(ps *planParser, v string) error {
		switch f := types.OnFailure(v); f {
		case types.OnFailureContinue, types.OnFailureStop:
			ps.plan.OnFailure = f
			return nil
		}
		return fmt.Errorf("%q: want continue or stop", v)
	},
}

func setRun(cfg **types.SetupConfig, v string) error {
	if v == "" {
		return errors.New("needs a hook name")
	}
	if *cfg == nil {
		*cfg = &types.SetupConfig{}
	}
	(*cfg).Run = v
	return nil
}

// setParams keeps inline JSON, or the body of the "json <name>" block v
// names, as the params.
func (ps *planParser) setParams(cfg **types.SetupConfig, v string) error {
	body, what := v, "params"
	if !strings.HasPrefix(v, "{") {
		what = "```json " + v + " block"
		var found []fencedBlock
		for _, b := range ps.blocks {
			if b.is("json") && len(b.info) > 1 && b.info[1] == v {
				found = append(found, b)
			}
		}
		switch len(found) {
		case 0:
			return fmt.Errorf("no ```json %s block in the plan file", v)
		case 1:
			body = found[0].body
		default:
			return fmt.Errorf("%d ```json %s blocks (lines %d and %d); name one", len(found), v, found[0].line, found[1].line)
		}
	}
	if !json.Valid([]byte(body)) {
		return fmt.Errorf("%s is not valid JSON", what)
	}
	if *cfg == nil {
		*cfg = &types.SetupConfig{}
	}
	(*cfg).Params = map[string]string{"_raw": body}
	return nil
}
