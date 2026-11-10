package sipmaid

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/setup"
	"github.com/46labs/sipmaid/pkg/variables"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// exampleProvision is tests/plans' setup hook: it hands the plan two free
// loopback binds and records its params and teardown.
type exampleProvision struct {
	uac, uas  string
	params    string
	teardowns int
}

func (h *exampleProvision) Setup(_ context.Context, params json.RawMessage) (*setup.SetupResult, error) {
	h.params = string(params)
	vars := variables.New()
	vars.Set("uac", h.uac)
	vars.Set("uas", h.uas)
	return &setup.SetupResult{Vars: vars}, nil
}

func (h *exampleProvision) Teardown(context.Context) error {
	h.teardowns++
	return nil
}

type exampleVerify struct{ uac string }

func (c *exampleVerify) Check(_ context.Context, _ json.RawMessage, vars *variables.Variables) error {
	c.uac = vars.Get("uac")
	return nil
}

// TestPlans runs tests/plans/example.md, which includes more.md, on loopback
// with its hooks registered, from the repo root.
func TestPlans(t *testing.T) {
	t.Parallel()
	hook := &exampleProvision{uac: freeUDPAddr(t), uas: freeUDPAddr(t)}
	check := &exampleVerify{}
	reg := setup.NewRegistry()
	reg.Register("example.provision", hook)
	reg.RegisterCheck("example.verify", check)

	out := t.TempDir()
	jsonPath := filepath.Join(out, "run.json")
	results := filepath.Join(out, "results")
	var console bytes.Buffer
	err := Run(context.Background(), []string{filepath.Join("tests", "plans", "example.md")},
		WithRegistry(reg), WithOutput(&console), WithJSON(jsonPath), WithResultsDir(results))
	require.NoError(t, err, console.String())

	assert.JSONEq(t, `{"trunk_groups": [{"name": "loopback", "transport": "udp"}]}`, hook.params)
	assert.Equal(t, 1, hook.teardowns)
	assert.Equal(t, hook.uac, check.uac)

	b, err := os.ReadFile(jsonPath)
	require.NoError(t, err)
	var rep report.RunReport
	require.NoError(t, json.Unmarshal(b, &rep))
	require.Len(t, rep.Plans, 1)
	p := rep.Plans[0]
	assert.True(t, p.Passed)
	assert.Equal(t, "complete", p.Phase)
	got := make([]string, 0, len(p.Entries))
	for _, e := range p.Entries {
		assert.Equal(t, report.StatusPassed, e.Status, e.Ref)
		got = append(got, strings.Join([]string{e.Node, e.Include, e.SourceNode, e.Ref}, "|"))
	}
	assert.Equal(t, []string{
		"call|||scenarios/plan-call.md",
		"verified|||example.verify",
		"ringing|||scenarios/plan-call-ringing.md",
		"more|more.md|again|scenarios/plan-call-again.md",
	}, got)
	assert.Equal(t, report.CheckTotals{Ran: 1, Passed: 1}, rep.Totals.Checks)

	md, err := os.ReadFile(filepath.Join(results, "plans", "example.md"))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(md), report.PlanReportMarker+"# Plan example\n"))
	assert.Contains(t, string(md), "  class setup,call,verified,ringing,more,teardown sipmaid_pass\n")
}
