package sipmaid

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/46labs/sipmaid/pkg/setup"
)

// varsScenario is a direct A to B call whose binds are {a} and {b}.
const varsScenario = "```mermaid\n" +
	"sequenceDiagram\n" +
	"  %% @name vars\n" +
	"  %% @timeout 2s\n" +
	"{setup}" +
	"  %% @participant.A bind={a} transport=udp\n" +
	"  %% @participant.B bind={b} transport=udp\n" +
	"  participant A\n" +
	"  participant B\n" +
	"  A->>B: INVITE\n" +
	"  B-->>A: 200 OK\n" +
	"  A->>B: ACK\n" +
	"  A->>B: BYE\n" +
	"  B-->>A: 200 OK\n" +
	"```\n"

// WithVars resolves participants with no setup hook, and wins over the
// hook's variables when there is one.
func TestRun_WithVars(t *testing.T) {
	used := map[string]bool{}
	a, b := freeUDPAddr(t, used), freeUDPAddr(t, used)
	for _, tc := range []struct {
		name     string
		setupRun string
		hookVars map[string]string
	}{
		{"no setup hook", "", nil},
		{"over the setup hook", "test.vars", map[string]string{"a": "127.0.0.1:1", "b": "127.0.0.1:2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			setupLine := ""
			if tc.setupRun != "" {
				setupLine = "  %% @setup.run " + tc.setupRun + "\n"
			}
			p := filepath.Join(dir, "vars.md")
			if err := os.WriteFile(p, []byte(strings.Replace(varsScenario, "{setup}", setupLine, 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			reg := setup.NewRegistry()
			reg.Register("test.vars", &testHook{ev: &events{}, name: "vars", vars: tc.hookVars})

			rep, err := readReport(t, dir, []string{p}, WithRegistry(reg), WithResultsDir(dir),
				WithVars(map[string]string{"a": a, "b": b}))
			if err != nil {
				t.Fatalf("run: %v\nscenarios: %+v", err, rep.Scenarios)
			}
			if len(rep.Scenarios) != 1 || !rep.Scenarios[0].Passed {
				t.Fatalf("scenarios = %+v, want one passed", rep.Scenarios)
			}
		})
	}
}

// WithVars reaches a benchmark's steps on both roles: the client's INVITE
// header and the server's 200 header carry {run}, each asserted on the
// other side against the literal value.
func TestRun_WithVarsBenchmark(t *testing.T) {
	used := map[string]bool{}
	a, b := freeUDPAddr(t, used), freeUDPAddr(t, used)
	scenario := "```mermaid\nsequenceDiagram\n  %% @name vars-bench\n  %% @timeout 5s\n" +
		"  %% @cps 5\n  %% @calls 2\n  %% @concurrency 1\n  %% @pass.threshold 100\n" +
		"  %% @from random +1NXXNXXXXXX\n  %% @to random +1NXXNXXXXXX\n" +
		"  %% @participant.UAC bind=" + a + " transport=udp\n" +
		"  %% @participant.UAS bind=" + b + " transport=udp\n" +
		"  participant UAC\n  participant UAS\n" +
		"  %% @header X-Run: {run}\n" +
		"  UAC->>UAS: INVITE\n" +
		"  %% @assert.header X-Run equals run-42\n" +
		"  %% @header X-Run: {run}\n" +
		"  UAS->>UAC: 200 OK\n" +
		"  %% @assert.header X-Run equals run-42\n" +
		"  UAC->>UAS: ACK\n  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n"
	dir := t.TempDir()
	p := filepath.Join(dir, "bench.md")
	if err := os.WriteFile(p, []byte(scenario), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := readReport(t, dir, []string{p}, WithResultsDir(dir), WithVars(map[string]string{"run": "run-42"}))
	if err != nil {
		t.Fatalf("run: %v\nreport: %+v", err, rep)
	}
}
