package media

import "github.com/46labs/sipmaid/pkg/types"

// VerifySide is one side a media step's @media.verify names: Name hears
// Peer. The single-file @media.play is the Primary side's reference.
type VerifySide struct {
	Name, Peer string
	Primary    bool
}

// VerifySides lists the sides step's @media.verify names; a controlled one
// records.
func VerifySides(step types.Step) []VerifySide {
	if step.Media == nil {
		return nil
	}
	switch step.Media.Verify {
	case types.MediaVerifyUAC:
		return []VerifySide{{Name: step.From, Peer: step.To, Primary: true}}
	case types.MediaVerifyUAS:
		return []VerifySide{{Name: step.To, Peer: step.From, Primary: true}}
	case types.MediaVerifyBoth:
		return []VerifySide{{Name: step.To, Peer: step.From, Primary: true}, {Name: step.From, Peer: step.To}}
	}
	return nil
}

// Reference is the audio side is compared with: its @media.expect, else
// what its peer plays, else, on the primary side, the single-file play.
func Reference(mc *types.MediaConfig, side VerifySide) string {
	if f := mc.ExpectFiles[side.Name]; f != "" {
		return f
	}
	if f := mc.PlayFiles[side.Peer]; f != "" {
		return f
	}
	if side.Primary {
		return mc.PlayFile
	}
	return ""
}
