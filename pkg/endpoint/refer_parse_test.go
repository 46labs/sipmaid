package endpoint

import (
	"testing"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
)

// --- Cluster 3 helper-parsing tests (pure functions, no wire setup) ---

func TestParseEventHeader(t *testing.T) {
	tests := []struct {
		in       string
		wantPkg  string
		wantID   uint32
		wantOK   bool
	}{
		{"refer", "refer", 0, true},
		{"refer;id=42", "refer", 42, true},
		{"refer ;id=42", "refer", 42, true},
		{"refer;id=42;handling=optional", "refer", 42, true},
		{"refer;id=notanumber", "refer", 0, true},
		{"", "", 0, false},
		{";id=1", "", 0, false}, // empty package
	}
	for _, tt := range tests {
		pkg, id, ok := parseEventHeader(tt.in)
		assert.Equal(t, tt.wantOK, ok, "in=%q", tt.in)
		assert.Equal(t, tt.wantPkg, pkg, "in=%q", tt.in)
		assert.Equal(t, tt.wantID, id, "in=%q", tt.in)
	}
}

func TestParseSubscriptionStateHeader(t *testing.T) {
	tests := []struct {
		in         string
		wantToken  string
		wantReason string
		wantOK     bool
	}{
		{"active", "active", "", true},
		{"active;expires=600", "active", "", true},
		{"pending", "pending", "", true},
		{"terminated;reason=noresource", "terminated", "noresource", true},
		{"terminated;reason=probation;retry-after=60", "terminated", "probation", true},
		{"Active", "active", "", true}, // case-insensitive token
		{"", "", "", false},
	}
	for _, tt := range tests {
		token, reason, ok := parseSubscriptionStateHeader(tt.in)
		assert.Equal(t, tt.wantOK, ok, "in=%q", tt.in)
		assert.Equal(t, tt.wantToken, token, "in=%q", tt.in)
		assert.Equal(t, tt.wantReason, reason, "in=%q", tt.in)
	}
}

func TestSubscriptionStateFromToken(t *testing.T) {
	tests := []struct {
		token string
		want  dialog.SubscriptionState
	}{
		{"pending", dialog.SubscriptionPending},
		{"active", dialog.SubscriptionActive},
		{"terminated", dialog.SubscriptionTerminated},
		{"unknown", dialog.SubscriptionAwaitingFirstNotify},
		{"", dialog.SubscriptionAwaitingFirstNotify},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, subscriptionStateFromToken(tt.token), "token=%q", tt.token)
	}
}

func TestSipfragStatus(t *testing.T) {
	tests := []struct {
		body string
		want int
	}{
		{"SIP/2.0 100 Trying", 100},
		{"SIP/2.0 200 OK\r\n", 200},
		{"SIP/2.0 503 Service Unavailable\n", 503},
		{"SIP/2.0 200 OK\r\nVia: ...", 200}, // first line only
		{"", 0},
		{"not-sip", 0},
		{"SIP/2.0", 0}, // no code
		{"SIP/2.0 ", 0},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, sipfragStatus([]byte(tt.body)), "body=%q", tt.body)
	}
}

func TestSipfragEventFromBody(t *testing.T) {
	tests := []struct {
		body string
		want dialog.Event
	}{
		{"SIP/2.0 100 Trying", dialog.EventReferProgress},
		{"SIP/2.0 180 Ringing", dialog.EventReferProgress},
		{"SIP/2.0 200 OK", dialog.EventReferSucceeded},
		{"SIP/2.0 503 Service Unavailable", dialog.EventReferFailed},
		{"SIP/2.0 486 Busy Here", dialog.EventReferFailed},
		{"", ""},
		{"garbage", ""},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, sipfragEventFromBody([]byte(tt.body)), "body=%q", tt.body)
	}
}

func TestAllowHeaderValueDefaults(t *testing.T) {
	// Empty config falls back to the cumulative method set
	// (cluster 3 REFER+NOTIFY + cluster 2 PRACK+UPDATE — additive).
	got := allowHeaderValue(nil)
	assert.Equal(t, "INVITE, ACK, BYE, CANCEL, OPTIONS, REFER, NOTIFY, PRACK, UPDATE", got)
	// Explicit config overrides default.
	got = allowHeaderValue([]string{"INVITE", "ACK", "BYE"})
	assert.Equal(t, "INVITE, ACK, BYE", got)
}

func TestSupportedHeaderValueEmpty(t *testing.T) {
	assert.Equal(t, "", supportedHeaderValue(nil))
	assert.Equal(t, "", supportedHeaderValue(&types.Participant{}))
}

func TestSupportedHeaderValueReplaces(t *testing.T) {
	p := &types.Participant{SupportedOptionTags: []string{"replaces"}}
	assert.Equal(t, "replaces", supportedHeaderValue(p))
}

func TestSupportedHeaderValueReliable100rel(t *testing.T) {
	// Reliable100rel=true adds "100rel" implicitly.
	p := &types.Participant{Reliable100rel: true}
	assert.Equal(t, "100rel", supportedHeaderValue(p))
	// Combined with explicit replaces — order: explicit tags first,
	// then implicit 100rel appended.
	p = &types.Participant{
		SupportedOptionTags: []string{"replaces"},
		Reliable100rel:      true,
	}
	assert.Equal(t, "replaces, 100rel", supportedHeaderValue(p))
}

func TestSupportedHeaderValueWebexSuppresses100rel(t *testing.T) {
	// Webex carrier profile suppresses 100rel even if Reliable100rel
	// were set. ApplyCarrierProfile forces Reliable100rel=false on
	// "webex"; the renderer also defensively checks the profile.
	p := &types.Participant{
		Reliable100rel: true,
		CarrierProfile: "webex",
	}
	assert.Equal(t, "", supportedHeaderValue(p))
}

func TestApplyCarrierProfile(t *testing.T) {
	cases := []struct {
		name          string
		profile       string
		initialRel    bool
		initialRelSet bool
		wantRel       bool
	}{
		// Default (unset) — teams/zoom force-true.
		{"teams enables rel1xx when unset", "teams", false, false, true},
		{"zoom enables rel1xx when unset", "zoom", false, false, true},
		// Explicit-set survives teams/zoom (codex v1 MEDIUM 6).
		{"teams respects explicit false", "teams", false, true, false},
		{"zoom respects explicit false", "zoom", false, true, false},
		{"teams respects explicit true (no change)", "teams", true, true, true},
		// Webex always force-off, even with explicit true.
		{"webex forces off when set true", "webex", true, true, false},
		{"webex forces off when set false", "webex", false, true, false},
		{"webex forces off when unset", "webex", false, false, false},
		// No profile preserves whatever was set.
		{"empty profile preserves explicit on", "", true, true, true},
		{"empty profile preserves explicit off", "", false, true, false},
		{"empty profile preserves unset (zero value)", "", false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := types.Participant{
				Reliable100rel:    tc.initialRel,
				Reliable100relSet: tc.initialRelSet,
				CarrierProfile:    tc.profile,
			}
			p.ApplyCarrierProfile()
			assert.Equal(t, tc.wantRel, p.Reliable100rel)
		})
	}
}
