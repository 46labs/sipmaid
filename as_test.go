package sipmaid

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/46labs/sipmaid/pkg/setup"
	"github.com/46labs/sipmaid/pkg/variables"
)

// asScenario is a direct A to B call, a and b the participants'
// attributes; bAssert is an assertion on the INVITE.
func asScenario(a, b, bAssert string) string {
	s := "```mermaid\nsequenceDiagram\n  %% @name as\n  %% @timeout 2s\n" +
		"  %% @participant.A " + a + " transport=udp\n" +
		"  %% @participant.B " + b + " transport=udp\n" +
		"  participant A\n  participant B\n" +
		"  %% @header X-Side: a\n" +
		"  A->>B: INVITE\n"
	if bAssert != "" {
		s += "  %% " + bAssert + "\n"
	}
	return s + "  B-->>A: 100 Trying\n  B->>A: 200 OK\n  A->>B: ACK\n  A->>B: BYE\n  B->>A: 200 OK\n```\n"
}

// runSides runs path once per name in as, concurrently, each with its own
// results directory and opts, and returns each side's error and output.
func runSides(t *testing.T, path string, as []string, opts ...RunOption) (map[string]error, map[string]string) {
	t.Helper()
	var mu sync.Mutex
	errs, outs := map[string]error{}, map[string]string{}
	var wg sync.WaitGroup
	for _, name := range as {
		wg.Go(func() {
			var out bytes.Buffer
			err := Run(context.Background(), []string{path}, append([]RunOption{WithAs(name), WithOutput(&out),
				WithResultsDir(filepath.Join(t.TempDir(), name))}, opts...)...)
			mu.Lock()
			errs[name], outs[name] = err, out.String()
			mu.Unlock()
		})
	}
	wg.Wait()
	return errs, outs
}

// TestRun_AsSplit: each side of one scenario runs in its own Run. An
// assertion on a request between the two is judged by the receiver, on what
// arrived, so B's failed assertion fails B and not A.
func TestRun_AsSplit(t *testing.T) {
	loopback := func(a, b string) (string, string) { return "bind=" + a, "bind=" + b }
	// The README's layout: wildcard binds, the remote side reached at its
	// target.
	wildcard := func(a, b string) (string, string) {
		_, pa, _ := net.SplitHostPort(a)
		_, pb, _ := net.SplitHostPort(b)
		return "bind=0.0.0.0:" + pa + " advertise_sip=127.0.0.1 target=" + a,
			"bind=0.0.0.0:" + pb + " advertise_sip=127.0.0.1 target=" + b
	}
	for _, tc := range []struct {
		name    string
		attrs   func(a, b string) (string, string)
		bAssert string
		bFails  bool
	}{
		{"both pass", loopback, "@assert.header X-Side equals a", false},
		{"the receiver judges", loopback, "@assert.header X-Side equals b", true},
		{"wildcard binds reached at their targets", wildcard, "@assert.header X-Side equals a", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			used := map[string]bool{}
			a, b := tc.attrs(freeUDPAddr(t, used), freeUDPAddr(t, used))
			p := filepath.Join(t.TempDir(), "as.md")
			if err := os.WriteFile(p, []byte(asScenario(a, b, tc.bAssert)), 0o644); err != nil {
				t.Fatal(err)
			}
			errs, outs := runSides(t, p, []string{"A", "B"})
			// B stops at its failed assertion, so A then times out waiting
			// for the 200; A never judges the INVITE.
			if (errs["A"] != nil) != tc.bFails || strings.Contains(outs["A"], "X-Side") {
				t.Errorf("A: err = %v, want failed %v and no X-Side assertion\n%s", errs["A"], tc.bFails, outs["A"])
			}
			if (errs["B"] != nil) != tc.bFails {
				t.Errorf("B: err = %v, want failed %v\n%s", errs["B"], tc.bFails, outs["B"])
			}
		})
	}
}

// countAction counts its calls per params.
type countAction struct {
	mu    sync.Mutex
	calls map[string]int
}

func (a *countAction) Act(_ context.Context, params json.RawMessage, _ *variables.Variables) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls[string(params)]++
	return nil
}

// TestRun_AsSplitOwners: an action runs once, in the process of the step's
// sender; an @assert.every rule is judged where its at= participant runs.
func TestRun_AsSplitOwners(t *testing.T) {
	used := map[string]bool{}
	a, b := freeUDPAddr(t, used), freeUDPAddr(t, used)
	scenario := "```mermaid\nsequenceDiagram\n  %% @name as-owners\n  %% @timeout 5s\n" +
		"  %% @assert.every at=B INVITE header X-Side equals a\n" +
		"  %% @assert.every at=A 200 header X-Side equals b\n" +
		"  %% @participant.A bind=" + a + " transport=udp\n" +
		"  %% @participant.B bind=" + b + " transport=udp\n" +
		"  participant A\n  participant B\n" +
		"  %% @action count {\"step\": \"invite\"}\n" +
		"  %% @header X-Side: a\n" +
		"  A->>B: INVITE\n" +
		"  %% @action count {\"step\": \"200\"}\n" +
		"  %% @header X-Side: b\n" +
		"  B->>A: 200 OK\n  A->>B: ACK\n  A->>B: BYE\n" +
		"  %% @header X-Side: b\n" +
		"  B->>A: 200 OK\n```\n"
	p := filepath.Join(t.TempDir(), "as.md")
	if err := os.WriteFile(p, []byte(scenario), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := setup.NewRegistry()
	act := &countAction{calls: map[string]int{}}
	reg.RegisterAction("count", act)
	errs, outs := runSides(t, p, []string{"A", "B"}, WithRegistry(reg))
	for _, side := range []string{"A", "B"} {
		if errs[side] != nil {
			t.Errorf("%s: %v\n%s", side, errs[side], outs[side])
		}
	}
	want := map[string]int{`{"step": "invite"}`: 1, `{"step": "200"}`: 1}
	if !maps.Equal(act.calls, want) {
		t.Errorf("action calls = %v, want %v", act.calls, want)
	}
}

// TestRun_AsSplitCancel: the 200 to a CANCEL, which sipgo's transaction
// layer sends, is asserted where it arrives; the UAS side, which cannot
// read it, leaves it to the UAC.
func TestRun_AsSplitCancel(t *testing.T) {
	src, err := os.ReadFile("tests/reinvite-cancel.md")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	scenario := strings.NewReplacer("127.0.0.1:15060", freeUDPAddr(t, used), "127.0.0.1:15062", freeUDPAddr(t, used)).Replace(string(src))
	p := filepath.Join(t.TempDir(), "cancel.md")
	if err := os.WriteFile(p, []byte(scenario), 0o644); err != nil {
		t.Fatal(err)
	}
	errs, outs := runSides(t, p, []string{"UAC", "UAS"})
	for _, side := range []string{"UAC", "UAS"} {
		if errs[side] != nil {
			t.Errorf("%s: %v\n%s", side, errs[side], outs[side])
		}
	}
}
