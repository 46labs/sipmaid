//go:build integration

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
	tests := []struct {
		name           string
		role           dialog.Role
		boundTag       string
		req            *sip.Request
		wantMatched    bool
		wantRetained   bool
		wantBindToTag  string // expected labelToTag binding after the call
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
			d.incoming = make(chan incomingMsg, 4)
			d.dialogs = dialog.NewManager()
			d.dialogs.Set("default")
			parent := d.dialogs.Get("default")
			// Drive the parent into a phase consistent with its role
			// so CurrentRole() returns the expected value (Role is set
			// on the first Transition out of Init).
			if tt.role == dialog.RoleUAC {
				_ = parent.Transition(dialog.EventInviteSent)
			} else {
				_ = parent.Transition(dialog.EventInviteReceived)
			}

			if tt.boundTag != "" {
				d.dialogs.BindBranchLabel("default", "L", tt.boundTag)
			}

			step := types.Step{
				Method: string(tt.req.Method),
				Type:   types.StepTypeSend,
				Branch: "L",
			}

			matched, retained, _ := d.matchMsg(incomingMsg{request: tt.req}, step)
			if matched != tt.wantMatched {
				t.Fatalf("matched=%v want %v", matched, tt.wantMatched)
			}
			if retained != tt.wantRetained {
				t.Fatalf("retained=%v want %v", retained, tt.wantRetained)
			}
			gotBind, _ := d.dialogs.BranchTagForLabel("default", "L")
			if gotBind != tt.wantBindToTag {
				t.Fatalf("labelToTag[L]=%q want %q", gotBind, tt.wantBindToTag)
			}
		})
	}
}
