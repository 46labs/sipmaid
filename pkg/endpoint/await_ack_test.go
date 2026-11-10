package endpoint

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAwaitAck: the wait ends when its own ACK is handled, not another's,
// and fails once ctx ends.
func TestAwaitAck(t *testing.T) {
	t.Parallel()

	c := &call{}
	key := RequestCopy{Branch: "z9hG4bK-ack", CSeq: 2, Method: "ACK"}
	ended, cancel := context.WithCancel(context.Background())
	cancel()

	c.ackHandled(RequestCopy{Branch: "z9hG4bK-other", CSeq: 1, Method: "ACK"})
	err := c.awaitAck(ended, key)
	require.ErrorIs(t, err, context.Canceled, "another ACK does not end the wait")
	assert.Contains(t, err.Error(), "z9hG4bK-ack")

	done := make(chan error, 1)
	go func() { done <- c.awaitAck(context.Background(), key) }()
	c.ackHandled(key)
	require.NoError(t, <-done)
	require.NoError(t, c.awaitAck(ended, key), "an ACK handled earlier")
}
