package sipmaid

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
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

// TestCollectFiles_MarksDirectoryDiscovery checks that files expanded from a
// directory argument are flagged fromDir while explicitly named files are not.
// The flag is what lets Run skip a prose README sitting next to the scenarios
// without also swallowing a typo'd path the user typed.
func TestCollectFiles_MarksDirectoryDiscovery(t *testing.T) {
	dir := t.TempDir()
	inDir := filepath.Join(dir, "a.md")
	if err := os.WriteFile(inDir, []byte("x"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	named := filepath.Join(t.TempDir(), "b.md")
	if err := os.WriteFile(named, []byte("x"), 0644); err != nil {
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
	dir := t.TempDir()
	readme := filepath.Join(dir, "README.md")
	if err := os.WriteFile(readme, []byte("# Docs\n\nProse, not a scenario.\n"), 0644); err != nil {
		t.Fatalf("write readme: %v", err)
	}

	origCwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(origCwd) })
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}

	t.Run("skipped when discovered via directory", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(context.Background(), []string{dir}, WithOutput(&out)); err != nil {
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
		if err := os.WriteFile(broken, []byte("```mermai\nsequenceDiagram\n  A->>B: INVITE\n```\n"), 0644); err != nil {
			t.Fatalf("write broken: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(broken) })

		var out bytes.Buffer
		if err := Run(context.Background(), []string{dir}, WithOutput(&out)); err == nil {
			t.Error("a scenario that fails to parse must fail the directory run")
		}
		if !strings.Contains(out.String(), "broken.md") {
			t.Errorf("broken scenario not reported: %q", out.String())
		}
	})

	t.Run("reported when named explicitly", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(context.Background(), []string{readme}, WithOutput(&out)); err == nil {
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
