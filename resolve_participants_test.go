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
	vars := variables.New()
	vars.Set("sip_transport", "wss")
	vars.Set("realm", "portal.test")
	vars.Set("sbc", "10.0.0.1:5063")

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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := &types.TestDefinition{Participants: []types.Participant{tt.in}}
			resolveParticipants(td, vars)
			got := td.Participants[0]
			if got.Transport != tt.want.Transport || got.Origin != tt.want.Origin || got.Target != tt.want.Target {
				t.Errorf("resolveParticipants: got transport=%q origin=%q target=%q, want %q %q %q",
					got.Transport, got.Origin, got.Target, tt.want.Transport, tt.want.Origin, tt.want.Target)
			}
		})
	}
}
