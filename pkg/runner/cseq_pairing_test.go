package runner

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// stampCSeq drives the runner's pairing pass over a slice of steps
// without executing them. Mirrors the in-loop call in Run() — the
// dialog manager is updated when step.Dialog is set, then
// applyCSeqPairing stamps ExpectedCSeqMethod. Returns the
// post-pairing step copies.
func stampCSeq(t *testing.T, r *Runner, steps []types.Step) []types.Step {
	t.Helper()
	out := make([]types.Step, len(steps))
	for i, step := range steps {
		if step.Dialog != "" {
			r.dm.Set(step.Dialog)
		}
		resolved := step // shallow copy is fine — pairing only writes ExpectedCSeqMethod
		r.applyCSeqPairing(&resolved)
		out[i] = resolved
	}
	return out
}

func newRunnerForCSeqTest() *Runner {
	return New(&types.TestDefinition{},
		map[string]endpoint.Endpoint{
			"UAC": endpoint.NewMock("UAC"),
			"UAS": endpoint.NewMock("UAS"),
		},
		variables.New())
}

// TestRunnerPairsCSeqByDialog covers the inference algorithm across
// the canonical call flows. Each sub-test asserts the stamped
// ExpectedCSeqMethod after the pairing pass.
func TestRunnerPairsCSeqByDialog(t *testing.T) {
	t.Parallel()

	t.Run("INVITE -> 100 -> 180 -> 200: all three responses stamp INVITE", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 100, Type: types.StepTypeResponse},
			{From: "UAS", To: "UAC", StatusCode: 180, Type: types.StepTypeResponse},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse},
		})
		for i := 1; i < 4; i++ {
			if out[i].ExpectedCSeqMethod != "INVITE" {
				t.Errorf("step %d: ExpectedCSeqMethod=%q, want INVITE", i, out[i].ExpectedCSeqMethod)
			}
		}
	})

	t.Run("INVITE -> 200 -> ACK -> BYE -> 200: first 200 INVITE, second 200 BYE", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse},
			{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend},
			{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse},
		})
		if out[1].ExpectedCSeqMethod != "INVITE" {
			t.Errorf("first 200: ExpectedCSeqMethod=%q, want INVITE", out[1].ExpectedCSeqMethod)
		}
		if out[4].ExpectedCSeqMethod != "BYE" {
			t.Errorf("second 200: ExpectedCSeqMethod=%q, want BYE", out[4].ExpectedCSeqMethod)
		}
	})

	t.Run("INVITE -> 100 -> CANCEL -> 200/CANCEL -> 487/INVITE -> ACK", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 100, Type: types.StepTypeResponse},
			{From: "UAC", To: "UAS", Method: "CANCEL", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}, // to CANCEL
			{From: "UAS", To: "UAC", StatusCode: 487, Type: types.StepTypeResponse}, // to INVITE
			{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend},
		})
		// 100 is provisional to INVITE
		if out[1].ExpectedCSeqMethod != "INVITE" {
			t.Errorf("100: ExpectedCSeqMethod=%q, want INVITE", out[1].ExpectedCSeqMethod)
		}
		// 200 should pair with CANCEL (most-recent reverse-direction request)
		if out[3].ExpectedCSeqMethod != "CANCEL" {
			t.Errorf("200/CANCEL: ExpectedCSeqMethod=%q, want CANCEL", out[3].ExpectedCSeqMethod)
		}
		// 487 should pair with INVITE (CANCEL popped on its 200; INVITE is what's left)
		if out[4].ExpectedCSeqMethod != "INVITE" {
			t.Errorf("487/INVITE: ExpectedCSeqMethod=%q, want INVITE", out[4].ExpectedCSeqMethod)
		}
	})

	t.Run("overlapping re-INVITEs pair with their own ordinal", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse},
			{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend},
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 100, Type: types.StepTypeResponse},
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 500, Type: types.StepTypeResponse},
			{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse},
		})
		// The ACK to the 500 must not retire the still-open re-INVITE:
		// the 200 after it pairs with that re-INVITE.
		for _, c := range []struct{ step, want int }{{1, 1}, {4, 2}, {6, 3}, {8, 2}} {
			if got := out[c.step].ExpectedRequestOrdinal; got != c.want {
				t.Errorf("step %d: ExpectedRequestOrdinal=%d, want %d", c.step, got, c.want)
			}
		}
		if got := out[8].ExpectedCSeqMethod; got != "INVITE" {
			t.Errorf("200 to the open re-INVITE: ExpectedCSeqMethod=%q, want INVITE", got)
		}
		// The 100 is stamped before the second re-INVITE is sent, the
		// 500 and 200 after.
		for _, c := range []struct{ step, want int }{{4, 2}, {6, 3}, {8, 3}} {
			if got := out[c.step].ExpectedRequestsSent; got != c.want {
				t.Errorf("step %d: ExpectedRequestsSent=%d, want %d", c.step, got, c.want)
			}
		}
	})

	t.Run("487 without a scripted 200 to CANCEL pairs with the INVITE", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 100, Type: types.StepTypeResponse},
			{From: "UAC", To: "UAS", Method: "CANCEL", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 487, Type: types.StepTypeResponse},
			{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend},
			{From: "UAC", To: "UAS", Method: "OPTIONS", Type: types.StepTypeSend},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse},
		})
		if out[3].ExpectedCSeqMethod != "INVITE" || out[3].ExpectedRequestOrdinal != 1 {
			t.Errorf("487: ExpectedCSeqMethod=%q ordinal=%d, want INVITE 1", out[3].ExpectedCSeqMethod, out[3].ExpectedRequestOrdinal)
		}
		if out[6].ExpectedCSeqMethod != "OPTIONS" {
			t.Errorf("later 200: ExpectedCSeqMethod=%q, want OPTIONS (the CANCEL is retired)", out[6].ExpectedCSeqMethod)
		}
	})

	t.Run("ordinals count per dialog", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Dialog: "callA"},
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Dialog: "callB"},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, Dialog: "callB"},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, Dialog: "callA"},
		})
		for _, i := range []int{2, 3} {
			if out[i].ExpectedRequestOrdinal != 1 || out[i].ExpectedRequestsSent != 1 {
				t.Errorf("step %d: ordinal=%d sent=%d, want 1 and 1", i, out[i].ExpectedRequestOrdinal, out[i].ExpectedRequestsSent)
			}
		}
	})

	t.Run("parallel @dialog flows pair independently", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		// Two named dialogs between the SAME parties — without per-
		// dialog scoping these would collide on a (From, To) stack.
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Dialog: "callA"},
			{From: "UAC", To: "UAS", Method: "REGISTER", Type: types.StepTypeSend, Dialog: "callB"},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, Dialog: "callB"},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse, Dialog: "callA"},
		})
		if out[2].ExpectedCSeqMethod != "REGISTER" {
			t.Errorf("callB 200: ExpectedCSeqMethod=%q, want REGISTER", out[2].ExpectedCSeqMethod)
		}
		if out[3].ExpectedCSeqMethod != "INVITE" {
			t.Errorf("callA 200: ExpectedCSeqMethod=%q, want INVITE", out[3].ExpectedCSeqMethod)
		}
	})

	t.Run("inherited dialog: 200 OK after named INVITE pairs under that dialog", func(t *testing.T) {
		// The @dialog annotation sets the active dialog on the
		// INVITE; the subsequent 200 OK has no annotation but
		// inherits via r.dm. Pairing key must use the runtime
		// active dialog (r.dm.ActiveName()), not step.Dialog.
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Dialog: "original"},
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}, // inherits "original"
		})
		if out[1].ExpectedCSeqMethod != "INVITE" {
			t.Errorf("inherited dialog 200: ExpectedCSeqMethod=%q, want INVITE (inheritance broken?)", out[1].ExpectedCSeqMethod)
		}
	})

	t.Run("orphan response (no prior request) leaves ExpectedCSeqMethod empty", func(t *testing.T) {
		r := newRunnerForCSeqTest()
		out := stampCSeq(t, r, []types.Step{
			{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse},
		})
		if out[0].ExpectedCSeqMethod != "" {
			t.Errorf("orphan: ExpectedCSeqMethod=%q, want empty (no validation)", out[0].ExpectedCSeqMethod)
		}
	})
}

// A controlled UAS's 200 to a CANCEL is sent by the transaction layer, so
// assertions on it toward an uncontrolled receiver have nothing to read and
// must fail instead of passing vacuously.
func TestCancelOKAssertionsTowardDUTFail(t *testing.T) {
	t.Parallel()

	r := New(&types.TestDefinition{},
		map[string]endpoint.Endpoint{"UAS": endpoint.NewMock("UAS")},
		variables.New())
	step := types.Step{
		From: "UAS", To: "DUT", StatusCode: 200, Type: types.StepTypeResponse,
		ExpectedCSeqMethod: "CANCEL",
	}
	if res := r.executeResponse(context.Background(), step, time.Now()); !res.Passed {
		t.Fatalf("no assertions: %v, want pass", res.Error)
	}
	step.Assertions = []types.AssertRule{{Domain: types.AssertHeader, Subject: "X-Foo", Operator: types.AssertAbsent}}
	if res := r.executeResponse(context.Background(), step, time.Now()); res.Passed || res.Error == nil {
		t.Fatal("assertions on the transaction layer's 200 passed")
	}
}

type fakeCopies struct {
	*endpoint.Mock // satisfies Endpoint; a copiesCheck calls only the copies methods below
	n              int
}

func (f fakeCopies) CountCopies()                              {}
func (f fakeCopies) RequestCopies(endpoint.RequestCopy) int    { return f.n }
func (f fakeCopies) LastRequestCopy(bool) endpoint.RequestCopy { return endpoint.RequestCopy{} }
func (f fakeCopies) ResponseCopies(endpoint.ResponseCopy) int  { return f.n }

func TestCopiesCheckEvaluate(t *testing.T) {
	t.Parallel()

	key := endpoint.RequestCopy{Branch: "z9hG4bK.x", CSeq: 2, Method: "INVITE"}
	exact := types.AssertRule{Domain: types.AssertCopies, Operator: types.AssertEquals, Value: "1"}
	atLeast := types.AssertRule{Domain: types.AssertCopies, Operator: types.AssertRange, Value: ">=11"}
	for _, tc := range []struct {
		name string
		rule types.AssertRule
		resp bool
		got  int
		pass bool
	}{
		{"request once", exact, false, 1, true},
		{"request twice", exact, false, 2, false},
		{"request never", exact, false, 0, false},
		{"response every retransmission", atLeast, true, 11, true},
		{"response retransmissions dropped", atLeast, true, 5, false},
	} {
		pc := copiesCheck{rule: tc.rule, receiver: fakeCopies{n: tc.got}, key: key}
		if tc.resp {
			pc.resp = &endpoint.ResponseCopy{RequestCopy: key, Status: 200}
		}
		if ar := pc.evaluate(); ar.Passed != tc.pass {
			t.Errorf("%s: %d arrivals passed=%v, want %v (%s)", tc.name, tc.got, ar.Passed, tc.pass, ar.Error)
		}
	}
}

// A response step's copies are keyed by the response its receiver last
// got, checked against the step's status code.
func TestPendingCopiesResponse(t *testing.T) {
	t.Parallel()

	resp := endpoint.ResponseCopy{RequestCopy: endpoint.RequestCopy{Branch: "z9hG4bK.x", CSeq: 1, Method: "INVITE"}, Status: 200}
	rule := types.AssertRule{Domain: types.AssertCopies, Operator: types.AssertRange, Value: ">=11"}
	r := New(&types.TestDefinition{Name: "copies"}, map[string]endpoint.Endpoint{"UAC": lastResponse{endpoint.NewMock("UAC"), resp}}, variables.New())

	pc, err := r.pendingCopies(types.Step{From: "DUT", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}, rule)
	if err != nil {
		t.Fatal(err)
	}
	if pc.resp == nil || *pc.resp != resp {
		t.Fatalf("keyed %+v, want %+v", pc.resp, resp)
	}
	if _, err := r.pendingCopies(types.Step{From: "DUT", To: "UAC", StatusCode: 180, Type: types.StepTypeResponse}, rule); err == nil {
		t.Fatal("a 180 step keyed the 200 the receiver last got")
	}
}

type lastResponse struct {
	*endpoint.Mock
	resp endpoint.ResponseCopy
}

func (l lastResponse) LastResponseCopy(bool) endpoint.ResponseCopy { return l.resp }

// A @retransmit copy answers what its original answered: it takes the
// original's pairing and opens no request of its own.
func TestRetransmitTakesOriginalPairing(t *testing.T) {
	t.Parallel()

	copyOf := func(s types.Step) types.Step {
		s.Retransmit = true
		return s
	}
	invite := types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}
	ok := types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}
	bye := types.Step{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend}
	td := &types.TestDefinition{
		Name: "retransmit-pairing",
		Steps: []types.Step{
			invite, copyOf(invite), ok, copyOf(ok), copyOf(ok),
			{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend},
			bye, ok,
		},
	}
	uac, uas := endpoint.NewMock("UAC"), endpoint.NewMock("UAS")
	for range 4 {
		uac.QueueResponse(types.Step{StatusCode: 200})
	}
	res := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, variables.New()).Run(context.Background())
	if !res.Passed {
		t.Fatalf("run failed: %v", res.Error)
	}
	sent := uas.Sent()
	got := make([]string, 0, len(sent))
	for _, s := range sent {
		got = append(got, fmt.Sprintf("%d %s #%d copy=%v", s.StatusCode, s.ExpectedCSeqMethod, s.ExpectedRequestOrdinal, s.Retransmit))
	}
	want := []string{"200 INVITE #1 copy=false", "200 INVITE #1 copy=true", "200 INVITE #1 copy=true", "200 BYE #1 copy=false"}
	if !slices.Equal(got, want) {
		t.Fatalf("UAS sent %q, want %q", got, want)
	}
}

// TestForked2xxPairing: a 2xx on another @branch pairs with the INVITE a 2xx
// answered, unless a request open on that branch is what it answers.
func TestForked2xxPairing(t *testing.T) {
	t.Parallel()

	on := func(s types.Step, branch string) types.Step {
		s.Branch = branch
		return s
	}
	invite := types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}
	ack := types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}
	bye := types.Step{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend}
	ok := types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}
	td := &types.TestDefinition{
		Name: "forked-pairing",
		Steps: []types.Step{
			invite, on(ok, "a"), on(ack, "a"),
			on(bye, "a"), on(ok, "b"), on(ack, "b"), on(ok, "a"),
			on(bye, "b"), on(ok, "b"),
		},
	}
	uac, uas := endpoint.NewMock("UAC"), endpoint.NewMock("UAS")
	for range 5 {
		uac.QueueResponse(types.Step{StatusCode: 200})
	}
	res := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, variables.New()).Run(context.Background())
	if !res.Passed {
		t.Fatalf("run failed: %v", res.Error)
	}
	got := make([]string, 0, 5)
	for _, s := range uas.Sent() {
		got = append(got, fmt.Sprintf("%d %s #%d %s", s.StatusCode, s.ExpectedCSeqMethod, s.ExpectedRequestOrdinal, s.Branch))
	}
	want := []string{"200 INVITE #1 a", "200 INVITE #1 b", "200 BYE #1 a", "200 BYE #2 b"}
	if !slices.Equal(got, want) {
		t.Fatalf("UAS sent %q, want %q", got, want)
	}
}
