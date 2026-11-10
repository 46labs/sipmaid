package runner

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/endpoint"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// TestEvaluateRURI: a controlled sender's last sent Request-URI, else the
// controlled receiver's last received, and none on a response.
func TestEvaluateRURI(t *testing.T) {
	t.Parallel()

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
	t.Parallel()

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
	t.Parallel()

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
	t.Parallel()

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
	t.Parallel()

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

// countingPlayer counts plays and keeps the last playback; each returns at
// once, as a finished file does.
type countingPlayer struct {
	*endpoint.Mock
	plays atomic.Int32
	last  audio.Playback
}

func (c *countingPlayer) PlayAudio(_ context.Context, _ string, p audio.Playback) error {
	c.plays.Add(1)
	c.last = p
	return nil
}

// The repeats are one endpoint playback, with the step's count and gap, or
// the default gap.
func TestPlayCountIsOnePlayback(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		gap  string
		want time.Duration
	}{
		{"", playGap},
		{"0s", 0},
		{"250ms", 250 * time.Millisecond},
	} {
		uac := &countingPlayer{Mock: endpoint.NewMock("UAC")}
		r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": uac, "UAS": endpoint.NewMock("UAS")}, variables.New())
		step := types.Step{From: "UAC", To: "UAS", Type: types.StepTypeMedia, Media: &types.MediaConfig{
			Direction: types.MediaDirectionSendRecv, Duration: time.Millisecond, PlayCount: 5, PlayGap: tc.gap,
			PlayFiles: map[string]string{"UAC": "../../audio/tone-440.wav"},
		}}
		sr := r.executeMedia(context.Background(), step, time.Now())
		require.NoError(t, sr.Error)
		assert.Equal(t, int32(1), uac.plays.Load(), "gap %q", tc.gap)
		assert.Equal(t, audio.Playback{Count: 5, Gap: tc.want}, uac.last, "gap %q", tc.gap)
	}
}

// settlingEndpoint commits its codecs only once settled, as a delayed offer's
// ACK does.
type settlingEndpoint struct {
	*endpoint.Mock
	settled bool
}

func (e *settlingEndpoint) CommittedCodecs() []mediapkg.CodecPT {
	if !e.settled {
		return nil
	}
	return []mediapkg.CodecPT{{Name: "PCMU", PayloadType: 0}, {Name: "CN", PayloadType: 98}}
}

// A dynamic CN that arrived before the codecs settled counts as CN in the
// step's stats, not audio.
func TestCollectorStatsTakeSettledPayloadTypes(t *testing.T) {
	t.Parallel()

	uac := &settlingEndpoint{Mock: endpoint.NewMock("UAC")}
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": uac}, variables.New())
	c := mediapkg.New("UAC")
	setPayloadTypes(c, uac)
	r.lastMediaCollectors = map[string]*mediapkg.Collector{"UAC": c}
	c.OnRTPRead(&rtp.Packet{Header: rtp.Header{PayloadType: 98}, Payload: []byte{0x40}}, time.Now())
	uac.settled = true
	stats := r.getCollectorStats("UAC")
	assert.Equal(t, 1, stats.CNRecv)
	assert.Zero(t, stats.AudioRecv)
	assert.True(t, stats.CNDetected)
}
