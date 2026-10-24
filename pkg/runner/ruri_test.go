package runner

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// TestEvaluateRURI: a controlled sender's last sent Request-URI, else the
// controlled receiver's last received, and none on a response.
func TestEvaluateRURI(t *testing.T) {
	uac, uas := endpoint.NewMock("UAC"), endpoint.NewMock("UAS")
	uac.SetLastRequestURI(true, "sip:target@dut")
	uas.SetLastRequestURI(false, "sip:+18005551234@uas")
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, variables.New())
	rule := func(op types.AssertOp, v string) types.AssertRule {
		return types.AssertRule{Domain: types.AssertRURI, Subject: "Request-URI", Operator: op, Value: v}
	}
	tests := []struct {
		name string
		step types.Step
		rule types.AssertRule
		pass bool
	}{
		{"received at a controlled receiver", types.Step{From: "DUT", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}, rule(types.AssertEquals, "sip:+18005551234@uas"), true},
		{"wrong value fails", types.Step{From: "DUT", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}, rule(types.AssertContains, "anonymous"), false},
		{"sent toward the DUT", types.Step{From: "UAC", To: "DUT", Method: "INVITE", Type: types.StepTypeSend}, rule(types.AssertEquals, "sip:target@dut"), true},
		{"both controlled reads the sender", types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}, rule(types.AssertEquals, "sip:target@dut"), true},
		{"a response has none", types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}, rule(types.AssertPresent, ""), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.pass, r.evaluateRURI(tc.step, tc.rule).Passed)
		})
	}
}

// TestEvaluateReason: a controlled receiver's last received reason phrase,
// else the controlled sender's last sent, and none on a request.
func TestEvaluateReason(t *testing.T) {
	uac, uas := endpoint.NewMock("UAC"), endpoint.NewMock("UAS")
	uac.SetLastReason(false, "Network Blocked")
	uas.SetLastReason(true, "Busy Here")
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, variables.New())
	rule := func(op types.AssertOp, v string) types.AssertRule {
		return types.AssertRule{Domain: types.AssertReason, Subject: types.ReasonPhrase, Operator: op, Value: v}
	}
	tests := []struct {
		name string
		step types.Step
		rule types.AssertRule
		pass bool
	}{
		{"received at a controlled receiver", types.Step{From: "DUT", To: "UAC", StatusCode: 603, Type: types.StepTypeResponse}, rule(types.AssertEquals, "Network Blocked"), true},
		{"wrong value fails", types.Step{From: "DUT", To: "UAC", StatusCode: 603, Type: types.StepTypeResponse}, rule(types.AssertEquals, "Decline"), false},
		{"sent toward the DUT", types.Step{From: "UAS", To: "DUT", StatusCode: 486, Type: types.StepTypeResponse}, rule(types.AssertContains, "Busy"), true},
		{"a request has none", types.Step{From: "UAC", To: "DUT", Method: "INVITE", Type: types.StepTypeSend}, rule(types.AssertContains, ""), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.pass, r.evaluateReason(tc.step, tc.rule).Passed)
		})
	}
}

// TestMediaParticipantsUnscopedBoth: an unscoped `both` (no Note, no active
// dialog) resolves RTP-reading properties as their evaluation does, so the
// collectors attach; plain checks keep the scoped resolution.
func TestMediaParticipantsUnscopedBoth(t *testing.T) {
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": endpoint.NewMock("UAC"), "UAS": endpoint.NewMock("UAS")}, variables.New())
	step := func(ma types.MediaAssertRule) types.Step {
		return types.Step{Type: types.StepTypeMedia, Media: &types.MediaConfig{Assertions: []types.MediaAssertRule{ma}}}
	}
	got := r.mediaParticipants(step(types.MediaAssertRule{Participant: "both", Properties: map[string]string{"rtp_codec": "PCMA"}}))
	assert.ElementsMatch(t, []string{"UAC", "UAS"}, got)
	assert.Empty(t, r.mediaParticipants(step(types.MediaAssertRule{Participant: "both", Checks: []string{"bidirectional"}})))
}

// stalledMedia never finishes its media handshake.
type stalledMedia struct{ *endpoint.Mock }

func (stalledMedia) AwaitMedia(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

// TestUnscopedRTPAssertionAwaitsTargets: an unscoped `both rtp_codec` step
// waits for every endpoint it resolves to, bounded by the step timeout.
func TestUnscopedRTPAssertionAwaitsTargets(t *testing.T) {
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{
		"UAC": stalledMedia{endpoint.NewMock("UAC")}, "UAS": stalledMedia{endpoint.NewMock("UAS")},
	}, variables.New())
	step := types.Step{Type: types.StepTypeMedia, Timeout: 50 * time.Millisecond, Media: &types.MediaConfig{
		Assertions: []types.MediaAssertRule{{Participant: "both", Properties: map[string]string{"rtp_codec": "PCMA"}}},
	}}
	sr := r.executeMedia(context.Background(), step, time.Now())
	require.Error(t, sr.Error)
	assert.Contains(t, sr.Error.Error(), "media on")
}

// mismatchRecorder records a tone the peer did not play.
type mismatchRecorder struct {
	*endpoint.Mock
	dir string
}

func (m mismatchRecorder) StopRecording() (string, error) {
	b, err := os.ReadFile("../../audio/tone-880.wav")
	if err != nil {
		return "", err
	}
	p := filepath.Join(m.dir, m.Name()+".wav")
	return p, os.WriteFile(p, b, 0o644)
}

func (mismatchRecorder) NegotiatedCodec() string { return "PCMU" }

// TestRTPReadingRecordingIsNotVerified: the recording an rtp_codec assertion
// starts only drives the RTP read path; without @media.verify no audio is
// compared, whatever the participants play.
func TestRTPReadingRecordingIsNotVerified(t *testing.T) {
	dir := t.TempDir()
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{
		"UAC": mismatchRecorder{endpoint.NewMock("UAC"), dir}, "UAS": mismatchRecorder{endpoint.NewMock("UAS"), dir},
	}, variables.New())
	step := types.Step{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Timeout: time.Second, Media: &types.MediaConfig{
		PlayFiles:  map[string]string{"UAC": "../../audio/tone-440.wav", "UAS": "../../audio/tone-440.wav"},
		Assertions: []types.MediaAssertRule{{Participant: "both", Properties: map[string]string{"rtp_codec": "PCMU"}}},
	}}
	sr := r.executeMedia(context.Background(), step, time.Now())
	if sr.Error != nil {
		assert.NotContains(t, sr.Error.Error(), "audio match")
	}
	assert.Zero(t, sr.AudioScore, "no audio comparison ran")
}

// countingPlayer counts plays; each returns at once, as a finished file does.
type countingPlayer struct {
	*endpoint.Mock
	plays atomic.Int32
}

func (c *countingPlayer) PlayAudio(context.Context, string) error {
	c.plays.Add(1)
	return nil
}

// TestPlayCountStopsWithWindow: repeated plays end with the media window;
// none waits out its gap or starts after it closes.
func TestPlayCountStopsWithWindow(t *testing.T) {
	gap := playGap
	playGap = 10 * time.Second
	t.Cleanup(func() { playGap = gap })
	uac := &countingPlayer{Mock: endpoint.NewMock("UAC")}
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": uac, "UAS": endpoint.NewMock("UAS")}, variables.New())
	step := types.Step{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{
		Direction: types.MediaDirectionSendRecv, Duration: time.Millisecond, PlayCount: 5,
		PlayFiles: map[string]string{"UAC": "../../audio/tone-440.wav"},
	}}
	sr := r.executeMedia(context.Background(), step, time.Now())
	require.NoError(t, sr.Error)
	assert.Equal(t, int32(1), uac.plays.Load(), "the window closes in the first gap")
}
