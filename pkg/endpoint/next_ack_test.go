package endpoint

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestCallNextAck: a wait returns once an ACK is handled after it was
// taken; one handled before it does not count.
func TestCallNextAck(t *testing.T) {
	t.Parallel()
	c := newCall()
	c.noteAck() // before the snapshot: not the one awaited

	wait := c.nextAck()
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := wait(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait before the ACK = %v, want deadline exceeded", err)
	}

	done := make(chan error, 1)
	go func() { done <- wait(context.Background()) }()
	c.noteAck()
	if err := <-done; err != nil {
		t.Fatalf("wait after the ACK = %v", err)
	}
	// Spent waits stay satisfied.
	if err := wait(context.Background()); err != nil {
		t.Fatalf("second wait = %v", err)
	}
}
