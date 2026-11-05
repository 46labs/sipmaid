package runner

import (
	"fmt"
	"github.com/46labs/sipmaid/pkg/report"
	"slices"
	"strconv"
	"strings"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
)

// evaluateEvery checks each @assert.every rule against every message a
// controlled participant received that its filter matches.
func (r *Runner) evaluateEvery() []report.AssertionResult {
	names := make([]string, 0, len(r.endpoints))
	for name := range r.endpoints {
		names = append(names, name)
	}
	slices.Sort(names)
	var out []report.AssertionResult
	for _, every := range r.td.Every {
		if r.otherRole(every.At) {
			continue // judged where that participant runs
		}
		res := assertpkg.Result{Rule: every.Rule, Passed: true}
		matched := 0
	check:
		for _, name := range names {
			if every.At != "" && every.At != name {
				continue
			}
			for i, m := range r.endpoints[name].MessageLog() {
				if m.Direction != "inbound" || !matchesEvery(every.Filter, m) {
					continue
				}
				matched++
				if ar := r.evaluateOnMessage(every.Rule, m); !ar.Passed {
					res = ar
					res.Error = fmt.Sprintf("%s message %d (%s): %s", name, i+1, describeMessage(m), ar.Error)
					break check
				}
			}
		}
		if res.Passed {
			res.Actual = fmt.Sprintf("%d message(s)", matched)
			if matched == 0 {
				res.Passed, res.Error = false, "no received message matched "+strings.Join(every.Filter, ",")
			}
		}
		out = append(out, report.AssertionResult{StepIndex: -1, Result: res})
	}
	return out
}

func (r *Runner) evaluateOnMessage(rule types.AssertRule, m endpoint.LoggedMessage) assertpkg.Result {
	if m.Headers == nil {
		return assertpkg.Result{Rule: rule, Error: "no headers logged: the endpoint needs LogHeaders(true) before Start"}
	}
	if r.vars != nil {
		rule.Value = r.vars.Resolve(rule.Value)
	}
	headers := m.Headers
	if rule.Domain == types.AssertRURI {
		if m.Method == "" {
			return assertpkg.Result{Rule: rule, Error: "a response has no Request-URI"}
		}
		headers = map[string]string{"Request-URI": m.RequestURI}
	}
	value, err := assertpkg.ResolveMessageRefs(rule.Value, m.Headers)
	if err != nil {
		return assertpkg.Result{Rule: rule, Error: err.Error()}
	}
	rule.Value = value
	return assertpkg.EvaluateHeader(rule, headers)
}

// matchesEvery reports a message a filter term matches: a method, a status
// code, a class (2xx), requests or responses.
func matchesEvery(filter []string, m endpoint.LoggedMessage) bool {
	for _, term := range filter {
		switch t := strings.ToLower(term); {
		case t == "requests" && m.Method != "",
			t == "responses" && m.Status != 0,
			m.Method != "" && strings.EqualFold(term, m.Method),
			m.Status != 0 && t == strconv.Itoa(m.Status),
			m.Status != 0 && len(t) == 3 && t[1:] == "xx" && t[0] == byte('0'+m.Status/100):
			return true
		}
	}
	return false
}

func describeMessage(m endpoint.LoggedMessage) string {
	if m.Method != "" {
		return m.Method
	}
	return strconv.Itoa(m.Status)
}
