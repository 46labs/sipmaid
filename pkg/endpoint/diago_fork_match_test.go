package endpoint

import (
	"testing"

	"github.com/emiago/sipgo/sip"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// newRequestWithTags constructs a minimal sip.Request with the given
// method, To-tag, and From-tag — enough for matchMsg branch
// discrimination. Other headers (Call-ID, CSeq, Via) are omitted; the
// branch path does not read them.
func newRequestWithTags(method, toTag, fromTag string) *sip.Request {
	uri := sip.Uri{Scheme: "sip", User: "x", Host: "h"}
	req := sip.NewRequest(sip.RequestMethod(method), uri)
	toParams := sip.NewParams()
	if toTag != "" {
		toParams.Add("tag", toTag)
	}
	req.AppendHeader(&sip.ToHeader{Address: uri, Params: toParams})
	fromParams := sip.NewParams()
	if fromTag != "" {
		fromParams.Add("tag", fromTag)
	}
	req.AppendHeader(&sip.FromHeader{Address: uri, Params: fromParams})
	return req
}

// TestMatchMsgRequestBranchRoleAware verifies the role-aware
// discriminator codex flagged: on a UAC-role parent (we sent the
// INVITE, peer is the callee), branch identification on an inbound
// request MUST use the From-tag (peer's own tag = the branch
// discriminator), NOT the To-tag (our shared LocalTag). On a UAS-role
// parent, the To-tag is the discriminator (peer echoes our per-branch
// LocalTag).
//
// The integration TestDiagoFork* tests cover only the UAS-receive path
// (UAS gets an ACK). This unit test closes the UAC-receive coverage
// gap codex called out.
func TestMatchMsgRequestBranchRoleAware(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		role          dialog.Role
		boundTag      string
		req           *sip.Request
		wantMatched   bool
		wantRetained  bool
		wantBindToTag string // expected labelToTag binding after the call
	}{
		{
			name:          "UAC role uses From-tag (mismatch retains)",
			role:          dialog.RoleUAC,
			boundTag:      "branchB-tag",
			req:           newRequestWithTags("BYE", "our-LocalTag", "branchA-tag"),
			wantMatched:   false,
			wantRetained:  true,
			wantBindToTag: "branchB-tag", // unchanged
		},
		{
			name:          "UAC role uses From-tag (match succeeds)",
			role:          dialog.RoleUAC,
			boundTag:      "branchB-tag",
			req:           newRequestWithTags("BYE", "our-LocalTag", "branchB-tag"),
			wantMatched:   true,
			wantRetained:  false,
			wantBindToTag: "branchB-tag",
		},
		{
			name:          "UAC role binds on first observation via From-tag",
			role:          dialog.RoleUAC,
			boundTag:      "", // unbound
			req:           newRequestWithTags("BYE", "our-LocalTag", "branchX-tag"),
			wantMatched:   true,
			wantRetained:  false,
			wantBindToTag: "branchX-tag", // bound to From-tag, NOT To-tag
		},
		{
			name:          "UAS role uses To-tag (match succeeds)",
			role:          dialog.RoleUAS,
			boundTag:      "branchB-tag",
			req:           newRequestWithTags("ACK", "branchB-tag", "peer-tag"),
			wantMatched:   true,
			wantRetained:  false,
			wantBindToTag: "branchB-tag",
		},
		{
			name:          "UAS role uses To-tag (mismatch retains)",
			role:          dialog.RoleUAS,
			boundTag:      "branchB-tag",
			req:           newRequestWithTags("ACK", "branchA-tag", "peer-tag"),
			wantMatched:   false,
			wantRetained:  true,
			wantBindToTag: "branchB-tag",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewDiago("test")
			// Initialize the minimal Diago state matchMsg needs without
			// going through Start (no socket binding).
			d.currentCall.incoming = make(chan incomingMsg, 4)
			d.currentCall.dialogs = dialog.NewManager()
			d.currentCall.dialogs.Set("default")
			parent := d.currentCall.dialogs.Get("default")
			// Drive the parent into a phase consistent with its role
			// so CurrentRole() returns the expected value (Role is set
			// on the first Transition out of Init).
			if tt.role == dialog.RoleUAC {
				_ = parent.Transition(dialog.EventInviteSent)
			} else {
				_ = parent.Transition(dialog.EventInviteReceived)
			}

			if tt.boundTag != "" {
				d.currentCall.dialogs.BindBranchLabel("default", "L", tt.boundTag)
			}

			step := types.Step{
				Method: string(tt.req.Method),
				Type:   types.StepTypeSend,
				Branch: "L",
			}

			matched, retained, _ := d.matchMsg(d.currentCall, incomingMsg{request: tt.req}, step)
			if matched != tt.wantMatched {
				t.Fatalf("matched=%v want %v", matched, tt.wantMatched)
			}
			if retained != tt.wantRetained {
				t.Fatalf("retained=%v want %v", retained, tt.wantRetained)
			}
			gotBind, _ := d.currentCall.dialogs.BranchTagForLabel("default", "L")
			if gotBind != tt.wantBindToTag {
				t.Fatalf("labelToTag[L]=%q want %q", gotBind, tt.wantBindToTag)
			}
		})
	}
}

// newResponseWithToTag builds a minimal sip.Response with the given
// status code, CSeq method, and To-tag — enough for matchMsg
// response-path branch discrimination tests.
func newResponseWithToTag(statusCode int, cseqMethod, toTag string) *sip.Response {
	resp := sip.NewResponse(statusCode, "Test")
	cseq := sip.CSeqHeader{SeqNo: 1, MethodName: sip.RequestMethod(cseqMethod)}
	resp.AppendHeader(&cseq)
	uri := sip.Uri{Scheme: "sip", User: "x", Host: "h"}
	toParams := sip.NewParams()
	if toTag != "" {
		toParams.Add("tag", toTag)
	}
	resp.AppendHeader(&sip.ToHeader{Address: uri, Params: toParams})
	return resp
}

// TestMatchMsgResponseBranchDiscrimination covers the B2 path
// (matchMsg response-side @branch matching). Mirrors the request-side
// table-driven test. Verifies:
//   - tagless response with @branch step -> retain (no branch identity).
//   - bound label + mismatched To-tag -> retain.
//   - bound label + matching To-tag -> match.
//   - unbound label binds on first observation.
//   - no @branch on step -> behaves like a normal status match.
func TestMatchMsgResponseBranchDiscrimination(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		boundTag      string // existing binding for label "L" (empty = unbound)
		stepBranch    string // step's @branch label ("" = no @branch)
		resp          *sip.Response
		wantMatched   bool
		wantRetained  bool
		wantBindToTag string // expected binding after the call ("" = still unbound)
	}{
		{
			name:          "no branch on step matches any tag",
			stepBranch:    "",
			resp:          newResponseWithToTag(200, "INVITE", "anyTag"),
			wantMatched:   true,
			wantRetained:  false,
			wantBindToTag: "",
		},
		{
			name:          "tagless response with @branch step retains",
			stepBranch:    "L",
			resp:          newResponseWithToTag(200, "INVITE", ""),
			wantMatched:   false,
			wantRetained:  true,
			wantBindToTag: "",
		},
		{
			name:          "@branch first observation binds and matches",
			stepBranch:    "L",
			resp:          newResponseWithToTag(180, "INVITE", "tagX"),
			wantMatched:   true,
			wantRetained:  false,
			wantBindToTag: "tagX",
		},
		{
			name:          "@branch bound + matching To-tag matches",
			boundTag:      "tagX",
			stepBranch:    "L",
			resp:          newResponseWithToTag(200, "INVITE", "tagX"),
			wantMatched:   true,
			wantRetained:  false,
			wantBindToTag: "tagX",
		},
		{
			name:          "@branch bound + mismatched To-tag retains",
			boundTag:      "tagX",
			stepBranch:    "L",
			resp:          newResponseWithToTag(200, "INVITE", "tagY"),
			wantMatched:   false,
			wantRetained:  true,
			wantBindToTag: "tagX", // unchanged
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewDiago("test")
			d.currentCall.incoming = make(chan incomingMsg, 4)
			d.currentCall.dialogs = dialog.NewManager()
			d.currentCall.dialogs.Set("default")

			if tt.boundTag != "" {
				d.currentCall.dialogs.BindBranchLabel("default", "L", tt.boundTag)
			}

			step := types.Step{
				StatusCode:         tt.resp.StatusCode,
				Type:               types.StepTypeResponse,
				ExpectedCSeqMethod: "INVITE",
				Branch:             tt.stepBranch,
			}

			matched, retained, _ := d.matchMsg(d.currentCall, incomingMsg{response: tt.resp}, step)
			if matched != tt.wantMatched {
				t.Fatalf("matched=%v want %v", matched, tt.wantMatched)
			}
			if retained != tt.wantRetained {
				t.Fatalf("retained=%v want %v", retained, tt.wantRetained)
			}
			gotBind, _ := d.currentCall.dialogs.BranchTagForLabel("default", "L")
			if gotBind != tt.wantBindToTag {
				t.Fatalf("labelToTag[L]=%q want %q", gotBind, tt.wantBindToTag)
			}
		})
	}
}

// TestForkParentNameHelper directly verifies the small helper used by
// sendResponse/Promote to resolve the fork-group parent name. Three
// cases: nil, plain (non-forked) State, branch State.
func TestForkParentNameHelper(t *testing.T) {
	t.Parallel()

	if got := forkParentName(nil); got != "" {
		t.Errorf("nil: got %q want \"\"", got)
	}
	plain := dialog.NewState("default")
	if got := forkParentName(plain); got != "default" {
		t.Errorf("plain State: got %q want %q", got, "default")
	}
	branch := dialog.NewState("default#tagB")
	branch.ForkParent = "default"
	branch.BranchTag = "tagB"
	if got := forkParentName(branch); got != "default" {
		t.Errorf("branch State: got %q want %q", got, "default")
	}
}

// TestMatchMsg_UnmatchedInDialogRequestStashes is a regression for the
// back-to-back ACK/BYE drop: a BYE arriving before an expected ACK (because
// the UAS OnAck path delays the ACK) was DISCARDED by matchMsg instead of
// retained, so the later Expect(BYE) timed out. An in-dialog request that does
// not match the current step's method must be stashed (retained), mirroring the
// response side, so a later step can claim it.
func TestMatchMsg_UnmatchedInDialogRequestStashes(t *testing.T) {
	t.Parallel()

	d := NewDiago("test")
	d.currentCall.dialogs = dialog.NewManager()
	d.currentCall.dialogs.Set("default")

	bye := newRequestWithTags("BYE", "our-tag", "peer-tag")

	// Current step expects an ACK; a BYE arrives. It must NOT match but MUST be
	// retained for a later step to claim.
	ackStep := types.Step{Method: "ACK", Type: types.StepTypeSend}
	matched, retained, _ := d.matchMsg(d.currentCall, incomingMsg{request: bye}, ackStep)
	if matched {
		t.Fatal("BYE must not match an ACK step")
	}
	if !retained {
		t.Fatal("unmatched in-dialog BYE must be retained (stashed), not dropped")
	}

	// A step that expects the BYE matches it and does not retain.
	byeStep := types.Step{Method: "BYE", Type: types.StepTypeSend}
	matched, retained, _ = d.matchMsg(d.currentCall, incomingMsg{request: bye}, byeStep)
	if !matched {
		t.Fatal("BYE must match a BYE step")
	}
	if retained {
		t.Fatal("a matched BYE must not be retained")
	}
}
