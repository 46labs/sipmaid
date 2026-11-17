package sipmaid

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
)

// prober sends an OPTIONS to target every 200 ms until the test ends, as a
// DUT probing its peers does; the scenario scripts none of them.
func prober(t *testing.T, target string) *endpoint.Diago {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ep := endpoint.NewDiago("PROBE")
	ep.SetTargetResolver(func(string) string { return target })
	require.NoError(t, ep.Start(ctx, types.Participant{Name: "PROBE", Bind: freeUDPAddr(t), Transport: "udp"}))
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				_ = ep.Send(ctx, types.Step{From: "PROBE", To: "UAS", Method: "OPTIONS", Type: types.StepTypeSend})
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		_ = ep.Stop()
	})
	return ep
}

// scriptedOptions is an OPTIONS between the two, which UAS keeps for its
// step while it is probed.
const scriptedOptions = "  UAC->>UAS: OPTIONS\n  UAS->>UAC: 200 OK\n"

// optionsScenario has UAS probed while it waits 900ms before steps.
func optionsScenario(uac, uas, header, steps string) string {
	return "```mermaid\nsequenceDiagram\n" +
		"  %% @name options-answer\n" +
		"  %% @timeout 10s\n" + header +
		"  %% @participant.UAC bind=" + uac + " transport=udp\n" +
		"  %% @participant.UAS bind=" + uas + " transport=udp\n" +
		"  participant UAC\n  participant UAS\n" +
		"  %% @wait 900ms\n" + steps + "```\n"
}

// runProbed runs scenario with UAS at uas probed throughout, and returns its
// report, its markdown results and the responses the prober received.
func runProbed(t *testing.T, uas, scenario string) (passed bool, reason, results string, replies []int) {
	t.Helper()
	probe := prober(t, uas)
	dir := t.TempDir()
	p := filepath.Join(dir, "scenario.md")
	require.NoError(t, os.WriteFile(p, []byte(scenario), 0o644))
	rep, _ := readReport(t, dir, []string{p})
	require.Len(t, rep.Scenarios, 1)
	md, err := os.ReadFile(filepath.Join(dir, "results", "options-answer.md"))
	require.NoError(t, err)
	for _, m := range probe.MessageLog() {
		if m.Direction == "inbound" && m.Status > 0 {
			replies = append(replies, m.Status)
		}
	}
	return rep.Scenarios[0].Passed, rep.Scenarios[0].Reason, string(md), replies
}

// TestOptionsAnswerProbes: probes no step scripts are answered under
// @options.answer and counted by @assert.options, while the scripted
// OPTIONS still reaches its step; without the annotation they fail the
// audit.
func TestOptionsAnswerProbes(t *testing.T) {
	t.Parallel()

	t.Run("answered", func(t *testing.T) {
		t.Parallel()
		uas := freeUDPAddr(t)
		passed, reason, results, replies := runProbed(t, uas, optionsScenario(freeUDPAddr(t), uas,
			"  %% @options.answer 200\n  %% @assert.options at=UAS range >=3\n"+
				"  %% @assert.every at=UAS OPTIONS header Max-Forwards equals 70\n", scriptedOptions))
		require.True(t, passed, reason)
		require.Contains(t, results, "## OPTIONS Answered")
		require.GreaterOrEqual(t, len(replies), 3)
		for _, s := range replies {
			require.Equal(t, 200, s)
		}
	})

	t.Run("not answered", func(t *testing.T) {
		t.Parallel()
		uas := freeUDPAddr(t)
		passed, reason, _, _ := runProbed(t, uas, optionsScenario(freeUDPAddr(t), uas, "",
			"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n"))
		require.False(t, passed)
		require.Contains(t, reason, "audit failed")
	})

	// none from the second step on: the probes after it get no reply.
	t.Run("none mid-scenario", func(t *testing.T) {
		t.Parallel()
		uas := freeUDPAddr(t)
		passed, reason, results, replies := runProbed(t, uas, optionsScenario(freeUDPAddr(t), uas,
			"  %% @options.answer 200\n",
			scriptedOptions+"  %% @options.answer UAS=none\n  %% @wait 700ms\n"+scriptedOptions))
		require.True(t, passed, reason)
		var answered, unanswered int
		for l := range strings.SplitSeq(results, "\n") {
			switch {
			case strings.HasPrefix(l, "| UAS |") && strings.HasSuffix(l, "| 200 |"):
				answered++
			case strings.HasPrefix(l, "| UAS |") && strings.HasSuffix(l, "| none |"):
				unanswered++
			}
		}
		require.GreaterOrEqual(t, answered, 1, results)
		require.GreaterOrEqual(t, unanswered, 3, results)
		require.Len(t, replies, answered, "a probe under none gets no reply")
	})
}
