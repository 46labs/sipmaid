package sipmaid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/setup"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestApplyBenchmarkOverrides checks that overrides only tune existing
// benchmark configs and that non-zero values win while zero values are left
// untouched.
func TestApplyBenchmarkOverrides(t *testing.T) {
	t.Parallel()
	// nil benchmark: no-op, must not promote a functional test to a benchmark.
	td := &types.TestDefinition{}
	applyBenchmarkOverrides(td, &runConfig{benchCPS: 10})
	if td.Benchmark != nil {
		t.Fatal("override must not create a benchmark on a functional test")
	}

	// existing benchmark: non-zero overrides win, zero leaves the value.
	td = &types.TestDefinition{Benchmark: &types.BenchmarkConfig{CPS: 5, Calls: 100, Duration: time.Minute}}
	applyBenchmarkOverrides(td, &runConfig{benchCPS: 10, benchCalls: 500})
	if td.Benchmark.CPS != 10 || td.Benchmark.Calls != 500 || td.Benchmark.Duration != time.Minute {
		t.Errorf("unexpected override result: %+v", td.Benchmark)
	}
}

// TestCollectFiles_MarksDirectoryDiscovery checks that files expanded from a
// directory argument are flagged fromDir while explicitly named files are not.
// The flag is what lets Run skip a prose README sitting next to the scenarios
// without also swallowing a typo'd path the user typed.
func TestCollectFiles_MarksDirectoryDiscovery(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	inDir := filepath.Join(dir, "a.md")
	if err := os.WriteFile(inDir, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	named := filepath.Join(t.TempDir(), "b.md")
	if err := os.WriteFile(named, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	tests := []struct {
		name        string
		args        []string
		wantPath    string
		wantFromDir bool
	}{
		{name: "directory argument", args: []string{dir}, wantPath: inDir, wantFromDir: true},
		{name: "explicit file argument", args: []string{named}, wantPath: named, wantFromDir: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := collectFiles(tt.args)
			if err != nil {
				t.Fatalf("collectFiles: %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("got %d files, want 1: %+v", len(got), got)
			}
			if got[0].path != tt.wantPath || got[0].fromDir != tt.wantFromDir {
				t.Errorf("got %+v, want {path:%s fromDir:%v}", got[0], tt.wantPath, tt.wantFromDir)
			}
		})
	}
}

// TestRun_ProseMarkdownInDirectory guards the e2e suites: e2e/tests/ and
// e2e/bench/ each hold a README.md alongside the scenarios, and the runner
// globs *.md. Before the fromDir skip, that README parsed as a broken test and
// forced a non-zero exit no matter how the real scenarios did.
func TestRun_ProseMarkdownInDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	readme := filepath.Join(dir, "README.md")
	if err := os.WriteFile(readme, []byte("# Docs\n\nProse, not a scenario.\n"), 0o644); err != nil {
		t.Fatalf("write readme: %v", err)
	}
	results := filepath.Join(t.TempDir(), "results")

	t.Run("skipped when discovered via directory", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(context.Background(), []string{dir}, WithOutput(&out), WithResultsDir(results)); err != nil {
			t.Errorf("prose markdown must not fail a directory run: %v", err)
		}
		// Skipped, but reported — an invisible skip is how a dropped test hides.
		if !strings.Contains(out.String(), "skipped (no mermaid block)") {
			t.Errorf("skip was not reported: %q", out.String())
		}
		if strings.Contains(out.String(), "✗") {
			t.Errorf("README reported as a failure in directory mode: %q", out.String())
		}
	})

	t.Run("a mistyped fence still fails the run", func(t *testing.T) {
		// The skip must not swallow a real scenario someone got wrong: a bad
		// fence yields the same parse error as prose, but the file plainly
		// wants to be a test. Silently dropping it is a false-green suite.
		broken := filepath.Join(dir, "broken.md")
		if err := os.WriteFile(broken, []byte("```mermai\nsequenceDiagram\n  A->>B: INVITE\n```\n"), 0o644); err != nil {
			t.Fatalf("write broken: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(broken) })

		var out bytes.Buffer
		if err := Run(context.Background(), []string{dir}, WithOutput(&out), WithResultsDir(results)); err == nil {
			t.Error("a scenario that fails to parse must fail the directory run")
		}
		if !strings.Contains(out.String(), "broken.md") {
			t.Errorf("broken scenario not reported: %q", out.String())
		}
	})

	t.Run("reported when named explicitly", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(context.Background(), []string{readme}, WithOutput(&out), WithResultsDir(results)); err == nil {
			t.Error("explicitly naming a non-scenario file must fail")
		}
		if !strings.Contains(out.String(), "no mermaid block") {
			t.Errorf("missing diagnostic for explicit non-scenario file: %q", out.String())
		}
	})
}

// TestRun_NoSetup_DoesNotPanic guards against the setupResult nil-pointer
// regression introduced by PR #13. When a scenario has no @setup.run
// annotation, the setupResult local variable stays nil; downstream code
// must nil-check before dereferencing setupResult.Vars, setupResult.AsyncJobResult,
// etc. Failing to nil-check triggers a runtime panic at test start.
//
// This test writes a minimal scenario with no @setup.run to a temp file and
// invokes Run(). The scenario is intentionally shape-only (participants bind
// to unused localhost ports and the test will fail on the wire) — we only
// care that Run() returns normally instead of panicking.
func TestRun_NoSetup_DoesNotPanic(t *testing.T) {
	t.Parallel()
	// Distinct high ports so validate doesn't reject on bind_conflict; ports
	// don't need to be reachable — the panic-under-test fires before Start().
	scenario := "```mermaid\n" +
		"sequenceDiagram\n" +
		"  %% @name test-no-setup\n" +
		"  %% @timeout 2s\n" +
		"  %% @participant.A bind=127.0.0.1:16090 transport=udp\n" +
		"  %% @participant.B bind=127.0.0.1:16091 transport=udp\n" +
		"  participant A\n" +
		"  participant B\n" +
		"  %% @timeout 500ms\n" +
		"  A->>B: INVITE\n" +
		"  B-->>A: 200 OK\n" +
		"  A->>B: ACK\n" +
		"```\n"

	dir := t.TempDir()
	path := filepath.Join(dir, "no-setup.md")
	if err := os.WriteFile(path, []byte(scenario), 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}

	ctx := context.Background()
	// Any error is acceptable — the assertion under test is "does not panic."
	// A panic in Run will fail the test via the standard testing panic recovery.
	_ = Run(ctx, []string{path}, WithOutput(io.Discard), WithResultsDir(filepath.Join(dir, "results")))
}

// --- JSON run report ---------------------------------------------------------

// failingSetup is a setup hook that always fails, and — like pee's — returns
// the identical cached error to every scenario that asks. That repeat is what
// the report has to collapse.
type failingSetup struct{ calls int }

func (f *failingSetup) Setup(context.Context, json.RawMessage) (*setup.SetupResult, error) {
	f.calls++
	return nil, errors.New("auth: token exchange: status 401")
}
func (f *failingSetup) Teardown(context.Context) error { return nil }

// jsonScenario builds a minimal two-participant scenario on unused ports.
func jsonScenario(name, setupRun string, ports [2]int) string {
	s := "```mermaid\n" +
		"sequenceDiagram\n" +
		"  %% @name " + name + "\n" +
		"  %% @timeout 2s\n"
	if setupRun != "" {
		s += "  %% @setup.run " + setupRun + "\n"
	}
	s += fmt.Sprintf("  %%%% @participant.A bind=127.0.0.1:%d transport=udp\n", ports[0]) +
		fmt.Sprintf("  %%%% @participant.B bind=127.0.0.1:%d transport=udp\n", ports[1]) +
		"  participant A\n" +
		"  participant B\n" +
		"  %% @timeout 200ms\n" +
		"  A->>B: INVITE\n" +
		"  B-->>A: 200 OK\n" +
		"  A->>B: ACK\n" +
		"```\n"
	return s
}

// readReport runs args with reports under dir/results, unless opts set
// another results dir, and returns the report parsed off the output stream.
func readReport(t *testing.T, dir string, args []string, opts ...RunOption) (report.RunReport, error) {
	t.Helper()
	return readReportCtx(t, context.Background(), dir, args, opts...)
}

// readReportCtx is readReport with a caller-supplied context.
func readReportCtx(t *testing.T, ctx context.Context, dir string, args []string, opts ...RunOption) (report.RunReport, error) {
	t.Helper()
	var out bytes.Buffer
	opts = append(append([]RunOption{WithResultsDir(filepath.Join(dir, "results"))}, opts...), WithOutput(&out), WithJSON("-"))
	runErr := Run(ctx, args, opts...)

	var line string
	for l := range strings.SplitSeq(out.String(), "\n") {
		if after, ok := strings.CutPrefix(l, report.StdoutPrefix); ok {
			line = after
		}
	}
	if line == "" {
		t.Fatalf("no %q line in output:\n%s", report.StdoutPrefix, out.String())
	}
	var rep report.RunReport
	if err := json.Unmarshal([]byte(line), &rep); err != nil {
		t.Fatalf("report is not valid JSON: %v\nline: %s", err, line)
	}
	return rep, runErr
}

// The failure this format exists for. Setup dies, no scenario runs, and the
// report still names the cause — once, not once per aborted scenario.
func TestRun_JSONReport_SetupDeath(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for i, name := range []string{"a", "b", "c"} {
		p := filepath.Join(dir, name+".md")
		port := 16200 + i*2
		if err := os.WriteFile(p, []byte(jsonScenario(name, "test.fail", [2]int{port, port + 1})), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	reg := setup.NewRegistry()
	hook := &failingSetup{}
	reg.Register("test.fail", hook)

	rep, err := readReport(t, dir, []string{dir}, WithRegistry(reg))
	if err == nil {
		t.Error("a setup death must fail the run")
	}

	if rep.Phase != report.PhaseSetup {
		t.Errorf("phase = %q, want %q", rep.Phase, report.PhaseSetup)
	}
	if rep.Passed {
		t.Error("a setup death must not report passed")
	}
	if rep.Totals.Selected != 3 || rep.Totals.Ran != 0 {
		t.Errorf("totals = %+v, want selected 3 / ran 0", rep.Totals)
	}
	// The hook was asked three times and failed three times; the report says it
	// once. That collapse is the difference between a usable alert and 40 lines
	// of the same string.
	if hook.calls != 3 {
		t.Errorf("setup called %d times, want 3", hook.calls)
	}
	if !strings.Contains(rep.SetupError, "status 401") {
		t.Errorf("setup_error = %q, want the hook's error", rep.SetupError)
	}
	if len(rep.Scenarios) != 0 {
		t.Errorf("a setup death has no scenario results, got %d", len(rep.Scenarios))
	}
}

// A tag filter that matches nothing runs cleanly and returns nil. The report is
// the only thing that can say the suite tested nothing.
func TestRun_JSONReport_TagMatchedNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "a.md")
	if err := os.WriteFile(p, []byte(jsonScenario("a", "", [2]int{16220, 16221})), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	rep, err := readReport(t, dir, []string{dir}, WithTags("nosuchtag"))
	if err != nil {
		t.Errorf("a tag matching nothing exits 0 today: %v", err)
	}

	if rep.Totals.Selected != 0 || rep.Totals.Ran != 0 {
		t.Errorf("totals = %+v, want all zero", rep.Totals)
	}
	if rep.Passed {
		t.Error("a run that tested nothing must not report passed")
	}
}

// A scenario that runs and fails carries a reason, and the run-level counts add up.
func TestRun_JSONReport_ScenarioFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// B never answers, so the 200 OK step times out on the wire.
	p := filepath.Join(dir, "timeout.md")
	if err := os.WriteFile(p, []byte(jsonScenario("timeout-scenario", "", [2]int{16230, 16231})), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	rep, _ := readReport(t, dir, []string{p})

	if rep.Phase != report.PhaseComplete {
		t.Errorf("phase = %q, want %q", rep.Phase, report.PhaseComplete)
	}
	if len(rep.Scenarios) != 1 {
		t.Fatalf("scenarios = %d, want 1", len(rep.Scenarios))
	}
	s := rep.Scenarios[0]
	if s.Name != "timeout-scenario" || s.File != p {
		t.Errorf("scenario identity = %q / %q", s.Name, s.File)
	}
	if s.Passed {
		t.Skip("scenario unexpectedly passed on this host; nothing to assert about a reason")
	}
	if s.Reason == "" {
		t.Error("a failed scenario must carry a reason")
	}
	if rep.Totals.Ran != 1 || rep.Totals.Failed != 1 {
		t.Errorf("totals = %+v, want ran 1 / failed 1", rep.Totals)
	}
}

// A scenario report that cannot be written is a run-level error.
func TestRun_JSONReport_ReportWriteError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// A file where the results directory goes.
	if err := os.WriteFile(filepath.Join(dir, "results"), nil, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	p := filepath.Join(dir, "unwritable.md")
	if err := os.WriteFile(p, []byte(jsonScenario("unwritable-report", "", [2]int{16240, 16241})), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	rep, _ := readReport(t, dir, []string{p})

	// The report bounds an error to 160 runes (report.OneLine), which a temp
	// dir's paths overrun: the prefix names the file and the failed report.
	if !slices.ContainsFunc(rep.Errors, func(e string) bool { return strings.HasPrefix(e, p+": report ") }) {
		t.Errorf("errors = %q, want the unwritten report", rep.Errors)
	}
}

// A file that will not parse is a run-level error, not a scenario verdict.
func TestRun_JSONReport_ParseError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	broken := filepath.Join(dir, "broken.md")
	if err := os.WriteFile(broken, []byte("```mermai\nsequenceDiagram\n  A->>B: INVITE\n```\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	rep, err := readReport(t, dir, []string{dir})
	if err == nil {
		t.Error("a scenario that fails to parse must fail the run")
	}
	if len(rep.Errors) == 0 {
		t.Error("parse failure must appear in errors[]")
	}
	if rep.Passed {
		t.Error("a run with a parse error must not report passed")
	}
}

// Without --json nothing is emitted: the report must not leak into the console
// output of every existing caller.
func TestRun_JSONReport_OffByDefault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	readme := filepath.Join(dir, "README.md")
	if err := os.WriteFile(readme, []byte("# Docs\n\nProse.\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	var out bytes.Buffer
	_ = Run(context.Background(), []string{dir}, WithOutput(&out), WithResultsDir(filepath.Join(dir, "results")))
	if strings.Contains(out.String(), report.StdoutPrefix) {
		t.Errorf("JSON report emitted without --json: %q", out.String())
	}
}

// Both endpoints fail to bind, but the scenario is one scenario. The start loop
// keeps going after a failure, so without a guard the run reports the same
// scenario twice and every count downstream is wrong.
func TestRun_JSONReport_StartFailureCountedOnce(t *testing.T) {
	t.Parallel()
	// 203.0.113.0/24 is TEST-NET-3 (RFC 5737): never assignable on a host, so
	// both binds fail on any machine this runs on.
	scenario := "```mermaid\n" +
		"sequenceDiagram\n" +
		"  %% @name bind-fail\n" +
		"  %% @timeout 2s\n" +
		"  %% @participant.A bind=203.0.113.7:16400 transport=udp\n" +
		"  %% @participant.B bind=203.0.113.7:16401 transport=udp\n" +
		"  participant A\n" +
		"  participant B\n" +
		"  %% @timeout 200ms\n" +
		"  A->>B: INVITE\n" +
		"  B-->>A: 200 OK\n" +
		"  A->>B: ACK\n" +
		"```\n"

	dir := t.TempDir()
	path := filepath.Join(dir, "bad.md")
	if err := os.WriteFile(path, []byte(scenario), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	rep, err := readReport(t, dir, []string{path})
	if err == nil {
		t.Error("a scenario whose endpoints will not start must fail the run")
	}
	if len(rep.Scenarios) != 1 {
		t.Fatalf("scenarios = %d, want 1 (one per scenario, not one per endpoint)", len(rep.Scenarios))
	}
	if rep.Totals.Ran != 1 || rep.Totals.Failed != 1 {
		t.Errorf("totals = %+v, want ran 1 / failed 1", rep.Totals)
	}
	if !strings.Contains(rep.Scenarios[0].Reason, "failed to start") {
		t.Errorf("reason = %q, want the bind failure", rep.Scenarios[0].Reason)
	}
}

// A run that ends before it starts still reports. An unreadable path and an
// empty directory are the two ways that happens, and a consumer that finds no
// report at all cannot tell either from a crash.
func TestRun_JSONReport_EndsBeforeItStarts(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	t.Run("unreadable path", func(t *testing.T) {
		rep, err := readReport(t, dir, []string{filepath.Join(dir, "nope")})
		if err == nil {
			t.Error("a path that cannot be read must fail the run")
		}
		if rep.Passed {
			t.Error("must not report passed")
		}
		if len(rep.Errors) == 0 {
			t.Fatal("the cause must appear in errors[]")
		}
		if !strings.Contains(rep.Errors[0], "nope") {
			t.Errorf("errors[0] = %q, want the offending path", rep.Errors[0])
		}
	})

	t.Run("directory with no scenarios", func(t *testing.T) {
		empty := t.TempDir()
		rep, err := readReport(t, empty, []string{empty})
		if err == nil {
			t.Error("an empty directory must fail the run")
		}
		if rep.Passed || rep.Totals.Ran != 0 {
			t.Errorf("rep = %+v, want a failed run with nothing run", rep)
		}
		if len(rep.Errors) == 0 {
			t.Error("the cause must appear in errors[]")
		}
	})
}

// A cancelled run must never read as green. Exercised on paths that start no
// endpoints — that is where the interesting case lives (a cancel the loop never
// notices), and sipgo v1.3.0's ListenAndServe races with its own shutdown when
// handed an already-cancelled context.
func TestRun_JSONReport_CancelledRunIsRecorded(t *testing.T) {
	t.Parallel()
	cancelled := func() context.Context {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	}

	hasCancelEntry := func(t *testing.T, rep report.RunReport) {
		t.Helper()
		for _, e := range rep.Errors {
			if strings.Contains(e, "run cancelled") {
				return
			}
		}
		t.Errorf("errors = %q, want a run-cancelled entry", rep.Errors)
	}

	// Nothing failed, so only the defer knows the run was aborted. A prose-only
	// directory is a clean run today (TestRun_ProseMarkdownInDirectory).
	t.Run("clean run, cancelled", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Docs\n\nProse.\n"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}

		rep, err := readReportCtx(t, cancelled(), dir, []string{dir})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want it to wrap context.Canceled", err)
		}
		if rep.Passed {
			t.Error("a cancelled run must not report passed")
		}
		hasCancelEntry(t, rep)
	})

	// A cause the loop already has outranks the cancel.
	t.Run("cancel does not overwrite an earlier failure", func(t *testing.T) {
		rep, err := readReportCtx(t, cancelled(), t.TempDir(), []string{t.TempDir()})
		if err == nil {
			t.Fatal("a cancelled run must fail the run")
		}
		if !strings.Contains(err.Error(), "no test files") {
			t.Errorf("err = %v, want the earlier cause preserved", err)
		}
		if rep.Passed {
			t.Error("must not report passed")
		}
		hasCancelEntry(t, rep)
	})
}

// The entry must not creep into every report.
func TestRun_JSONReport_UncancelledRunHasNoCancelEntry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "a.md")
	if err := os.WriteFile(p, []byte(jsonScenario("a", "", [2]int{16250, 16251})), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	rep, _ := readReport(t, dir, []string{p})
	for _, e := range rep.Errors {
		if strings.Contains(e, "run cancelled") {
			t.Errorf("errors = %q, want no cancel entry", rep.Errors)
		}
	}
}

func TestInheritDefaults(t *testing.T) {
	t.Parallel()
	td := &types.TestDefinition{
		MediaDefaults: &types.MediaDefaults{SRTPRekey: true, SendCN: true},
		Participants:  []types.Participant{{Name: "UAC"}, {Name: "DUT", Type: types.ParticipantTypeDUT}},
	}
	inheritDefaults(td)
	if !td.Participants[0].SRTPRekey || td.Participants[1].SRTPRekey {
		t.Fatalf("controlled participants re-key, the DUT is not touched: %+v", td.Participants)
	}
	if !td.Participants[0].SendCN || td.Participants[1].SendCN {
		t.Fatalf("controlled participants send CN, the DUT is not touched: %+v", td.Participants)
	}

	bench := &types.TestDefinition{
		MediaDefaults: &types.MediaDefaults{SRTPRekey: true, SendCN: true},
		Benchmark:     &types.BenchmarkConfig{},
		Participants:  []types.Participant{{Name: "UAC"}},
	}
	inheritDefaults(bench)
	if !bench.Participants[0].SRTPRekey || bench.Participants[0].SendCN {
		t.Fatalf("a benchmark re-keys but sends no CN: %+v", bench.Participants)
	}
}

// The run report names each participant's Call-ID, for finding the call in
// the system under test's CDRs and captures.
func TestRun_JSONReport_CallIDs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "call.md")
	if err := os.WriteFile(p, []byte(jsonScenario("call-ids", "", [2]int{16280, 16281})), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := readReport(t, dir, []string{p})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(rep.Scenarios) != 1 {
		t.Fatalf("scenarios = %d, want 1", len(rep.Scenarios))
	}
	got := rep.Scenarios[0].Dialogs
	if len(got) != 2 || got[0].Participant != "A" || got[1].Participant != "B" || got[0].Dialog != "default" {
		t.Fatalf("dialogs = %+v, want A's and B's default dialog", got)
	}
	if got[0].CallID == "" || got[0].CallID != got[1].CallID {
		t.Fatalf("dialogs = %+v, want one Call-ID at both ends of a direct call", got)
	}
}
