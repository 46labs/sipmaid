package sipmaid

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestApplyBenchmarkOverrides checks that overrides only tune existing
// benchmark configs and that non-zero values win while zero values are left
// untouched.
func TestApplyBenchmarkOverrides(t *testing.T) {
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
	if err := os.WriteFile(path, []byte(scenario), 0644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}

	// A results dir must exist or be creatable in cwd (Run() writes there).
	// Use a temp cwd so we don't pollute the repo.
	origCwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(origCwd) })
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}

	ctx := context.Background()
	// Any error is acceptable — the assertion under test is "does not panic."
	// A panic in Run will fail the test via the standard testing panic recovery.
	_ = Run(ctx, []string{path}, WithOutput(io.Discard))
}
