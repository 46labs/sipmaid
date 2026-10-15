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
		RTCPRecv:    media.RTCPTypeCounts{SR: 3, RR: 2},
		RTCPSent:    media.RTCPTypeCounts{SR: 5},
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
	stats.RTCPRecv = media.RTCPTypeCounts{SR: 2, RR: 1}
	r := media.EvaluateCheck("rtcp_present", stats)
	assert.True(t, r.Passed)
}

func TestEvaluate_RTCPPresent_Fail(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPRecv = media.RTCPTypeCounts{}
	r := media.EvaluateCheck("rtcp_present", stats)
	assert.False(t, r.Passed)
}

// --- rtcp_generated ---

func TestEvaluate_RTCPGenerated_Pass(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPSent = media.RTCPTypeCounts{SR: 2}
	r := media.EvaluateCheck("rtcp_generated", stats)
	assert.True(t, r.Passed)
}

func TestEvaluate_RTCPGenerated_Fail(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPSent = media.RTCPTypeCounts{}
	r := media.EvaluateCheck("rtcp_generated", stats)
	assert.False(t, r.Passed)
}

// --- per-type RTCP checks (cluster 5 #1) ---

func TestEvaluate_RTCPSRPresent(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPRecv = media.RTCPTypeCounts{SR: 1}
	assert.True(t, media.EvaluateCheck("rtcp_sr_present", stats).Passed)
	stats.RTCPRecv = media.RTCPTypeCounts{RR: 1}
	assert.False(t, media.EvaluateCheck("rtcp_sr_present", stats).Passed)
}

func TestEvaluate_RTCPRRPresent(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPRecv = media.RTCPTypeCounts{RR: 1}
	assert.True(t, media.EvaluateCheck("rtcp_rr_present", stats).Passed)
	stats.RTCPRecv = media.RTCPTypeCounts{SR: 1}
	assert.False(t, media.EvaluateCheck("rtcp_rr_present", stats).Passed)
}

func TestEvaluate_RTCPPLIPresent(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPRecv = media.RTCPTypeCounts{PLI: 1}
	assert.True(t, media.EvaluateCheck("rtcp_pli_present", stats).Passed)
	stats.RTCPRecv = media.RTCPTypeCounts{}
	assert.False(t, media.EvaluateCheck("rtcp_pli_present", stats).Passed)
}

func TestEvaluate_RTCPFIRPresent(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPRecv = media.RTCPTypeCounts{FIR: 1}
	assert.True(t, media.EvaluateCheck("rtcp_fir_present", stats).Passed)
	stats.RTCPRecv = media.RTCPTypeCounts{}
	assert.False(t, media.EvaluateCheck("rtcp_fir_present", stats).Passed)
}

func TestEvaluate_RTCPNACKPresent(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPRecv = media.RTCPTypeCounts{NACK: 1}
	assert.True(t, media.EvaluateCheck("rtcp_nack_present", stats).Passed)
	stats.RTCPRecv = media.RTCPTypeCounts{}
	assert.False(t, media.EvaluateCheck("rtcp_nack_present", stats).Passed)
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

// --- cn_generated ---

func TestEvaluate_CNGenerated_Pass(t *testing.T) {
	stats := makeStats("alice")
	stats.CNSent = true
	r := media.EvaluateCheck("cn_generated", stats)
	assert.True(t, r.Passed)
	assert.Contains(t, r.Actual, "cn_sent=true")
}

func TestEvaluate_CNGenerated_Fail(t *testing.T) {
	stats := makeStats("alice")
	stats.CNSent = false
	r := media.EvaluateCheck("cn_generated", stats)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Actual, "cn_sent=false")
}

// --- dtmf_telephone_event ---

func TestEvaluate_DTMF_Pass(t *testing.T) {
	stats := makeStats("alice")
	stats.DTMFEvents = []media.DTMFEvent{{Event: 5, Duration: 160, EndOfEvent: true}}
	r := media.EvaluateCheck("dtmf_telephone_event", stats)
	assert.True(t, r.Passed)
	assert.Contains(t, r.Actual, "dtmf_event_count=1")
}

func TestEvaluate_DTMF_Fail_NoEvents(t *testing.T) {
	stats := makeStats("alice")
	stats.DTMFEvents = nil
	r := media.EvaluateCheck("dtmf_telephone_event", stats)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Actual, "dtmf_event_count=0")
}

func TestEvaluate_DTMF_Fail_EmptySlice(t *testing.T) {
	// Empty slice and nil slice must produce identical failures.
	// Pins the contract that the check is "len() > 0", not "!= nil".
	// Codex round 6 F7.
	stats := makeStats("alice")
	stats.DTMFEvents = []media.DTMFEvent{}
	r := media.EvaluateCheck("dtmf_telephone_event", stats)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Actual, "dtmf_event_count=0")
}

func TestEvaluate_DTMF_Pass_MultipleEvents(t *testing.T) {
	stats := makeStats("alice")
	stats.DTMFEvents = []media.DTMFEvent{
		{Event: 1, Duration: 160, EndOfEvent: true},
		{Event: 2, Duration: 160, EndOfEvent: true},
		{Event: 3, Duration: 160, EndOfEvent: true},
	}
	r := media.EvaluateCheck("dtmf_telephone_event", stats)
	assert.True(t, r.Passed)
	assert.Contains(t, r.Actual, "dtmf_event_count=3")
}

// --- rtcp_passthrough (cross-leg) ---

func TestEvaluate_RTCPPassthrough_RoutedToCrossLeg(t *testing.T) {
	// Direct call to EvaluateCheck still returns a hard error so callers
	// know to use EvaluateCrossLegCheck.
	stats := makeStats("alice")
	r := media.EvaluateCheck("rtcp_passthrough", stats)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "EvaluateCrossLegCheck")
}

// blankStats returns a Stats with the bookkeeping fields used by the
// cross-leg matcher zeroed. The makeStats helper above seeds non-zero
// defaults useful for single-leg tests; cross-leg tests need full control.
func blankStats(name string) media.Stats {
	return media.Stats{
		Participant:     name,
		RTCPSourcesRecv: map[uint32]int{},
		RTCPSourcesSent: map[uint32]int{},
	}
}

func TestEvaluateCrossLeg_RTCPPassthrough_Pass(t *testing.T) {
	// Diago-realistic shape: only SR/RR appear in RTCPSent (the write
	// hook in diago v0.28.0 only constructs those). Inbound counters
	// may include feedback types from the SBC; the passthrough check
	// intentionally ignores them in matchRTCPPassthrough.
	a := blankStats("a")
	b := blankStats("b")
	const ssrcA = 0xAAAA0001
	const ssrcB = 0xBBBB0001
	// A→B: A sends 3 SR, B receives 3 SR from ssrcA + an unsolicited PLI
	// that we observe inbound but never tried to forward as sent.
	a.RTCPSent = media.RTCPTypeCounts{SR: 3}
	a.RTCPSourcesSent[ssrcA] = 3
	b.RTCPRecv = media.RTCPTypeCounts{SR: 3, PLI: 1}
	b.RTCPSourcesRecv[ssrcA] = 3
	// B→A: B sends 2 RR, A receives same from ssrcB.
	b.RTCPSent = media.RTCPTypeCounts{RR: 2}
	b.RTCPSourcesSent[ssrcB] = 2
	a.RTCPRecv = media.RTCPTypeCounts{RR: 2}
	a.RTCPSourcesRecv[ssrcB] = 2
	r := media.EvaluateCrossLegCheck("rtcp_passthrough", a, b)
	assert.True(t, r.Passed, "actual=%s error=%s", r.Actual, r.Error)
}

// TestEvaluateCrossLeg_RTCPPassthrough_IgnoresFeedbackOnReceive pins
// the diago-constraint invariant: inbound PLI/FIR/NACK present on one
// side but absent on the other (which is the always-true case under
// diago, since the write hook never fires for feedback) must NOT
// false-fail rtcp_passthrough. Only SR/RR are checked.
func TestEvaluateCrossLeg_RTCPPassthrough_IgnoresFeedbackOnReceive(t *testing.T) {
	a := blankStats("a")
	b := blankStats("b")
	a.RTCPSent = media.RTCPTypeCounts{SR: 2, RR: 1}
	a.RTCPSourcesSent[0xCAFE0001] = 3
	// B's inbound includes feedback the SBC forwarded that A never "sent" via diago.
	b.RTCPRecv = media.RTCPTypeCounts{SR: 2, RR: 1, PLI: 4, FIR: 1, NACK: 2}
	b.RTCPSourcesRecv[0xCAFE0001] = 3
	b.RTCPSourcesRecv[0xFEED0001] = 7 // feedback senders — unrelated to A's writeStats
	// Mirror direction clean.
	b.RTCPSent = media.RTCPTypeCounts{RR: 1}
	b.RTCPSourcesSent[0xBBBB0001] = 1
	a.RTCPRecv = media.RTCPTypeCounts{RR: 1}
	a.RTCPSourcesRecv[0xBBBB0001] = 1
	r := media.EvaluateCrossLegCheck("rtcp_passthrough", a, b)
	assert.True(t, r.Passed, "feedback-on-recv-only must not fail; actual=%s", r.Actual)
}

func TestEvaluateCrossLeg_RTCPPassthrough_ToleratesOnePeriodicPacket(t *testing.T) {
	// Periodic types (SR/RR/SDES) tolerate ±1 for the stop-window race.
	a := blankStats("a")
	b := blankStats("b")
	const ssrc = 0xCAFE0001
	a.RTCPSent = media.RTCPTypeCounts{SR: 4}
	a.RTCPSourcesSent[ssrc] = 4
	b.RTCPRecv = media.RTCPTypeCounts{SR: 3} // 1 lost to stop-window race
	b.RTCPSourcesRecv[ssrc] = 3
	// Mirror direction needs at least one observation to satisfy the
	// non-vacuous gate.
	b.RTCPSent = media.RTCPTypeCounts{RR: 1}
	b.RTCPSourcesSent[0xDEAD0001] = 1
	a.RTCPRecv = media.RTCPTypeCounts{RR: 1}
	a.RTCPSourcesRecv[0xDEAD0001] = 1
	r := media.EvaluateCrossLegCheck("rtcp_passthrough", a, b)
	assert.True(t, r.Passed, "actual=%s", r.Actual)
}

func TestEvaluateCrossLeg_RTCPPassthrough_FailOnCountMismatch(t *testing.T) {
	a := blankStats("a")
	b := blankStats("b")
	const ssrc = 0xFAB10001
	a.RTCPSent = media.RTCPTypeCounts{SR: 5}
	a.RTCPSourcesSent[ssrc] = 5
	b.RTCPRecv = media.RTCPTypeCounts{SR: 0} // SBC terminated, didn't forward
	b.RTCPSourcesRecv[ssrc] = 0
	r := media.EvaluateCrossLegCheck("rtcp_passthrough", a, b)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Actual, "SR sent=5 recv=0")
}

// TestEvaluateCrossLeg_RTCPPassthrough_FailWhenRecvExceedsSentTolerance
// exercises the `delta < 0 { delta = -delta }` branch in
// matchRTCPPassthrough — when B receives more than A sent (an injected
// extra from the SBC or off-path noise), the absolute-value normalize
// must still flag the mismatch.
func TestEvaluateCrossLeg_RTCPPassthrough_FailWhenRecvExceedsSentTolerance(t *testing.T) {
	a := blankStats("a")
	b := blankStats("b")
	const ssrc = 0xC011E001
	a.RTCPSent = media.RTCPTypeCounts{SR: 2}
	a.RTCPSourcesSent[ssrc] = 2
	b.RTCPRecv = media.RTCPTypeCounts{SR: 5} // 3 extra beyond ±1 tolerance
	b.RTCPSourcesRecv[ssrc] = 5
	// Mirror direction clean so the only failure is A→B count mismatch.
	b.RTCPSent = media.RTCPTypeCounts{RR: 1}
	b.RTCPSourcesSent[0xBBBB0001] = 1
	a.RTCPRecv = media.RTCPTypeCounts{RR: 1}
	a.RTCPSourcesRecv[0xBBBB0001] = 1
	r := media.EvaluateCrossLegCheck("rtcp_passthrough", a, b)
	assert.False(t, r.Passed, "recv>sent beyond tolerance must fail; actual=%s", r.Actual)
	assert.Contains(t, r.Actual, "SR sent=2 recv=5")
}

// TestEvaluateCrossLeg_RTCPPassthrough_FailOnlyBA exercises the B→A
// failure-detail branches (badBA + missingBA) that prior tests didn't
// reach — every prior failure case put the defect in the A→B
// direction. Asserts the Actual-string carries B→A-specific labels.
func TestEvaluateCrossLeg_RTCPPassthrough_FailOnlyBA(t *testing.T) {
	a := blankStats("a")
	b := blankStats("b")
	// A→B clean.
	a.RTCPSent = media.RTCPTypeCounts{SR: 1}
	a.RTCPSourcesSent[0xAAAA0001] = 1
	b.RTCPRecv = media.RTCPTypeCounts{SR: 1}
	b.RTCPSourcesRecv[0xAAAA0001] = 1
	// B→A: B sends SR from ssrcB1 but A only receives from a different
	// SSRC (continuity failure) AND count mismatch.
	b.RTCPSent = media.RTCPTypeCounts{SR: 4}
	b.RTCPSourcesSent[0xBBBB0001] = 4
	a.RTCPRecv = media.RTCPTypeCounts{SR: 0}
	a.RTCPSourcesRecv[0xC0DE0001] = 0
	r := media.EvaluateCrossLegCheck("rtcp_passthrough", a, b)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Actual, "B→A counts:", "B→A count mismatch detail must surface")
	assert.Contains(t, r.Actual, "B→A missing SSRCs in A.recv:", "B→A SSRC detail must surface")
}

func TestEvaluateCrossLeg_RTCPPassthrough_FailOnSSRCDiscontinuity(t *testing.T) {
	// Transcoding SBC: A sends RTCP from ssrcA, SBC terminates and
	// regenerates with ssrcSBC on the B leg. Counts may match but
	// the SSRC continuity gate must fail.
	a := blankStats("a")
	b := blankStats("b")
	a.RTCPSent = media.RTCPTypeCounts{SR: 3}
	a.RTCPSourcesSent[0xAAAA0001] = 3
	b.RTCPRecv = media.RTCPTypeCounts{SR: 3}
	b.RTCPSourcesRecv[0xC0DE0001] = 3 // different SSRC = SBC regenerated
	// Mirror direction set up cleanly so only the SSRC discontinuity fails.
	b.RTCPSent = media.RTCPTypeCounts{RR: 1}
	b.RTCPSourcesSent[0xBBBB0001] = 1
	a.RTCPRecv = media.RTCPTypeCounts{RR: 1}
	a.RTCPSourcesRecv[0xBBBB0001] = 1
	r := media.EvaluateCrossLegCheck("rtcp_passthrough", a, b)
	assert.False(t, r.Passed, "SSRC discontinuity must fail; actual=%s", r.Actual)
	assert.Contains(t, r.Actual, "missing SSRCs in B.recv: 0xAAAA0001")
}

func TestEvaluateCrossLeg_RTCPPassthrough_FailOnSilentPlane(t *testing.T) {
	// No RTCP either direction — must NOT vacuously pass.
	a := blankStats("a")
	b := blankStats("b")
	r := media.EvaluateCrossLegCheck("rtcp_passthrough", a, b)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Actual, "no observations")
}

func TestEvaluateCrossLeg_UnknownCheck(t *testing.T) {
	a := blankStats("a")
	b := blankStats("b")
	r := media.EvaluateCrossLegCheck("not_a_check", a, b)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "unknown cross-leg")
}

// --- rtcp_absent (single-leg) ---

func TestEvaluate_RTCPAbsent_Pass(t *testing.T) {
	// Trunk emits no RTCP — expected pattern for cert §11.3.6.4/.6.
	stats := makeStats("alice")
	stats.RTCPRecv = media.RTCPTypeCounts{}
	r := media.EvaluateCheck("rtcp_absent", stats)
	assert.True(t, r.Passed)
}

func TestEvaluate_RTCPAbsent_FailWhenRTCPArrives(t *testing.T) {
	stats := makeStats("alice")
	stats.RTCPRecv = media.RTCPTypeCounts{SR: 1}
	r := media.EvaluateCheck("rtcp_absent", stats)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Actual, "rtcp_recv_total=1")
}

// --- rtcp_terminated (cross-leg, cert §11.3.6.3/.5 transcoding=on) ---

func TestEvaluateCrossLeg_RTCPTerminated_Pass(t *testing.T) {
	// SBC terminates trunk RTCP (ssrcCarrier) and originates new RTCP
	// to Teams with a fresh SSRC (ssrcSBC). Counts present on both legs
	// but zero SSRC overlap.
	a := blankStats("a")
	b := blankStats("b")
	a.RTCPSent = media.RTCPTypeCounts{SR: 3}
	a.RTCPSourcesSent[0xCAFE0001] = 3 // carrier
	b.RTCPRecv = media.RTCPTypeCounts{SR: 3}
	b.RTCPSourcesRecv[0x5BC00001] = 3 // SBC-regenerated
	b.RTCPSent = media.RTCPTypeCounts{RR: 2}
	b.RTCPSourcesSent[0x7EAA0001] = 2 // Teams
	a.RTCPRecv = media.RTCPTypeCounts{RR: 2}
	a.RTCPSourcesRecv[0x5BC00002] = 2 // SBC-regenerated (different SSRC than terms with)
	r := media.EvaluateCrossLegCheck("rtcp_terminated", a, b)
	assert.True(t, r.Passed, "actual=%s", r.Actual)
}

func TestEvaluateCrossLeg_RTCPTerminated_FailOnPassthrough(t *testing.T) {
	// Same SSRC on both sides — SBC is forwarding, not terminating.
	a := blankStats("a")
	b := blankStats("b")
	a.RTCPSent = media.RTCPTypeCounts{SR: 3}
	a.RTCPSourcesSent[0xCAFE0001] = 3
	b.RTCPRecv = media.RTCPTypeCounts{SR: 3}
	b.RTCPSourcesRecv[0xCAFE0001] = 3 // same SSRC = passthrough
	b.RTCPSent = media.RTCPTypeCounts{RR: 2}
	b.RTCPSourcesSent[0xBBBB0001] = 2
	a.RTCPRecv = media.RTCPTypeCounts{RR: 2}
	a.RTCPSourcesRecv[0xBBBB0001] = 2
	r := media.EvaluateCrossLegCheck("rtcp_terminated", a, b)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Actual, "SSRC overlap")
}

func TestEvaluateCrossLeg_RTCPTerminated_FailOnSilentPlane(t *testing.T) {
	// No RTCP at all — termination requires SOMETHING was terminated.
	a := blankStats("a")
	b := blankStats("b")
	r := media.EvaluateCrossLegCheck("rtcp_terminated", a, b)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Actual, "no observations")
}

// TestEvaluateCrossLeg_RTCPTerminated_FailWhenSBCDropsStream pins the
// observation-gate semantic: A sends RTCP but nothing arrives at B
// (SBC blackholed the stream instead of regenerating). With the prior
// OR-based gate this silently passed because A.RTCPSent.Total()>0
// alone satisfied "observed". Under the && gate the missing B.recv is
// the failure signal cert §11.3.6.3/.5 expects.
func TestEvaluateCrossLeg_RTCPTerminated_FailWhenSBCDropsStream(t *testing.T) {
	a := blankStats("a")
	b := blankStats("b")
	// A sends RTCP from ssrcCarrier, but B receives nothing — SBC dropped.
	a.RTCPSent = media.RTCPTypeCounts{SR: 3}
	a.RTCPSourcesSent[0xCAFE0001] = 3
	// Reverse direction has clean termination so only the A→B half should fail.
	b.RTCPSent = media.RTCPTypeCounts{RR: 2}
	b.RTCPSourcesSent[0x7EAA0001] = 2
	a.RTCPRecv = media.RTCPTypeCounts{RR: 2}
	a.RTCPSourcesRecv[0x5BC00002] = 2
	r := media.EvaluateCrossLegCheck("rtcp_terminated", a, b)
	assert.False(t, r.Passed, "A→B drop must fail termination check; actual=%s", r.Actual)
	assert.Contains(t, r.Actual, "A→B no observations")
}

func TestEvaluate_RTCPTerminated_RoutedToCrossLeg(t *testing.T) {
	stats := makeStats("alice")
	r := media.EvaluateCheck("rtcp_terminated", stats)
	assert.False(t, r.Passed)
	assert.Contains(t, r.Error, "EvaluateCrossLegCheck")
}

func TestIsCrossLegCheck_Terminated(t *testing.T) {
	assert.True(t, media.IsCrossLegCheck("rtcp_terminated"))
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

// TestEvaluate_Bidirectional_VoicedOpaque pins that a leg carrying a codec
// the collector cannot decode passes on voiced packets instead of energy, and
// fails when every packet was silence-sized.
func TestEvaluate_Bidirectional_VoicedOpaque(t *testing.T) {
	stats := makeStats("alice")
	stats.EnergyRecv, stats.EnergySent = 0, 0
	stats.VoicedRecv, stats.VoicedSent = 40, 40
	// Voiced packets count only on a leg the runner marked as non-G.711.
	assert.False(t, media.EvaluateCheck("bidirectional", stats).Passed, "G.711 leg must still need energy")
	stats.OpaqueCodec = true
	assert.True(t, media.EvaluateCheck("bidirectional", stats).Passed)

	stats.VoicedRecv = 0
	assert.False(t, media.EvaluateCheck("bidirectional", stats).Passed)
}

func TestEvaluateSRTPChecks(t *testing.T) {
	for _, tt := range []struct {
		name          string
		c             media.SRTPCounts
		secure, srtcp bool
	}{
		{"authenticated both", media.SRTPCounts{RTPOK: 100, RTCPOK: 1}, true, true},
		{"no SRTCP yet", media.SRTPCounts{RTPOK: 100}, true, false},
		{"one bad RTP", media.SRTPCounts{RTPOK: 100, RTPBad: 1}, false, false},
		{"one bad RTCP", media.SRTPCounts{RTPOK: 100, RTCPOK: 1, RTCPBad: 1}, false, true},
		{"nothing keyed", media.SRTPCounts{}, false, false},
		{"hold: SRTCP only", media.SRTPCounts{RTCPOK: 1}, false, true},
	} {
		stats := media.Stats{SRTP: tt.c}
		assert.Equal(t, tt.secure, media.EvaluateCheck("srtp_secure", stats).Passed, tt.name+" srtp_secure")
		assert.Equal(t, tt.srtcp, media.EvaluateCheck("srtcp_present", stats).Passed, tt.name+" srtcp_present")
	}
	assert.Equal(t, media.SRTPCounts{RTPOK: 2, RTCPBad: 1}, media.SRTPCounts{RTPOK: 5, RTCPBad: 1}.Sub(media.SRTPCounts{RTPOK: 3}))
}
