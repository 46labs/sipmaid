package sipmaid

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestReportGolden renders hand-built results and compares the markdown
// report and the --json report with testdata/report/. Media rows come from
// RecordMedia, as the runner records them.
func TestReportGolden(t *testing.T) {
	t.Parallel()
	const ms = time.Millisecond
	at := time.Date(2026, 10, 17, 12, 30, 45, 123*int(ms), time.UTC)

	mediaStep := types.Step{Index: 1, From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{}}
	inviteStep := report.StepResult{Index: 0, Label: "UAC -> UAS: INVITE", Passed: true, Duration: 2 * ms}
	mediaAssert := func(subject, value string, passed bool) report.AssertionResult {
		return report.AssertionResult{StepIndex: 1, Result: assertpkg.Result{
			Rule:   types.AssertRule{Domain: types.AssertMedia, Subject: subject, Operator: types.AssertEquals, Value: value},
			Passed: passed,
			Actual: value,
		}}
	}
	// A check as the runner records it: per participant, in the Selector.
	mediaCheck := func(participant, subject, actual string, passed bool) report.AssertionResult {
		return report.AssertionResult{StepIndex: 1, Result: assertpkg.Result{
			Rule:   types.AssertRule{Domain: types.AssertMedia, Selector: participant, Subject: subject, Operator: types.AssertPresent},
			Passed: passed,
			Actual: actual,
		}}
	}

	for _, tc := range []struct {
		name  string
		res   report.FunctionalResult
		media []types.Step // media steps, recorded in order
	}{
		{
			name: "media-no-assertions",
			res: report.FunctionalResult{
				Name: "media", Passed: true, Duration: 1500 * ms,
				Steps: []report.StepResult{inviteStep, {Index: 1, Label: "UAC / UAS: media", IsMedia: true, Passed: true, Duration: 1200 * ms}},
			},
			media: []types.Step{mediaStep},
		},
		{
			name: "audio-score",
			res: report.FunctionalResult{
				Name: "media", Passed: true, Duration: 1500 * ms,
				Steps: []report.StepResult{inviteStep, {Index: 1, Label: "UAC / UAS: media", IsMedia: true, Passed: true, Duration: 1200 * ms, AudioScore: 0.875}},
			},
			media: []types.Step{mediaStep},
		},
		{
			name: "media-assertions",
			res: report.FunctionalResult{
				Name: "media", Passed: false, Duration: 1500 * ms,
				Steps: []report.StepResult{inviteStep, {Index: 1, Label: "UAC / UAS: media", IsMedia: true, Passed: false, Duration: 1200 * ms, Error: errors.New("assertion failed")}},
				Assertions: []report.AssertionResult{
					mediaAssert("srtp", "sdes", true),
					mediaAssert("crypto", "AES_CM_128_HMAC_SHA1_80", true),
					mediaAssert("codec", "PCMU", true),
					mediaCheck("UAC", "bidirectional", "recv_pkts=75", true),
					mediaCheck("UAS", "bidirectional", "recv_pkts=74", true),
					mediaCheck("UAS", "ssrc_stable", "ssrc_count=2", false),
				},
			},
			media: []types.Step{mediaStep},
		},
		{
			name: "failed-assertion",
			res: report.FunctionalResult{
				Name: "failed", Passed: false, Duration: 40 * ms,
				Error: errors.New("step 1: assertion failed"),
				Steps: []report.StepResult{
					inviteStep,
					{Index: 1, Dialog: "call", Label: "UAS -> UAC: 200 OK", Passed: false, Duration: 30 * ms, Error: errors.New("assertion failed")},
				},
				Assertions: []report.AssertionResult{{StepIndex: 1, Dialog: "call", Result: assertpkg.Result{
					Rule:   types.AssertRule{Domain: types.AssertHeader, Selector: "From", Subject: "tag", Operator: types.AssertEquals, Value: "abc|def"},
					Passed: false,
					Actual: "xyz",
					Error:  "expected abc|def, got xyz",
				}}},
			},
		},
		{
			name: "dialog-transitions",
			res: report.FunctionalResult{
				Name: "dialogs", Passed: true, Duration: 80 * ms,
				Steps:   []report.StepResult{{Index: 0, Dialog: "a", Label: "UAC -> UAS: INVITE", Passed: true, Duration: ms}},
				Dialogs: []string{"a", "b", "unused"},
				DialogTransitions: []report.DialogTransition{
					{Name: "a", Transitions: "init -> dialing -> answered -> terminated"},
					{Name: "b", Transitions: "init -> dialing -> failed"},
				},
			},
		},
		{
			name: "refresh",
			res: report.FunctionalResult{
				Name: "refresh", Passed: true, Duration: 900 * ms,
				Steps: []report.StepResult{inviteStep},
				Refreshes: []report.AutoAnswer{
					{Participant: "UAS", Method: "INVITE", CSeq: 2, At: at, Status: 200},
					{Participant: "UAC", Method: "UPDATE", CSeq: 7, At: at.Add(250 * ms), Status: 200},
				},
			},
		},
		{
			name: "options",
			res: report.FunctionalResult{
				Name: "options", Passed: true, Duration: 900 * ms,
				Steps: []report.StepResult{inviteStep},
				Options: []report.AutoAnswer{
					{Participant: "WXC1", Method: "OPTIONS", CSeq: 1, At: at, Status: 200},
					{Participant: "WXC1", Method: "OPTIONS", CSeq: 2, At: at.Add(250 * ms)},
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fr := tc.res
			for _, step := range tc.media {
				fr.RecordMedia(step, fr.Steps[step.Index])
			}
			checkGolden(t, filepath.Join("testdata", "report", tc.name+".md"), report.RenderFunctional(fr))

			rep := report.RunReport{DurationMS: 1234}
			rep.Totals.Selected++
			rep.Scenarios = append(rep.Scenarios, report.SummarizeFunctional("tests/"+tc.name+".md", fr))
			rep.Finalize()
			jsonPath := filepath.Join(t.TempDir(), "run.json")
			if err := report.WriteJSON(jsonPath, rep, nil); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(jsonPath)
			if err != nil {
				t.Fatal(err)
			}
			checkGolden(t, filepath.Join("testdata", "report", tc.name+".json"), string(b))
		})
	}
}

// TestPlanReportGolden renders a plan report with every status on entry,
// include, setup and teardown nodes, and a nested include's provenance, and
// compares the markdown and the --json report with testdata/report/plan.*.
func TestPlanReportGolden(t *testing.T) {
	t.Parallel()
	chart := `flowchart LR
  %% @name microsoft
  %% @setup.run pee.provision
  setup(["Provision"])
  opt["OPTIONS"]
  %% @run ../tests/options.md
  xms["X-MS-SBC"]
  %% @run ../tests/x-ms-sbc.md
  rated{{"Rated report"}}
  %% @check pee.assert {"mode": "assert-rated-report"} after=x-ms-sbc
  more[["More"]]
  %% @include more.md
  teardown(["Teardown"])
  setup --> opt --> xms --> rated --> more --> teardown`
	pr := report.PlanReport{
		Path: "plans/microsoft.md", Name: "microsoft", Phase: "complete", Passed: false,
		SetupStatus: report.StatusPassed, TeardownStatus: report.StatusPassed,
		Entries: []report.PlanEntry{
			{Kind: report.PlanEntryScenario, Ref: "../tests/options.md", Node: "opt", Status: report.StatusPassed, DurationMS: 1200},
			{Kind: report.PlanEntryScenario, Ref: "../tests/x-ms-sbc.md", Node: "xms", Status: report.StatusFailed, Reason: "assert header.X-MS-SBC: absent", DurationMS: 900},
			{Kind: report.PlanEntryCheck, Ref: "pee.assert", Node: "rated", Status: report.StatusSkipped, Reason: "after=x-ms-sbc: the scenario failed"},
			{Kind: report.PlanEntryScenario, Ref: "../tests/hold.md", Node: "more", Include: "more.md", SourceNode: "hold", Status: report.StatusPassed, DurationMS: 8700},
			{Kind: report.PlanEntryCheck, Ref: "pee.assert", Node: "more", Include: "sub/cdr.md", SourceNode: "cdr", Status: report.StatusPassed, DurationMS: 40},
		},
	}
	checkGolden(t, filepath.Join("testdata", "report", "plan.md"), report.RenderPlan(pr, chart, map[string]bool{"setup": true, "teardown": true}))

	rep := report.RunReport{DurationMS: 1234, Plans: []report.PlanReport{pr}}
	rep.Totals.Selected = 3
	rep.Scenarios = []report.ScenarioReport{
		{Name: "options", File: "tests/options.md", Passed: true, DurationMS: 1100, Plan: "microsoft"},
		{Name: "x-ms-sbc", File: "tests/x-ms-sbc.md", Passed: false, DurationMS: 800, Reason: "assert header.X-MS-SBC: absent", Plan: "microsoft"},
		{Name: "hold", File: "tests/hold.md", Passed: true, DurationMS: 8600, Plan: "microsoft"},
	}
	rep.Finalize()
	jsonPath := filepath.Join(t.TempDir(), "run.json")
	if err := report.WriteJSON(jsonPath, rep, nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, filepath.Join("testdata", "report", "plan.json"), string(b))
}
