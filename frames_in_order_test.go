package sipmaid

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRun_FramesInOrderStepBoundary: the UAS plays the labelled frames file
// on one step and holds it into the next, where it goes on (in order) or a
// play of the file with its first frame twice replaces it, so the frames jump
// or repeat at the second step; the second step's frames_in_order fails on it.
func TestRun_FramesInOrderStepBoundary(t *testing.T) {
	t.Parallel()
	full := audioFile(t, "frames-1s.wav")
	wav, err := os.ReadFile(full)
	require.NoError(t, err)
	// The first 20 ms frame twice: 160 samples of 16 bits after the 44-byte
	// header, whose two sizes grow with it. Played after the held file, frame
	// 0 either does not follow the held frame or repeats.
	twice := append(append(append([]byte{}, wav[:44+320]...), wav[44:44+320]...), wav[44+320:]...)
	binary.LittleEndian.PutUint32(twice[4:], uint32(len(twice)-8))   //nolint:gosec // a 16 kB file
	binary.LittleEndian.PutUint32(twice[40:], uint32(len(twice)-44)) //nolint:gosec // a 16 kB file
	twicePath := filepath.Join(t.TempDir(), "frames-twice.wav")
	require.NoError(t, os.WriteFile(twicePath, twice, 0o644))

	for _, tt := range []struct {
		name, second string
		pass         bool
	}{
		{"in order", "", true},
		{"frames replaced", "  %% @media.play UAS=" + twicePath + "\n", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := runScenario(t, "```mermaid\nsequenceDiagram\n"+
				"  %% @name frames-boundary\n"+
				"  %% @timeout 30s\n"+
				"  %% @participant.UAC bind="+freeUDPAddr(t)+" transport=udp\n"+
				"  %% @participant.UAS bind="+freeUDPAddr(t)+" transport=udp\n"+
				"  participant UAC\n  participant UAS\n"+
				"  UAC->>UAS: INVITE\n  UAS->>UAC: 200 OK\n  UAC->>UAS: ACK\n"+
				"  %% @media sendrecv 2s\n"+
				"  %% @media.play UAS="+full+"\n"+
				"  %% @media.hold UAS\n"+
				"  %% @assert.media UAC frames_in_order\n"+
				"  Note over UAC,UAS: the file, held\n"+
				"  %% @media sendrecv 1s\n"+
				tt.second+
				"  %% @assert.media UAC frames_in_order\n"+
				"  Note over UAC,UAS: held on, or replaced\n"+
				"  UAC->>UAS: BYE\n  UAS->>UAC: 200 OK\n```\n")
			if s.Passed != tt.pass {
				t.Fatalf("passed=%v reason=%q, want passed=%v", s.Passed, s.Reason, tt.pass)
			}
			if tt.pass {
				return
			}
			require.Len(t, s.FailedAssertions, 1)
			a := s.FailedAssertions[0]
			require.Equal(t, 4, a.StepIndex, "the second media step")
			if !strings.HasPrefix(a.Error, "frame label 0 after label ") {
				t.Fatalf("error=%q, want frame label 0 after the held frame or itself", a.Error)
			}
		})
	}
}
