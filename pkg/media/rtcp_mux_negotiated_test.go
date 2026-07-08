package media_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/media"
)

// rtcp_mux_negotiated is the cluster-5 #7 (scoped) check. It is an
// SDP-echo smoke test: it does NOT prove wire-side mux honoring
// because diago v0.28.0 drops RTCP arriving on the RTP socket. Plan
// documents the deferred wire-validation gap. These tests pin the
// pass/fail logic.
//
// v0.1.24: the `rtcp_recv > 0` gate was dropped. The check is now
// purely "SDP echo." rtcp_recv is still surfaced in Actual for
// diagnostics but does not affect Pass/Fail.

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
