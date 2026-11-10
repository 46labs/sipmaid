package runner

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/endpoint"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// takingMock counts the continuity windows taken from it.
type takingMock struct {
	*endpoint.Mock
	takes int
}

func (m *takingMock) TakeContinuity() (mediapkg.ContinuityWindow, bool) {
	m.takes++
	return mediapkg.ContinuityWindow{Pairs: 10 * m.takes}, true
}

// TestTakeContinuity: a step takes each participant's window once, however
// many of its assertions read it, and only on the participants it names.
func TestTakeContinuity(t *testing.T) {
	t.Parallel()

	uac, uas := &takingMock{Mock: endpoint.NewMock("UAC")}, &takingMock{Mock: endpoint.NewMock("UAS")}
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, variables.New())
	step := types.Step{Type: types.StepTypeMedia, From: "UAC", To: "UAS", Media: &types.MediaConfig{Assertions: []types.MediaAssertRule{
		{Participant: "UAC", Checks: []string{"rtp_continuous"}},
		{Participant: "UAC", Properties: map[string]string{"rtp_continuous": "100ms"}},
		{Participant: "UAS", Checks: []string{"bidirectional"}},
	}}}
	r.takeContinuity(step)
	assert.Equal(t, 1, uac.takes)
	assert.Zero(t, uas.takes)
	assert.Equal(t, 10, r.getCollectorStats("UAC").Continuity.Pairs)
	assert.Nil(t, r.getCollectorStats("UAS").Continuity)
}
