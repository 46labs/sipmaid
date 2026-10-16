package parser

import (
	"strings"
	"testing"
)

func TestParseSRTPRekey(t *testing.T) {
	for _, tc := range []struct {
		line string
		want bool
		warn bool
	}{
		{"", false, false},
		{"%% @srtp.rekey true", true, false},
		{"%% @srtp.rekey ON", true, false},
		{"%% @srtp.rekey 1", true, false},
		{"%% @srtp.rekey false", false, false},
		{"%% @srtp.rekey no", false, false},
		{"%% @srtp.rekey maybe", false, true},
	} {
		t.Run(tc.line, func(t *testing.T) {
			td, err := Parse("sequenceDiagram\n  %% @name rekey\n  " + tc.line + "\n  participant UAC\n  UAC->>UAS: INVITE\n")
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			got := td.MediaDefaults != nil && td.MediaDefaults.SRTPRekey
			if got != tc.want {
				t.Errorf("SRTPRekey = %v, want %v", got, tc.want)
			}
			warned := false
			for _, w := range td.Warnings {
				warned = warned || strings.Contains(w, "@srtp.rekey")
			}
			if warned != tc.warn {
				t.Errorf("warned = %v, want %v (%v)", warned, tc.warn, td.Warnings)
			}
		})
	}
}
