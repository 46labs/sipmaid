package parser

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUnknownAnnotationWarns: an @ key the parser does not know is warned
// about instead of dropped, wherever it sits; a known key in the wrong place
// says where it belongs.
func TestUnknownAnnotationWarns(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		want  string
	}{
		{
			"test-level typo",
			"sequenceDiagram\n  %% @nmae typo\n  participant UAC\n  UAC->>UAS: INVITE\n",
			"unknown annotation @nmae; ignored",
		},
		{
			"step-level typo",
			"sequenceDiagram\n  participant UAC\n  %% @haeder X-Test: 1\n  UAC->>UAS: INVITE\n",
			"unknown annotation @haeder; ignored",
		},
		{
			"participant attribute typo",
			"sequenceDiagram\n  %% @participant.UAC bind=127.0.0.1:5060 transprot=udp\n  participant UAC\n",
			"unknown attribute transprot= on participant UAC; ignored",
		},
		{
			"test-level key after the participants",
			"sequenceDiagram\n  participant UAC\n  participant UAS\n  %% @setup.run provision\n  UAC->>UAS: INVITE\n",
			"@setup.run is a test-level annotation and belongs before the participants; ignored on step 0",
		},
		{
			"step key with no step below",
			"sequenceDiagram\n  participant UAC\n  UAC->>UAS: INVITE\n  %% @header X-Late: 1\n",
			"@header is a step annotation with no step below it; ignored",
		},
		{
			"a %% key in Note form",
			"sequenceDiagram\n  participant UAC\n  Note over UAC: @dialog second\n  UAC->>UAS: INVITE\n",
			"@dialog works as a %% line, not in a Note; ignored on step 0",
		},
		{
			"removed key",
			"sequenceDiagram\n  %% @ramp 0-500 over 30s\n  participant UAC\n  UAC->>UAS: INVITE\n",
			"unknown annotation @ramp; ignored",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			td, err := Parse(tc.input)
			require.NoError(t, err)
			assert.Contains(t, td.Warnings, tc.want, "warnings: %v", td.Warnings)
		})
	}

	td, err := Parse("sequenceDiagram\n  %% @name ok\n  %% @participant.UAC bind=127.0.0.1:5060 transport=udp\n  participant UAC\n  %% @header X-Test: 1\n  UAC->>UAS: INVITE\n  %% @assert.header X-Test present\n")
	require.NoError(t, err)
	assert.Empty(t, td.Warnings, "known keys in their places warn about nothing")
}
