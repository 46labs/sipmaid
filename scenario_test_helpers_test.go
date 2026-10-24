package sipmaid

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/report"
)

// runScenario writes scenario to a temp dir, runs it with opts and returns
// its one report.
func runScenario(t *testing.T, scenario string, opts ...RunOption) report.ScenarioReport {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "scenario.md")
	require.NoError(t, os.WriteFile(p, []byte(scenario), 0o644))
	rep, _ := readReport(t, dir, []string{p}, opts...)
	require.Len(t, rep.Scenarios, 1)
	return rep.Scenarios[0]
}

// audioFile is the absolute path of a file under audio/: runScenario runs
// from a temp dir.
func audioFile(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("audio", name))
	require.NoError(t, err)
	return p
}
