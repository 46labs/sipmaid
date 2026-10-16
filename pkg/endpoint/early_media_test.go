//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestEarlyMediaPreviewArms: a 183 with @sdp.preview arms RTP on both
// sides before the 2xx; one whose preview an explicit non-SDP body
// replaced arms nothing.
func TestEarlyMediaPreviewArms(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    *types.BodyConfig
		delayed bool
		arms    bool
	}{
		{"preview on the wire", nil, false, true},
		{"preview replaced", &types.BodyConfig{ContentType: "text/plain", Content: "ringing"}, false, false},
		{"preview of the offer to a bodyless INVITE", nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			uacAddr, uasAddr := freeUDPPort(t), freeUDPPort(t)
			uas := NewDiago("UAS")
			uas.SetTargetResolver(func(string) string { return uacAddr })
			require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
			t.Cleanup(func() { _ = uas.Stop() })
			uac := NewDiago("UAC")
			uac.SetTargetResolver(func(string) string { return uasAddr })
			require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
			t.Cleanup(func() { _ = uac.Stop() })

			invite := types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}
			if tc.delayed {
				invite.SDP = &types.SDPConfig{Mode: types.SDPModeDelayed}
			}
			require.NoError(t, uac.Send(ctx, invite))
			_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
			require.NoError(t, err)
			require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 183, Method: "Session Progress", Type: types.StepTypeResponse,
				SDP: &types.SDPConfig{Preview: true}, StructuredBody: tc.body}))
			_, err = uac.Expect(ctx, types.Step{StatusCode: 183, Type: types.StepTypeResponse}, 5*time.Second)
			require.NoError(t, err)
			if tc.arms {
				require.Eventually(t, func() bool { return uas.RTPReady() && uac.RTPReady() }, 5*time.Second, 5*time.Millisecond)
			} else {
				require.False(t, uas.RTPReady(), "no answer went out")
				require.False(t, uac.RTPReady(), "no answer came in")
				var applied bool
				uac.currentCall.media.do(func() { applied = uac.currentCall.media.load().sess.Raddr.IP != nil })
				require.False(t, applied, "a preview that is not an answer is not applied")
			}
		})
	}
}
