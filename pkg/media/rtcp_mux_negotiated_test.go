package media_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/media"
)

// rtcp_mux_negotiated reads the SDP only; rtcp_mux adds the wire proof,
// RTCP that arrived on the RTP port.

func makeMuxStats() media.Stats {
	return media.Stats{
		Participant:      "alice",
		LocalSDPRTCPMux:  true,
		RemoteSDPRTCPMux: true,
		RTCPRecv:         media.RTCPTypeCounts{SR: 3},
	}
}

func TestEvaluate_RTCPMuxNegotiated_Pass(t *testing.T) {
	t.Parallel()
	r := media.EvaluateCheck("rtcp_mux_negotiated", makeMuxStats())
	assert.True(t, r.Passed)
	assert.Contains(t, r.Actual, "local_offered=true")
	assert.Contains(t, r.Actual, "remote_answered=true")
	assert.Contains(t, r.Actual, "rtcp_recv=3")
}

func TestEvaluate_RTCPMuxNegotiated_Fail_LocalNotOffered(t *testing.T) {
	t.Parallel()
	stats := makeMuxStats()
	stats.LocalSDPRTCPMux = false
	r := media.EvaluateCheck("rtcp_mux_negotiated", stats)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Actual, "local_offered=false")
}

func TestEvaluate_RTCPMuxNegotiated_Fail_RemoteNotAnswered(t *testing.T) {
	t.Parallel()
	stats := makeMuxStats()
	stats.RemoteSDPRTCPMux = false
	r := media.EvaluateCheck("rtcp_mux_negotiated", stats)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Actual, "remote_answered=false")
}

// v0.1.24: with the RTCP-recv gate removed, the check must PASS on
// pure SDP echo even when RTCP never flowed. rtcp_recv=0 stays in
// Actual as diagnostic breadcrumb.
func TestEvaluate_RTCPMuxNegotiated_Pass_NoRTCP(t *testing.T) {
	t.Parallel()
	stats := makeMuxStats()
	stats.RTCPRecv = media.RTCPTypeCounts{}
	r := media.EvaluateCheck("rtcp_mux_negotiated", stats)
	assert.True(t, r.Passed,
		"SDP-echo-only semantics: rtcp_recv=0 must not fail the check")
	assert.Contains(t, r.Actual, "rtcp_recv=0",
		"rtcp_recv still reported for diagnostics")
}

func TestEvaluate_RTCPMux(t *testing.T) {
	tests := []struct {
		name   string
		local  bool
		remote bool
		onRTP  int64
		pass   bool
	}{
		{"muxed on the wire", true, true, 2, true},
		{"negotiated but none on the rtp port", true, true, 0, false},
		{"local sdp lacks it", false, true, 2, false},
		{"remote sdp lacks it", true, false, 2, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := media.EvaluateCheck("rtcp_mux", media.Stats{LocalSDPRTCPMux: tt.local, RemoteSDPRTCPMux: tt.remote, RTCPOnRTPPort: tt.onRTP})
			assert.Equal(t, tt.pass, r.Passed, r.Actual)
		})
	}
}
