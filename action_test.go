package sipmaid

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/setup"
	"github.com/46labs/sipmaid/pkg/variables"
)

// phaseAction sets the variable "phase" from its params, or fails with err.
type phaseAction struct {
	calls []string
	err   error
}

func (a *phaseAction) Act(_ context.Context, params json.RawMessage, vars *variables.Variables) error {
	a.calls = append(a.calls, string(params))
	if a.err != nil {
		return a.err
	}
	var p struct{ Phase string }
	if err := json.Unmarshal(params, &p); err != nil {
		return err
	}
	if p.Phase != "" {
		vars.Set("phase", p.Phase)
	}
	return nil
}

// countingSetup counts its Setup calls.
type countingSetup struct{ setups int }

func (s *countingSetup) Setup(context.Context, json.RawMessage) (*setup.SetupResult, error) {
	s.setups++
	return &setup.SetupResult{Vars: variables.New()}, nil
}
func (s *countingSetup) Teardown(context.Context) error { return nil }

// actionScenario runs flip before the BYE, which carries the variable it set.
func actionScenario(t *testing.T, setupLine string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "action.md")
	scenario := "```mermaid\nsequenceDiagram\n" +
		"  %% @name action-mid-call\n" +
		"  %% @timeout 10s\n" + setupLine +
		"  %% @participant.UAC bind=127.0.0.1:16264 transport=udp\n" +
		"  %% @participant.UAS bind=127.0.0.1:16265 transport=udp\n" +
		"  participant UAC\n  participant UAS\n" +
		"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n" +
		"  %% @action note\n" +
		"  UAC->>UAS: ACK\n" +
		"  %% @action flip {\"phase\": \"after\"}\n" +
		"  %% @header X-Phase: {phase}\n" +
		"  UAC->>UAS: BYE\n" +
		"  %% @assert.header X-Phase equals after\n" +
		"  UAS->>UAC: 200 OK\n```\n"
	require.NoError(t, os.WriteFile(p, []byte(scenario), 0o644))
	return dir, p
}

// TestRun_ActionMidCall: the action runs once, before its step, and the step
// sends the variable it set.
func TestRun_ActionMidCall(t *testing.T) {
	reg := setup.NewRegistry()
	act := &phaseAction{}
	reg.RegisterAction("flip", act)
	reg.RegisterAction("note", &phaseAction{})
	dir, p := actionScenario(t, "")
	rep, _ := readReport(t, dir, []string{p}, WithRegistry(reg))
	require.Len(t, rep.Scenarios, 1)
	assert.True(t, rep.Scenarios[0].Passed, rep.Scenarios[0].Reason)
	assert.Equal(t, []string{`{"phase": "after"}`}, act.calls)
}

// TestRun_ActionFails: an action's error fails its step and the scenario.
func TestRun_ActionFails(t *testing.T) {
	reg := setup.NewRegistry()
	reg.RegisterAction("flip", &phaseAction{err: errors.New("trunk group not found")})
	reg.RegisterAction("note", &phaseAction{})
	dir, p := actionScenario(t, "")
	rep, _ := readReport(t, dir, []string{p}, WithRegistry(reg))
	require.Len(t, rep.Scenarios, 1)
	s := rep.Scenarios[0]
	assert.False(t, s.Passed)
	assert.True(t, strings.Contains(s.Reason, "@action flip") && strings.Contains(s.Reason, "trunk group not found"), s.Reason)
}

// TestRun_ActionNotRegistered: an unregistered action stops the scenario
// before its setup hook runs.
func TestRun_ActionNotRegistered(t *testing.T) {
	reg := setup.NewRegistry()
	hook := &countingSetup{}
	reg.Register("hook", hook)
	dir, p := actionScenario(t, "  %% @setup.run hook\n")
	rep, _ := readReport(t, dir, []string{p}, WithRegistry(reg))
	assert.Zero(t, hook.setups, "setup ran before the missing action was caught")
	assert.Contains(t, rep.SetupError, "@action note, flip not registered")
}

// TestRun_ActionFailsOnRoundTripStep: a failed action on a media step that
// asserts rtcp_round_trip fails at once, with no collector wait.
func TestRun_ActionFailsOnRoundTripStep(t *testing.T) {
	reg := setup.NewRegistry()
	reg.RegisterAction("flip", &phaseAction{err: errors.New("down")})
	dir := t.TempDir()
	p := filepath.Join(dir, "media-action.md")
	scenario := "```mermaid\nsequenceDiagram\n" +
		"  %% @name media-action\n  %% @timeout 30s\n" +
		"  %% @participant.UAC bind=127.0.0.1:16266 transport=udp\n" +
		"  %% @participant.UAS bind=127.0.0.1:16267 transport=udp\n" +
		"  participant UAC\n  participant UAS\n" +
		"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n" +
		"  %% @action flip\n  %% @media sendrecv 1s\n  %% @assert.media both rtcp_round_trip\n" +
		"  Note over UAC,UAS: media\n" +
		"  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n"
	require.NoError(t, os.WriteFile(p, []byte(scenario), 0o644))
	start := time.Now()
	rep, _ := readReport(t, dir, []string{p}, WithRegistry(reg))
	require.Len(t, rep.Scenarios, 1)
	assert.False(t, rep.Scenarios[0].Passed)
	assert.Contains(t, rep.Scenarios[0].Reason, "@action flip")
	assert.Less(t, time.Since(start), 5*time.Second)
}
