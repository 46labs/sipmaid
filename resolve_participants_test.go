package sipmaid

import (
	"testing"

	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// Every participant string field a setup hook may supply resolves. Origin
// joined the list with wss support; a literal "{realm}" on the wire is the
// failure this pins.
func TestResolveParticipantsFields(t *testing.T) {
	t.Parallel()
	vars := variables.New()
	vars.Set("sip_transport", "wss")
	vars.Set("realm", "portal.test")
	vars.Set("sbc", "10.0.0.1:5063")
	vars.Set("media", "webrtc")
	vars.Set("codec", "opus")
	vars.Set("video", "recvonly")
	vars.Set("certs", "/etc/stir")
	vars.Set("attest", "b")

	tests := []struct {
		name string
		in   types.Participant
		want types.Participant
	}{
		{
			name: "transport and origin",
			in:   types.Participant{Name: "UAC", Transport: "{sip_transport}", Origin: "https://{realm}"},
			want: types.Participant{Name: "UAC", Transport: "wss", Origin: "https://portal.test"},
		},
		{
			name: "target",
			in:   types.Participant{Name: "DUT", Target: "{sbc}"},
			want: types.Participant{Name: "DUT", Target: "10.0.0.1:5063"},
		},
		{
			name: "no placeholders unchanged",
			in:   types.Participant{Name: "UAS", Transport: "udp", Origin: ""},
			want: types.Participant{Name: "UAS", Transport: "udp", Origin: ""},
		},
		{
			name: "media, codec and video",
			in:   types.Participant{Name: "UAC", Media: "{media}", Codec: "{codec}", Video: "{video}"},
			want: types.Participant{Name: "UAC", Media: "webrtc", Codec: "opus", Video: "recvonly"},
		},
		{
			name: "STIR settings",
			in: types.Participant{Name: "UAC", STIRCertFile: "{certs}/sp.pem", STIRKeyFile: "{certs}/sp.key",
				STIRCertURL: "https://{realm}/sp.pem", STIRTrustAnchorsFile: "{certs}/ca.pem", STIRAttest: "{attest}"},
			want: types.Participant{Name: "UAC", STIRCertFile: "/etc/stir/sp.pem", STIRKeyFile: "/etc/stir/sp.key",
				STIRCertURL: "https://portal.test/sp.pem", STIRTrustAnchorsFile: "/etc/stir/ca.pem", STIRAttest: "b"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := &types.TestDefinition{Participants: []types.Participant{tt.in}}
			resolveParticipants(td, vars)
			got := td.Participants[0]
			if got.Transport != tt.want.Transport || got.Origin != tt.want.Origin || got.Target != tt.want.Target ||
				got.Media != tt.want.Media || got.Codec != tt.want.Codec || got.Video != tt.want.Video {
				t.Errorf("resolveParticipants: got %+v, want %+v", got, tt.want)
			}
		})
	}
}
