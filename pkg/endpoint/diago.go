package endpoint

import (
	"context"
	"fmt"
	"time"

	"github.com/sipmaid/sipmaid/pkg/types"
)

// Diago is a real SIP endpoint backed by the sipgo/diago library.
// This is a stub implementation; the real SIP logic will be added in Task 8.
type Diago struct {
	name           string
	targetResolver func(string) string
}

// NewDiago creates a new Diago endpoint with the given name.
func NewDiago(name string) *Diago {
	return &Diago{name: name}
}

// SetTargetResolver sets a function the runner uses to resolve participant
// names to SIP addresses (e.g., "UAS" -> "127.0.0.1:5061").
func (d *Diago) SetTargetResolver(resolver func(string) string) {
	d.targetResolver = resolver
}

// Name returns the endpoint name.
func (d *Diago) Name() string {
	return d.name
}

// Start initializes the SIP endpoint. Not yet implemented.
func (d *Diago) Start(_ context.Context, _ types.Participant) error {
	return fmt.Errorf("diago endpoint %q: Start not yet implemented", d.name)
}

// Send transmits a SIP message. Not yet implemented.
func (d *Diago) Send(_ context.Context, _ types.Step) error {
	return fmt.Errorf("diago endpoint %q: Send not yet implemented", d.name)
}

// Expect waits for an incoming SIP message. Not yet implemented.
func (d *Diago) Expect(_ context.Context, _ types.Step, _ time.Duration) (types.Step, error) {
	return types.Step{}, fmt.Errorf("diago endpoint %q: Expect not yet implemented", d.name)
}

// PlayAudio sends an audio file as RTP. Not yet implemented.
func (d *Diago) PlayAudio(_ context.Context, _ string) error {
	return fmt.Errorf("diago endpoint %q: PlayAudio not yet implemented", d.name)
}

// RecordAudio starts recording incoming RTP to a file. Not yet implemented.
func (d *Diago) RecordAudio(_ context.Context, _ string) error {
	return fmt.Errorf("diago endpoint %q: RecordAudio not yet implemented", d.name)
}

// StopRecording stops an active recording and returns the file path. Not yet implemented.
func (d *Diago) StopRecording() (string, error) {
	return "", fmt.Errorf("diago endpoint %q: StopRecording not yet implemented", d.name)
}

// Stop shuts down the SIP endpoint. Not yet implemented.
func (d *Diago) Stop() error {
	return fmt.Errorf("diago endpoint %q: Stop not yet implemented", d.name)
}
