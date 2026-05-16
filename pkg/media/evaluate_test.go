package media_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
)

func makeStats(participant string) media.Stats {
	return media.Stats{
		Participant: participant,
		SSRCRecv:    []uint32{0xABCD1234},
		SSRCSent:    []uint32{0x12345678},
		PacketsRecv: 100,
		PacketsSent: 100,
		RTCPRecv:    5,
		RTCPSent:    5,
		EnergyRecv:  50.0,
		EnergySent:  50.0,
		CNDetected:  false,
		Clipping:    false,
	}
}

// --- ssrc_stable ---

func TestEvaluate_SSRCStable_Pass(t *testing.T) {
	stats := makeStats("alice")
	stats.SSRCRecv = []uint32{0x1111}
	r := media.EvaluateCheck("ssrc_stable", stats)
	assert.True(t, r.Passed)
	assert.Empty(t, r.Error)
}

func TestEvaluate_SSRCStable_Fail_Multiple(t *testing.T) {
	stats := makeStats("alice")
	stats.SSRCRecv = []uint32{0x1111, 0x2222}
	r := media.EvaluateCheck("ssrc_stable", stats)
	assert.False(t, r.Passed)
	assert.Empty(t, r.Error)
}

func TestEvaluate_SSRCStable_Fail_None(t *testing.T) {
	stats := makeStats("alice")
	stats.SSRCRecv = nil
	r := media.EvaluateCheck("ssrc_stable", stats)
	assert.False(t, r.Passed)
}

// --- ssrc_nonzero ---

func TestEvaluate_SSRCNonzero_Pass(t *testing.T) {
	stats := makeStats("alice")
	stats.SSRCRecv = []uint32{0x1234}
	stats.SSRCSent = []uint32{0x5678}
	r := media.EvaluateCheck("ssrc_nonzero", stats)
	assert.True(t, r.Passed)
}

func TestEvaluate_SSRCNonzero_Fail_RecvZero(t *testing.T) {
	stats := makeStats("alice")
	stats.SSRCRecv = []uint32{0}
	r := media.EvaluateCheck("ssrc_nonzero", stats)
	assert.False(t, r.Passed)
}

func TestEvaluate_SSRCNonzero_Fail_SentZero(t *testing.T) {
	stats := makeStats("alice")
	stats.SSRCSent = []uint32{0}
	r := media.EvaluateCheck("ssrc_nonzero", stats)
	assert.False(t, r.Passed)
}

func TestEvaluate_SSRCNonzero_Pass_Empty(t *testing.T) {
	// No SSRCs at all: vacuously all non-zero (pass).
	stats := makeStats("alice")
	stats.SSRCRecv = nil
	stats.SSRCSent = nil
	r := media.EvaluateCheck("ssrc_nonzero", stats)
	assert.True(t, r.Passed)
}

// --- bidirectional ---

func TestEvaluate_Bidirectional_Pass(t *testing.T) {
	stats := makeStats("alice")
	r := media.EvaluateCheck("bidirectional", stats)
	assert.True(t, r.Passed)
}

func TestEvaluate_Bidirectional_Fail_NoRecv(t *testing.T) {
	stats := makeStats("alice")
	stats.PacketsRecv = 0
	stats.EnergyRecv = 0
	r := media.EvaluateCheck("bidirectional", stats)
	assert.False(t, r.Passed)
}

func TestEvaluate_Bidirectional_Fail_NoSent(t *testing.T) {
	stats := makeStats("alice")
	stats.PacketsSent = 0
	stats.EnergySent = 0
	r := media.EvaluateCheck("bidirectional", stats)
	assert.False(t, r.Passed)
}

func TestEvaluate_Bidirectional_Fail_LowEnergyRecv(t *testing.T) {
	stats := makeStats("alice")
	stats.EnergyRecv = 5.0 // below threshold of 10.0
	r := media.EvaluateCheck("bidirectional", stats)
	assert.False(t, r.Passed)
}

func TestEvaluate_Bidirectional_Fail_LowEnergySent(t *testing.T) {
	stats := makeStats("alice")
	stats.EnergySent = 5.0 // below threshold of 10.0
	r := media.EvaluateCheck("bidirectional", stats)
	assert.False(t, r.Passed)
}

// --- no_clipping ---

func TestEvaluate_NoClipping_Pass(t *testing.T) {
	stats := makeStats("alice")
	stats.Clipping = false
	r := media.EvaluateCheck("no_clipping", stats)
	assert.True(t, r.Passed)
}

func TestEvaluate_NoClipping_Fail(t *testing.T) {
	stats := makeStats("alice")
	stats.Clipping = true
	r := media.EvaluateCheck("no_clipping", stats)
	assert.False(t, r.Passed)
}

// --- rtcp_present ---

func TestEvaluate_RTCPPresent_Pass(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPRecv = 3
	r := media.EvaluateCheck("rtcp_present", stats)
	assert.True(t, r.Passed)
}

func TestEvaluate_RTCPPresent_Fail(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPRecv = 0
	r := media.EvaluateCheck("rtcp_present", stats)
	assert.False(t, r.Passed)
}

// --- rtcp_generated ---

func TestEvaluate_RTCPGenerated_Pass(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPSent = 2
	r := media.EvaluateCheck("rtcp_generated", stats)
	assert.True(t, r.Passed)
}

func TestEvaluate_RTCPGenerated_Fail(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPSent = 0
	r := media.EvaluateCheck("rtcp_generated", stats)
	assert.False(t, r.Passed)
}

// --- cn_present ---

func TestEvaluate_CNPresent_Pass(t *testing.T) {
	stats := makeStats("alice")
	stats.CNDetected = true
	r := media.EvaluateCheck("cn_present", stats)
	assert.True(t, r.Passed)
}

func TestEvaluate_CNPresent_Fail(t *testing.T) {
	stats := makeStats("alice")
	stats.CNDetected = false
	r := media.EvaluateCheck("cn_present", stats)
	assert.False(t, r.Passed)
}

// --- rtcp_passthrough (cross-leg) ---

func TestEvaluate_RTCPPassthrough_HardFail(t *testing.T) {
	stats := makeStats("alice")
	r := media.EvaluateCheck("rtcp_passthrough", stats)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "not yet implemented")
}

func TestIsCrossLegCheck_True(t *testing.T) {
	assert.True(t, media.IsCrossLegCheck("rtcp_passthrough"))
}

func TestIsCrossLegCheck_False(t *testing.T) {
	assert.False(t, media.IsCrossLegCheck("ssrc_stable"))
	assert.False(t, media.IsCrossLegCheck("bidirectional"))
	assert.False(t, media.IsCrossLegCheck("no_clipping"))
}

// --- unknown check ---

func TestEvaluate_Unknown_HardFail(t *testing.T) {
	stats := makeStats("alice")
	r := media.EvaluateCheck("totally_unknown_check", stats)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "unknown media check")
}

// --- Rule field ---

func TestEvaluate_ResultRule(t *testing.T) {
	stats := makeStats("alice")
	r := media.EvaluateCheck("ssrc_stable", stats)
	assert.Equal(t, types.AssertMedia, r.Rule.Domain)
	assert.Equal(t, types.AssertPresent, r.Rule.Operator)
	assert.Equal(t, "ssrc_stable", r.Rule.Subject)
}
