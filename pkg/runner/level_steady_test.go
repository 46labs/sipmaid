package runner

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/endpoint"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// TestLevelSteadyProperty: level_steady is judged from the step's collector
// and read from received RTP, so a step asserting only it gets a reader.
func TestLevelSteadyProperty(t *testing.T) {
	t.Parallel()
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": endpoint.NewMock("UAC")}, variables.New())
	c := mediapkg.New("UAC")
	c.Start()
	now := time.Now()
	frame := func(level byte) []byte {
		p := make([]byte, 160)
		for i := range p {
			p[i] = level ^ byte(i%2)*0x80 // a square wave on µ-law: one level per frame
		}
		return p
	}
	for i, level := range []byte{0x20, 0x20, 0x30, 0x20} {
		c.OnRTPRead(&rtp.Packet{Header: rtp.Header{PayloadType: 0, SSRC: 9, SequenceNumber: uint16(50 + i)}, Payload: frame(level)}, now.Add(time.Duration(i)*20*time.Millisecond)) //nolint:gosec // four packets
	}
	r.lastMediaCollectors = map[string]*mediapkg.Collector{"UAC": c}

	res := r.evaluateMediaPropertyForEndpoint("UAC", "level_steady", "0.2dB")
	assert.False(t, res.Passed)
	require.NotEmpty(t, res.Error)
	assert.Contains(t, res.Error, "seq 52 ssrc 9")
	assert.True(t, r.evaluateMediaPropertyForEndpoint("UAC", "level_steady", "20dB").Passed)

	assert.True(t, rtpProperty(types.MediaAssertRule{Participant: "UAC", Properties: map[string]string{"level_steady": "0.2dB"}}))
}

// slowMedia is a mock whose media becomes ready after delay, as an ICE leg
// connecting, and then receives a steady tone.
type slowMedia struct {
	*endpoint.Mock
	delay time.Duration
	mu    sync.Mutex
	obs   endpoint.RTPObserver
}

func (m *slowMedia) SetRTPObserver(o endpoint.RTPObserver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.obs = o
}

func (m *slowMedia) AwaitMedia(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(m.delay):
	}
	m.mu.Lock()
	obs := m.obs
	m.mu.Unlock()
	payload := make([]byte, 160)
	for i := range payload {
		payload[i] = 0x20 ^ byte(i%2)*0x80
	}
	// The tone arrives once the leg is up, after the wait returns.
	go func() {
		time.Sleep(20 * time.Millisecond)
		for i := range 5 {
			obs.OnRTPRead(&rtp.Packet{Header: rtp.Header{PayloadType: 0, SSRC: 3, SequenceNumber: uint16(i)}, Payload: payload}, time.Now()) //nolint:gosec // five packets
		}
	}()
	return nil
}

// TestLevelWindowAfterMediaReady: the first-200 ms window starts once the
// step's media is ready, so a leg that takes longer than the window to
// connect is still judged on the audio it then receives.
func TestLevelWindowAfterMediaReady(t *testing.T) {
	t.Parallel()
	uac := &slowMedia{Mock: endpoint.NewMock("UAC"), delay: 250 * time.Millisecond}
	td := &types.TestDefinition{Name: "slow-media", Steps: []types.Step{{
		Type: types.StepTypeMedia, From: "UAC", To: "UAS",
		Media: &types.MediaConfig{Direction: types.MediaDirectionSendRecv, Duration: 100 * time.Millisecond, Assertions: []types.MediaAssertRule{
			{Participant: "UAC", Properties: map[string]string{"level_steady": "0.2dB"}},
		}},
	}}}
	r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": endpoint.NewMock("UAS")}, variables.New())
	res := r.Run(context.Background())
	got := make([]string, 0, len(res.Assertions))
	for _, a := range res.Assertions {
		got = append(got, a.Result.Actual+" "+a.Result.Error)
	}
	require.NotEmpty(t, got)
	assert.True(t, res.Passed, strings.Join(got, "; "))
	assert.Contains(t, strings.Join(got, "; "), "packets=5")
}

// TestLevelWindowPerLeg: a slow leg in the step does not move the window of a
// leg whose media was ready first.
func TestLevelWindowPerLeg(t *testing.T) {
	t.Parallel()
	fast := &slowMedia{Mock: endpoint.NewMock("UAC")}
	slow := &slowMedia{Mock: endpoint.NewMock("UAS"), delay: 250 * time.Millisecond}
	td := &types.TestDefinition{Name: "slow-leg", Steps: []types.Step{{
		Type: types.StepTypeMedia, From: "UAC", To: "UAS",
		Media: &types.MediaConfig{Direction: types.MediaDirectionSendRecv, Duration: 100 * time.Millisecond, Assertions: []types.MediaAssertRule{
			{Participant: "UAC", Properties: map[string]string{"level_steady": "0.2dB"}},
			{Participant: "UAS", Properties: map[string]string{"level_steady": "0.2dB"}},
		}},
	}}}
	res := New(td, map[string]endpoint.Endpoint{"UAC": fast, "UAS": slow}, variables.New()).Run(context.Background())
	got := make([]string, 0, len(res.Assertions))
	for _, a := range res.Assertions {
		got = append(got, a.Result.Actual+" "+a.Result.Error)
	}
	assert.True(t, res.Passed, strings.Join(got, "; "))
}
