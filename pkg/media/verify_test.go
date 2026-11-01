package media

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestMediaReference: a side's @media.expect wins over its peer's play, and
// the single-file play is the primary side's only.
func TestMediaReference(t *testing.T) {
	mc := &types.MediaConfig{
		PlayFile:    "single.wav",
		PlayFiles:   map[string]string{"UAC": "uac.wav"},
		ExpectFiles: map[string]string{"UAC": "expect.wav"},
	}
	for _, tc := range []struct {
		side VerifySide
		want string
	}{
		{VerifySide{Name: "UAC", Peer: "UAS"}, "expect.wav"},
		{VerifySide{Name: "UAS", Peer: "UAC"}, "uac.wav"},
		{VerifySide{Name: "UAS", Peer: "DUT", Primary: true}, "single.wav"},
		{VerifySide{Name: "UAS", Peer: "DUT"}, ""},
	} {
		assert.Equal(t, tc.want, Reference(mc, tc.side), "%+v", tc.side)
	}
}
