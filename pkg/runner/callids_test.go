package runner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/report"
)

// dialogsEndpoint is a Mock with a dialog manager.
type dialogsEndpoint struct {
	*endpoint.Mock
	dm *dialog.Manager
}

func (e dialogsEndpoint) DialogManager() *dialog.Manager { return e.dm }

// TestCallIDs: the report lists the dialogs a participant signaled on; one
// that never left its initial phase never went on the wire.
func TestCallIDs(t *testing.T) {
	t.Parallel()

	dm := dialog.NewManager()
	dm.Set("unused")
	dm.Set("call")
	require.NoError(t, dm.Get("call").Transition(dialog.EventInviteSent))
	dm.Set("challenged")
	require.NoError(t, dm.Get("challenged").Transition(dialog.EventInviteSent))
	require.NoError(t, dm.Get("challenged").Transition(dialog.EventChallenged))
	require.Equal(t, dialog.PhaseInit, dm.Get("challenged").CurrentPhase())
	r := &Runner{endpoints: map[string]endpoint.Endpoint{"UAC": dialogsEndpoint{endpoint.NewMock("UAC"), dm}}}
	assert.Equal(t, []report.CallID{
		{Participant: "UAC", Dialog: "call", CallID: dm.Get("call").Identity().CallID},
		{Participant: "UAC", Dialog: "challenged", CallID: dm.Get("challenged").Identity().CallID},
	}, r.callIDs(), "a challenged INVITE went on the wire though its dialog is back at init")
}
