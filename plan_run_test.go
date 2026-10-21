package sipmaid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/setup"
	"github.com/46labs/sipmaid/pkg/variables"
)

// events is the order hooks and checks were called in, across goroutines.
type events struct {
	mu   sync.Mutex
	list []string
}

func (e *events) add(format string, args ...any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = append(e.list, fmt.Sprintf(format, args...))
}

func (e *events) all() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.list...)
}

// testHook records its calls. Its teardown reports whether its context was
// already done, then waits on block when set, ignoring the context.
type testHook struct {
	ev       *events
	name     string
	vars     map[string]string
	setupErr error
	async    func() chan error
	tdErr    error
	block    chan struct{}
}

func (h *testHook) Setup(_ context.Context, params json.RawMessage) (*setup.SetupResult, error) {
	h.ev.add("%s setup %s", h.name, params)
	if h.setupErr != nil {
		return nil, h.setupErr
	}
	vars := variables.New()
	for k, v := range h.vars {
		vars.Set(k, v)
	}
	res := &setup.SetupResult{Vars: vars}
	if h.async != nil {
		res.AsyncJobResult = h.async()
	}
	return res, nil
}

func (h *testHook) Teardown(ctx context.Context) error {
	h.ev.add("%s teardown ctx=%v", h.name, ctx.Err())
	if h.block != nil {
		<-h.block
	}
	return h.tdErr
}

// testCheck records its calls and returns fn's verdict.
type testCheck struct {
	ev   *events
	name string
	fn   func(ctx context.Context, vars *variables.Variables) error
}

func (c *testCheck) Check(ctx context.Context, params json.RawMessage, vars *variables.Variables) error {
	c.ev.add("%s %s", c.name, params)
	if c.fn != nil {
		return c.fn(ctx, vars)
	}
	return nil
}

// loopScenario is a two-party call between binds a and b; fail adds an
// assertion the INVITE cannot meet.
func loopScenario(name, tags, a, b string, fail bool, extra ...string) string {
	s := "```mermaid\nsequenceDiagram\n  %% @name " + name + "\n  %% @tags " + tags + "\n  %% @timeout 3s\n" +
		annotations(extra) +
		"  %% @participant.A bind=" + a + " transport=udp\n" +
		"  %% @participant.B bind=" + b + " transport=udp\n" +
		"  participant A\n  participant B\n  %% @timeout 1s\n  A->>B: INVITE\n"
	if fail {
		s += "  %% @assert.header X-Never present\n"
	}
	return s + "  B-->>A: 200 OK\n  A->>B: ACK\n  A->>B: BYE\n  B-->>A: 200 OK\n```\n"
}

// annotations indents scenario annotation lines.
func annotations(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString("  " + l + "\n")
	}
	return b.String()
}

// flow is a plan whose flowchart holds lines.
func flow(lines ...string) string {
	return "```mermaid\nflowchart LR\n" + strings.Join(lines, "\n") + "\n```\n"
}

// runIn writes files to a temp dir, runs args there and returns the report
// and the console output.
func runIn(t *testing.T, ctx context.Context, files map[string]string, args []string, opts ...RunOption) (report.RunReport, string, error) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	origCwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(origCwd) })
	require.NoError(t, os.Chdir(dir))

	var out bytes.Buffer
	opts = append(opts, WithOutput(&out), WithJSON("-"))
	runErr := Run(ctx, args, opts...)
	var line string
	for l := range strings.SplitSeq(out.String(), "\n") {
		if after, ok := strings.CutPrefix(l, report.StdoutPrefix); ok {
			line = after
		}
	}
	var rep report.RunReport
	require.NoError(t, json.Unmarshal([]byte(line), &rep), out.String())
	return rep, out.String(), runErr
}

// planRig is a registry with a plan hook "plan" providing binds a and b, and
// a check "verify".
type planRig struct {
	ev    *events
	reg   *setup.Registry
	hook  *testHook
	check *testCheck
	a, b  string
	used  map[string]bool
}

func newPlanRig(t *testing.T) *planRig {
	r := &planRig{ev: &events{}, reg: setup.NewRegistry(), used: map[string]bool{}}
	r.a, r.b = freeUDPAddr(t, r.used), freeUDPAddr(t, r.used)
	r.hook = &testHook{ev: r.ev, name: "plan", vars: map[string]string{"a": r.a, "b": r.b}}
	r.check = &testCheck{ev: r.ev, name: "verify"}
	r.reg.Register("plan", r.hook)
	r.reg.RegisterCheck("verify", r.check)
	return r
}

func scenarioNames(rep report.RunReport) []string {
	names := make([]string, 0, len(rep.Scenarios))
	for _, s := range rep.Scenarios {
		names = append(names, fmt.Sprintf("%s:%v", s.Name, s.Passed))
	}
	return names
}

// TestRunPlanSetupOnce: one setup and one teardown around every entry, in
// order; a named params block reaches the hook as its body; a check after a
// failed scenario is skipped.
func TestRunPlanSetupOnce(t *testing.T) {
	r := newPlanRig(t)
	rep, out, err := runIn(t, context.Background(), map[string]string{
		"plan.md": flow(
			`%% @setup.run plan`, `%% @setup.params trunks`,
			`s1["ok"]`, `%% @run ok1.md`,
			`c1{{"after ok1"}}`, `%% @check verify {"n": 1} after=ok1`,
			`s2["bad"]`, `%% @run bad.md`,
			`c2{{"after bad"}}`, `%% @check verify {"n": 2} after=bad`,
			`s3["ok"]`, `%% @run ok2.md`,
			`c3{{"plain"}}`, `%% @check verify`,
		) + "```json trunks\n{\"trunk\": \"teams\"}\n```\n",
		"ok1.md": loopScenario("ok1", "smoke", "{a}", "{b}", false),
		"bad.md": loopScenario("bad", "smoke", "{a}", "{b}", true),
		"ok2.md": loopScenario("ok2", "smoke", "{a}", "{b}", false, "%% @nmae typo"),
	}, []string{"plan.md"}, WithRegistry(r.reg))
	require.Error(t, err, out)
	assert.Equal(t, []string{
		`plan setup {"trunk": "teams"}`,
		`verify {"n": 1}`,
		`verify {}`,
		`plan teardown ctx=<nil>`,
	}, r.ev.all())
	assert.Equal(t, []string{"ok1:true", "bad:false", "ok2:true"}, scenarioNames(rep))
	assert.Equal(t, 3, rep.Totals.Selected)
	assert.Contains(t, out, "— check verify (c2): skipped (after=bad: the scenario failed)")
	assert.Contains(t, out, "warning: ok2.md: unknown annotation @nmae; ignored")
}

// TestRunPlanVariables: plan variables reach participants with no scenario
// hook, a scenario hook's variables win for its own entry and leak into no
// later one, and a check's copy is its own.
func TestRunPlanVariables(t *testing.T) {
	r := newPlanRig(t)
	good := freeUDPAddr(t, r.used)
	r.hook.vars["b"] = "127.0.0.1:1" // unbindable: only the scenario hook's b works
	r.hook.vars["c"] = good
	r.reg.Register("scen", &testHook{ev: r.ev, name: "scen", vars: map[string]string{"b": good}})
	r.check.fn = func(_ context.Context, vars *variables.Variables) error {
		if got := vars.Get("b"); got != "127.0.0.1:1" {
			return fmt.Errorf("b = %q, want the plan's", got)
		}
		vars.Set("b", "mutated")
		return nil
	}
	rep, out, err := runIn(t, context.Background(), map[string]string{
		"plan.md": flow(
			`%% @setup.run plan`,
			`s1["hooked"]`, `%% @run hooked.md`,
			`c1{{"vars"}}`, `%% @check verify`,
			`s2["plain"]`, `%% @run plain.md`,
			`c2{{"vars again"}}`, `%% @check verify {"again": true}`,
		),
		"hooked.md": loopScenario("hooked", "x", "{a}", "{b}", false, "%% @setup.run scen"),
		"plain.md":  loopScenario("plain", "x", "{a}", "{c}", false),
	}, []string{"plan.md"}, WithRegistry(r.reg))
	require.NoError(t, err, out)
	assert.Equal(t, []string{"hooked:true", "plain:true"}, scenarioNames(rep))
	assert.Contains(t, r.ev.all(), `verify {"again": true}`)
	assert.NotContains(t, out, "✗ check")
}

func TestEntryVars(t *testing.T) {
	plan := variables.New()
	plan.Set("a", "plan")
	plan.Set("b", "plan")
	scen := variables.New()
	scen.Set("b", "scenario")

	got := entryVars(plan, scen)
	assert.Equal(t, map[string]string{"a": "plan", "b": "scenario"}, got.All())
	got.Set("a", "changed")
	assert.Equal(t, "plan", plan.Get("a"), "the plan's set is never mutated")
	assert.Equal(t, map[string]string{"a": "plan", "b": "plan"}, entryVars(plan, nil).All())
	assert.Same(t, scen, entryVars(nil, scen), "outside a plan the scenario's own")
	assert.Nil(t, entryVars(nil, nil))
}

// TestRunPlanStop: after a failed entry, on_failure stop skips the rest and
// teardown still runs.
func TestRunPlanStop(t *testing.T) {
	r := newPlanRig(t)
	rep, out, err := runIn(t, context.Background(), map[string]string{
		"plan.md": flow(
			`%% @setup.run plan`, `%% @on_failure stop`,
			`s1["bad"]`, `%% @run bad.md`,
			`c1{{"c"}}`, `%% @check verify`,
			`s2["ok"]`, `%% @run ok.md`,
		),
		"bad.md": loopScenario("bad", "x", "{a}", "{b}", true),
		"ok.md":  loopScenario("ok", "x", "{a}", "{b}", false),
	}, []string{"plan.md"}, WithRegistry(r.reg))
	require.Error(t, err)
	assert.Equal(t, []string{"plan setup {}", "plan teardown ctx=<nil>"}, r.ev.all())
	assert.Equal(t, []string{"bad:false"}, scenarioNames(rep))
	assert.Equal(t, 2, rep.Totals.Selected, "the stopped scenario was meant to run")
	assert.Contains(t, out, "— ok.md: skipped (on_failure stop: an earlier entry failed)")
}

// TestRunPlanSetupFailure: no entry runs, nothing is torn down, and a run
// whose only plan died in setup reports the setup phase.
func TestRunPlanSetupFailure(t *testing.T) {
	r := newPlanRig(t)
	r.hook.setupErr = errors.New("auth: 401")
	rep, _, err := runIn(t, context.Background(), map[string]string{
		"plan.md": flow(`%% @setup.run plan`, `s1["ok"]`, `%% @run ok.md`),
		"ok.md":   loopScenario("ok", "x", "{a}", "{b}", false),
	}, []string{"plan.md"}, WithRegistry(r.reg))
	require.Error(t, err)
	assert.Equal(t, []string{"plan setup {}"}, r.ev.all())
	assert.Empty(t, rep.Scenarios)
	assert.Equal(t, report.PhaseSetup, rep.Phase)
	assert.Contains(t, rep.SetupError, "auth: 401")
}

// TestRunPlanPreflightFailure: an unregistered check calls no hook.
func TestRunPlanPreflightFailure(t *testing.T) {
	r := newPlanRig(t)
	_, out, err := runIn(t, context.Background(), map[string]string{
		"plan.md": flow(`%% @setup.run plan`, `s1["ok"]`, `%% @run ok.md`, `c{{"c"}}`, `%% @check missing`),
		"ok.md":   loopScenario("ok", "x", "{a}", "{b}", false),
	}, []string{"plan.md"}, WithRegistry(r.reg))
	require.Error(t, err)
	assert.Empty(t, r.ev.all())
	assert.Contains(t, out, "preflight: @check missing: check not registered")
}

// TestRunPlanTeardownTimeout: a teardown that ignores its context is
// abandoned at the bound, and the run starts nothing more.
func TestRunPlanTeardownTimeout(t *testing.T) {
	r := newPlanRig(t)
	r.hook.block = make(chan struct{})
	t.Cleanup(func() { close(r.hook.block) })
	_, out, err := runIn(t, context.Background(), map[string]string{
		"plan.md":  flow(`%% @setup.run plan`, `%% @teardown.timeout 100ms`, `c{{"c"}}`, `%% @check verify`),
		"later.md": flow(`%% @name later`, `%% @setup.run plan`, `c{{"c"}}`, `%% @check verify`),
		"solo.md":  loopScenario("solo", "x", r.a, r.b, false),
	}, []string{"plan.md", "later.md", "solo.md"}, WithRegistry(r.reg))
	require.Error(t, err)
	assert.Equal(t, []string{"plan setup {}", "verify {}", "plan teardown ctx=<nil>"}, r.ev.all())
	assert.Contains(t, out, "teardown: teardown timed out after 100ms")
	assert.Contains(t, out, "— later.md: skipped (previous plan teardown still running)")
	assert.Contains(t, out, "— solo.md: skipped (previous plan teardown still running)")
}

// TestRunPlanCancelled: a cancel skips the remaining entries, stops waiting
// on the plan's async job, and teardown still runs on a live context.
func TestRunPlanCancelled(t *testing.T) {
	r := newPlanRig(t)
	r.hook.async = func() chan error { return make(chan error) } // never sends
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.check.fn = func(context.Context, *variables.Variables) error { cancel(); return nil }
	_, out, err := runIn(t, ctx, map[string]string{
		"plan.md": flow(`%% @setup.run plan`, `c{{"c"}}`, `%% @check verify`, `s["ok"]`, `%% @run ok.md`),
		"ok.md":   loopScenario("ok", "x", "{a}", "{b}", false),
	}, []string{"plan.md"}, WithRegistry(r.reg))
	require.Error(t, err)
	assert.Equal(t, []string{"plan setup {}", "verify {}", "plan teardown ctx=<nil>"}, r.ev.all())
	assert.Contains(t, out, "— ok.md: skipped (run cancelled)")
	assert.Contains(t, out, "async setup job: async job: cancelled")
}

// TestRunPlanAsyncError: a failed async job fails the plan; teardown follows.
func TestRunPlanAsyncError(t *testing.T) {
	r := newPlanRig(t)
	r.hook.async = func() chan error {
		ch := make(chan error, 1)
		ch <- errors.New("cdr export failed")
		return ch
	}
	_, out, err := runIn(t, context.Background(), map[string]string{
		"plan.md": flow(`%% @setup.run plan`, `c{{"c"}}`, `%% @check verify`),
	}, []string{"plan.md"}, WithRegistry(r.reg))
	require.Error(t, err)
	assert.Equal(t, []string{"plan setup {}", "verify {}", "plan teardown ctx=<nil>"}, r.ev.all())
	assert.Contains(t, out, "async setup job: cdr export failed")
}

// TestRunScenarioAsyncCancelled: a scenario waiting on an async job that never
// sends returns when the run is cancelled, and is torn down.
func TestRunScenarioAsyncCancelled(t *testing.T) {
	r := newPlanRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hook := &testHook{ev: r.ev, name: "scen", async: func() chan error {
		cancel()
		return make(chan error) // never sends
	}}
	r.reg.Register("scen", hook)
	_, _, err := runIn(t, ctx, map[string]string{
		"solo.md": loopScenario("solo", "x", r.a, r.b, false, "%% @setup.run scen"),
	}, []string{"solo.md"}, WithRegistry(r.reg))
	require.Error(t, err)
	assert.Equal(t, []string{"scen setup {}", "scen teardown ctx=context canceled"}, r.ev.all())
}

// TestRunPlanDirectorySkipsPlans: a directory runs its scenarios, not its plans.
func TestRunPlanDirectorySkipsPlans(t *testing.T) {
	r := newPlanRig(t)
	rep, out, err := runIn(t, context.Background(), map[string]string{
		"plan.md": flow(`%% @setup.run plan`, `s["ok"]`, `%% @run ok.md`),
		"ok.md":   loopScenario("ok", "x", r.a, r.b, false),
	}, []string{"."}, WithRegistry(r.reg))
	require.NoError(t, err, out)
	assert.Contains(t, out, "plan.md: skipped (plan; name it to run)")
	assert.Empty(t, r.ev.all())
	assert.Equal(t, []string{"ok:true"}, scenarioNames(rep))
}

// TestRunPlanTags: the filter selects scenarios by their tags and checks by
// tags= or their after= scenarios.
func TestRunPlanTags(t *testing.T) {
	r := newPlanRig(t)
	rep, out, err := runIn(t, context.Background(), map[string]string{
		"plan.md": flow(
			`%% @setup.run plan`,
			`s1["smoke"]`, `%% @run smoke.md`,
			`s2["other"]`, `%% @run other.md`,
			`c1{{"after other"}}`, `%% @check verify {"c": 1} after=other`,
			`c2{{"tagged other"}}`, `%% @check verify {"c": 2} tags=other`,
			`c3{{"tagged smoke"}}`, `%% @check verify {"c": 3} tags=smoke`,
			`c4{{"untagged"}}`, `%% @check verify {"c": 4}`,
		),
		"smoke.md": loopScenario("smoke", "smoke", "{a}", "{b}", false),
		"other.md": loopScenario("other", "other", "{a}", "{b}", false),
	}, []string{"plan.md"}, WithRegistry(r.reg), WithTags("smoke"))
	require.NoError(t, err, out)
	assert.Equal(t, []string{"plan setup {}", `verify {"c": 3}`, "plan teardown ctx=<nil>"}, r.ev.all())
	assert.Equal(t, []string{"smoke:true"}, scenarioNames(rep))
	assert.Equal(t, 1, rep.Totals.Selected)
}

// TestRunPlanInclude: an included plan's entries run on the top-level plan's
// one provision, under its on_failure.
func TestRunPlanInclude(t *testing.T) {
	r := newPlanRig(t)
	rep, out, err := runIn(t, context.Background(), map[string]string{
		"plan.md": flow(
			`%% @setup.run plan`, `%% @on_failure stop`,
			`i[["child"]]`, `%% @include child.md`,
			`s["after"]`, `%% @run ok2.md`,
		),
		"child.md": flow(
			`%% @setup.run plan`, `%% @on_failure continue`,
			`s1["ok"]`, `%% @run ok1.md`,
			`s2["bad"]`, `%% @run bad.md`,
		),
		"ok1.md": loopScenario("ok1", "x", "{a}", "{b}", false),
		"bad.md": loopScenario("bad", "x", "{a}", "{b}", true),
		"ok2.md": loopScenario("ok2", "x", "{a}", "{b}", false),
	}, []string{"plan.md"}, WithRegistry(r.reg))
	require.Error(t, err)
	assert.Equal(t, []string{"plan setup {}", "plan teardown ctx=<nil>"}, r.ev.all())
	assert.Equal(t, []string{"ok1:true", "bad:false"}, scenarioNames(rep))
	assert.Contains(t, out, "— ok2.md: skipped (on_failure stop")
}

// benchScenario is a one-call loopback benchmark between binds a and b.
func benchScenario(name, a, b string, extra ...string) string {
	s := "```mermaid\nsequenceDiagram\n  %% @name " + name + "\n  %% @timeout 5s\n" +
		"  %% @cps 5\n  %% @calls 1\n  %% @concurrency 1\n  %% @pass.threshold 100\n" +
		"  %% @from random +1NXXNXXXXXX\n  %% @to random +1NXXNXXXXXX\n" +
		annotations(extra)
	return s + "  %% @participant.UAC bind=" + a + " transport=udp\n" +
		"  %% @participant.UAS bind=" + b + " transport=udp\n" +
		"  participant UAC\n  participant UAS\n" +
		"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n"
}

// TestRunBenchmarkCleanup: a benchmark tears setup down on every exit, and its
// async and teardown errors fail it.
func TestRunBenchmarkCleanup(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hook  func(*testHook)
		extra []string
		taken bool // another socket holds the UAS bind, so start fails
		want  string
	}{
		{name: "passes", want: ""},
		{name: "start failure", taken: true, want: "start UAS"},
		{name: "generator failure", extra: []string{"%% @from file missing.csv", "%% @to random +1NXXNXXXXXX"}, want: "number generator"},
		{name: "async error", hook: func(h *testHook) {
			h.async = func() chan error {
				ch := make(chan error, 1)
				ch <- errors.New("async boom")
				return ch
			}
		}, want: "async setup job failed: async boom"},
		{name: "teardown error", hook: func(h *testHook) { h.tdErr = errors.New("restore failed") }, want: "teardown: restore failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newPlanRig(t)
			hook := &testHook{ev: r.ev, name: "scen"}
			if tc.hook != nil {
				tc.hook(hook)
			}
			r.reg.Register("scen", hook)
			if tc.taken {
				conn, err := net.ListenPacket("udp", r.b)
				require.NoError(t, err)
				t.Cleanup(func() { _ = conn.Close() })
			}
			extra := append([]string{"%% @setup.run scen"}, tc.extra...)
			rep, out, err := runIn(t, context.Background(), map[string]string{
				"bench.md": benchScenario("bench", r.a, r.b, extra...),
			}, []string{"bench.md"}, WithRegistry(r.reg))
			assert.Equal(t, []string{"scen setup {}", "scen teardown ctx=<nil>"}, r.ev.all())
			if tc.want == "" {
				require.NoError(t, err, out)
				return
			}
			require.Error(t, err, out)
			all, _ := json.Marshal(rep)
			assert.Contains(t, string(all), tc.want)
		})
	}
}

// TestRunPlanBenchmarkEntry: a benchmark entry runs on the plan's variables.
func TestRunPlanBenchmarkEntry(t *testing.T) {
	r := newPlanRig(t)
	rep, out, err := runIn(t, context.Background(), map[string]string{
		"plan.md":  flow(`%% @setup.run plan`, `b["bench"]`, `%% @run bench.md`),
		"bench.md": benchScenario("bench", "{a}", "{b}"),
	}, []string{"plan.md"}, WithRegistry(r.reg))
	require.NoError(t, err, out)
	assert.Equal(t, []string{"bench:true"}, scenarioNames(rep))
}

// TestRunPlanNotProvisionedAfterCancel: a plan after a cancel calls no hook.
func TestRunPlanNotProvisionedAfterCancel(t *testing.T) {
	r := newPlanRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.check.fn = func(context.Context, *variables.Variables) error { cancel(); return nil }
	r.reg.Register("second", &testHook{ev: r.ev, name: "second"})
	rep, _, err := runIn(t, ctx, map[string]string{
		"one.md": flow(`%% @setup.run plan`, `c{{"c"}}`, `%% @check verify`),
		"two.md": flow(`%% @setup.run second`, `c{{"c"}}`, `%% @check verify`),
	}, []string{"one.md", "two.md"}, WithRegistry(r.reg))
	require.Error(t, err)
	assert.Equal(t, []string{"plan setup {}", "verify {}", "plan teardown ctx=<nil>"}, r.ev.all())
	assert.False(t, rep.Passed)
}

// TestRunPlanFailureFailsReport: a passing scenario beside a failed plan does
// not make the report green.
func TestRunPlanFailureFailsReport(t *testing.T) {
	r := newPlanRig(t)
	r.check.fn = func(context.Context, *variables.Variables) error { return errors.New("no CDR") }
	rep, _, err := runIn(t, context.Background(), map[string]string{
		"solo.md": loopScenario("solo", "x", r.a, r.b, false),
		"plan.md": flow(`%% @setup.run plan`, `c{{"c"}}`, `%% @check verify`),
	}, []string{"solo.md", "plan.md"}, WithRegistry(r.reg))
	require.Error(t, err)
	assert.False(t, rep.Passed)
	assert.Contains(t, rep.Errors, "plan.md: plan failed in complete")
}
