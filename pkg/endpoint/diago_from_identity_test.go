package endpoint

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// TestFromIdentityIsDialogSticky sends an INVITE with From overrides and the
// BYE that follows with a different override. The peer must see the same From
// on both (RFC 3261 §12.2.1.1) and none of the pseudo-headers as raw headers.
func TestFromIdentityIsDialogSticky(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		headers  map[string]string
		wantFrom string // {uac} stands for the UAC's advertised host:port
	}{
		{
			name: "anonymous user, host and display name",
			headers: map[string]string{
				"From-User": "anonymous", "From-Host": "anonymous.invalid", "From-Display": "Anonymous",
				"P-Asserted-Identity": "<sip:+15551234567@carrier.example>", "Privacy": "id",
			},
			wantFrom: `"Anonymous" <sip:anonymous@anonymous.invalid>;tag=`,
		},
		{
			name:     "host with port, display name defaults to the participant",
			headers:  map[string]string{"From-User": "+15551234567", "From-Host": "carrier.example:5080"},
			wantFrom: `"UAC" <sip:+15551234567@carrier.example:5080>;tag=`,
		},
		{
			name:     "empty display name drops it",
			headers:  map[string]string{"From-Display": ""},
			wantFrom: `<sip:uac@{uac}>;tag=`,
		},
		{
			name:     "quotes in the display name are escaped",
			headers:  map[string]string{"From-Display": `Alice "Support"`},
			wantFrom: `"Alice \"Support\"" <sip:uac@{uac}>;tag=`,
		},
		{
			name:     "user override alone keeps the real host",
			headers:  map[string]string{"From-User": "+15551234567"},
			wantFrom: `"UAC" <sip:+15551234567@{uac}>;tag=`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()

			uacAddr, uasAddr := freeUDPPort(t), freeUDPPort(t)

			uas := NewDiago("UAS")
			require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
			t.Cleanup(func() { _ = uas.Stop() })

			uac := NewDiago("UAC")
			uac.SetTargetResolver(func(name string) string {
				if name == "UAS" {
					return uasAddr
				}
				return ""
			})
			require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
			t.Cleanup(func() { _ = uac.Stop() })

			require.NoError(t, uac.Send(ctx, types.Step{
				From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Headers: tt.headers,
			}))
			_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second)
			require.NoError(t, err)
			invite := uas.LastReceivedHeaders()

			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 3*time.Second)
			require.NoError(t, err)
			require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))

			// The BYE tries to change the From; the dialog's own wins.
			require.NoError(t, uac.Send(ctx, types.Step{
				From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend,
				// An ignored override is not parsed either: a malformed
				// From-Host does not fail the in-dialog request.
				Headers: map[string]string{"From-User": "other", "From-Host": "not a host:x", "From-Display": "Other"},
			}))
			_, err = uas.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 3*time.Second)
			require.NoError(t, err)
			bye := uas.LastReceivedHeaders()

			want := strings.ReplaceAll(tt.wantFrom, "{uac}", uacAddr)
			assert.True(t, strings.HasPrefix(invite["From"], want), "INVITE From = %q, want prefix %q", invite["From"], want)
			assert.Equal(t, invite["From"], bye["From"], "BYE From must equal the INVITE's, tag included")

			for name, hdrs := range map[string]map[string]string{"INVITE": invite, "BYE": bye} {
				for _, pseudo := range []string{"From-User", "From-Host", "From-Display"} {
					assert.NotContains(t, hdrs, pseudo, "%s carried the pseudo-header as a raw header", name)
				}
			}
			for _, h := range []string{"P-Asserted-Identity", "Privacy"} {
				if v, ok := tt.headers[h]; ok {
					assert.Equal(t, v, invite[h], "INVITE %s", h)
				}
			}
			// R-URI and To are untouched by the From overrides.
			assert.Contains(t, invite["To"], "sip:uas@", "To still addresses the target")
		})
	}
}

// TestUASFromIsTheInviteTo: the side that accepted the INVITE has the
// INVITE's To as its local URI (RFC 3261 §12.1.1). Its BYE carries that as
// From, with its tag, whatever From overrides the step names.
func TestUASFromIsTheInviteTo(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	uacAddr, uasAddr := freeUDPPort(t), freeUDPPort(t)

	uas := NewDiago("UAS")
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	t.Cleanup(func() { _ = uas.Stop() })
	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return uasAddr })
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	t.Cleanup(func() { _ = uac.Stop() })

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		Headers: map[string]string{"To-User": "+18005551234"}}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 3*time.Second)
	require.NoError(t, err)
	okTo := uac.LastReceivedHeaders()["To"]
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 3*time.Second)
	require.NoError(t, err)

	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "BYE", Type: types.StepTypeSend,
		Headers: map[string]string{"From-User": "other", "From-Host": "other.invalid"}}))
	_, err = uac.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 3*time.Second)
	require.NoError(t, err)
	byeFrom := uac.LastReceivedHeaders()["From"]
	assert.Contains(t, byeFrom, "sip:+18005551234@", "BYE From is the INVITE's To")
	assert.NotContains(t, byeFrom, "other")
	assert.Equal(t, okTo, byeFrom, "the From matches the 2xx's To, tag included")
}

// TestUASFromKeepsTheWholeToURI: the To URI the UAS accepted is repeated in
// full on its own in-dialog requests, scheme parameters included.
func TestUASFromKeepsTheWholeToURI(t *testing.T) {
	t.Parallel()

	ds := dialog.NewState("d")
	req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", Host: "127.0.0.1"})
	to := &sip.ToHeader{DisplayName: "Alice", Address: sip.Uri{Scheme: "sip", User: "+15551234567", Host: "example.com", UriParams: sip.NewParams()}, Params: sip.NewParams()}
	to.Address.UriParams.Add("user", "phone")
	req.AppendHeader(to)
	captureDialogStateFromRequest(ds, req)
	got := ds.Identity().LocalFrom
	assert.Equal(t, "Alice", got.Display)
	assert.Equal(t, "sip:+15551234567@example.com;user=phone", got.URI)
}
