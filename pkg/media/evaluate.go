package media

import (
	"fmt"
	"strings"

	"github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
)

// EvaluateCheck evaluates a single named media check against the collected stats
// and returns an assert.Result. The Rule field is always populated so callers
// can correlate the result back to the original check name.
//
// Hard failures (cross-leg or unknown checks) set Error and leave Passed false.
func EvaluateCheck(check string, stats Stats) assert.Result {
	rule := types.AssertRule{
		Domain:   types.AssertMedia,
		Subject:  check,
		Operator: types.AssertPresent,
	}

	switch check {
	case "ssrc_stable":
		return assert.Result{
			Rule:   rule,
			Passed: len(stats.SSRCRecv) == 1,
			Actual: fmt.Sprintf("ssrc_count=%d", len(stats.SSRCRecv)),
		}

	case "ssrc_nonzero":
		allNonZero := true
		for _, s := range stats.SSRCRecv {
			if s == 0 {
				allNonZero = false
				break
			}
		}
		for _, s := range stats.SSRCSent {
			if s == 0 {
				allNonZero = false
				break
			}
		}
		return assert.Result{
			Rule:   rule,
			Passed: allNonZero,
			Actual: fmt.Sprintf("recv_ssrcs=%v sent_ssrcs=%v", stats.SSRCRecv, stats.SSRCSent),
		}

	case "bidirectional":
		// Sound in a direction is G.711 energy, or on a leg that negotiated a
		// codec the collector cannot decode, packets too large to be silence
		// (Stats.VoicedRecv, gated by Stats.OpaqueCodec).
		passed := stats.PacketsRecv > 0 &&
			(stats.EnergyRecv >= 10.0 || (stats.OpaqueCodec && stats.VoicedRecv > 0)) &&
			stats.PacketsSent > 0 &&
			(stats.EnergySent >= 10.0 || (stats.OpaqueCodec && stats.VoicedSent > 0))
		return assert.Result{
			Rule:   rule,
			Passed: passed,
			Actual: fmt.Sprintf("recv_pkts=%d recv_energy=%.2f recv_voiced=%d sent_pkts=%d sent_energy=%.2f sent_voiced=%d",
				stats.PacketsRecv, stats.EnergyRecv, stats.VoicedRecv, stats.PacketsSent, stats.EnergySent, stats.VoicedSent),
		}

	case "no_clipping":
		return assert.Result{
			Rule:   rule,
			Passed: !stats.Clipping,
			Actual: fmt.Sprintf("clipping=%v", stats.Clipping),
		}

	case "rtcp_present":
		return assert.Result{
			Rule:   rule,
			Passed: stats.RTCPRecv.Total() > 0,
			Actual: fmt.Sprintf("rtcp_recv=%d", stats.RTCPRecv.Total()),
		}

	case "rtcp_generated":
		return assert.Result{
			Rule:   rule,
			Passed: stats.RTCPSent.Total() > 0,
			Actual: fmt.Sprintf("rtcp_sent=%d", stats.RTCPSent.Total()),
		}

	case "rtcp_sr_present":
		return assert.Result{
			Rule:   rule,
			Passed: stats.RTCPRecv.SR > 0,
			Actual: fmt.Sprintf("sr_recv=%d", stats.RTCPRecv.SR),
		}

	case "rtcp_rr_present":
		return assert.Result{
			Rule:   rule,
			Passed: stats.RTCPRecv.RR > 0,
			Actual: fmt.Sprintf("rr_recv=%d", stats.RTCPRecv.RR),
		}

	case "rtcp_pli_present":
		return assert.Result{
			Rule:   rule,
			Passed: stats.RTCPRecv.PLI > 0,
			Actual: fmt.Sprintf("pli_recv=%d", stats.RTCPRecv.PLI),
		}

	case "rtcp_fir_present":
		return assert.Result{
			Rule:   rule,
			Passed: stats.RTCPRecv.FIR > 0,
			Actual: fmt.Sprintf("fir_recv=%d", stats.RTCPRecv.FIR),
		}

	case "rtcp_nack_present":
		return assert.Result{
			Rule:   rule,
			Passed: stats.RTCPRecv.NACK > 0,
			Actual: fmt.Sprintf("nack_recv=%d", stats.RTCPRecv.NACK),
		}

	case "rtcp_absent":
		// Cert §11.3.6.4/.6: trunk omits RTCP. Asserts the receiving
		// leg observed zero RTCP packets across all types — useful as
		// a negative companion to rtcp_present when modeling trunks
		// that don't emit RTCP at all.
		total := stats.RTCPRecv.Total()
		return assert.Result{
			Rule:   rule,
			Passed: total == 0,
			Actual: fmt.Sprintf("rtcp_recv_total=%d", total),
		}

	case "cn_present":
		return assert.Result{
			Rule:   rule,
			Passed: stats.CNDetected,
			Actual: fmt.Sprintf("cn_detected=%v", stats.CNDetected),
		}

	case "cn_generated":
		// Cluster 5 #5: passes when this endpoint emitted at least one
		// CN (PT 13) packet on the wire, independent of peer reception.
		return assert.Result{
			Rule:   rule,
			Passed: stats.CNSent,
			Actual: fmt.Sprintf("cn_sent=%v", stats.CNSent),
		}

	case "rtcp_mux_negotiated":
		// SDP only: the local and remote descriptions both carry
		// a=rtcp-mux. rtcp_mux adds the wire proof.
		rtcpCount := stats.RTCPRecv.Total()
		passed := stats.LocalSDPRTCPMux && stats.RemoteSDPRTCPMux
		return assert.Result{
			Rule:   rule,
			Passed: passed,
			Actual: fmt.Sprintf("local_offered=%v remote_answered=%v rtcp_recv=%d",
				stats.LocalSDPRTCPMux, stats.RemoteSDPRTCPMux, rtcpCount),
		}

	case "rtcp_mux":
		// Wire proof: both descriptions carry a=rtcp-mux and the peer's RTCP
		// arrived on this side's RTP port.
		return assert.Result{
			Rule:   rule,
			Passed: stats.LocalSDPRTCPMux && stats.RemoteSDPRTCPMux && stats.RTCPOnRTPPort > 0,
			Actual: fmt.Sprintf("local_sdp=%v remote_sdp=%v rtcp_on_rtp_port=%d",
				stats.LocalSDPRTCPMux, stats.RemoteSDPRTCPMux, stats.RTCPOnRTPPort),
		}

	case "rtp_continuous":
		return EvaluateContinuity(DefaultContinuityBound, stats.Continuity)

	case "ssrc_constant":
		return evaluateSSRCConstant(rule, stats.Sources)

	case "srtp_secure":
		// Every inbound datagram authenticated under the negotiated key.
		s := stats.SRTP
		res := assert.Result{Rule: rule, Passed: true, Actual: s.String()}
		switch {
		case s.RTPBad+s.RTCPBad > 0:
			res.Passed, res.Error = false, fmt.Sprintf("%d datagram(s) failed SRTP authentication under the negotiated key", s.RTPBad+s.RTCPBad)
		case s.RTPOK == 0:
			res.Passed, res.Error = false, "no SRTP authenticated under the negotiated key"
		}
		return res

	case "srtcp_present":
		res := assert.Result{Rule: rule, Passed: stats.SRTP.RTCPOK > 0, Actual: stats.SRTP.String()}
		if !res.Passed {
			res.Error = "no SRTCP authenticated under the negotiated key"
		}
		return res

	case "dtmf_telephone_event":
		// Cluster 5 #4: passes when at least one RFC 4733 telephone-
		// event was observed on the receive side. The Collector's
		// heuristic detection (dynamic PT 96-127 + 4-byte payload
		// shape) already enforces the "PT range" half of the check
		// upstream, so this evaluator only needs to verify presence.
		return assert.Result{
			Rule:   rule,
			Passed: len(stats.DTMFEvents) > 0,
			Actual: fmt.Sprintf("dtmf_event_count=%d", len(stats.DTMFEvents)),
		}

	case "rtcp_passthrough", "rtcp_terminated":
		return assert.Result{
			Rule:   rule,
			Passed: false,
			Error:  fmt.Sprintf("%s requires cross-leg comparison; call EvaluateCrossLegCheck", check),
		}

	default:
		return assert.Result{
			Rule:   rule,
			Passed: false,
			Error:  fmt.Sprintf("unknown media check: %q", check),
		}
	}
}

// rtcpPerTypeTolerance returns the allowed per-type absolute count
// drift between an A-side sent and B-side received counter. Only the
// types matched by rtcp_passthrough appear here; see
// rtcpPassthroughMatchTypes for the limit on which types are matched
// at all. Periodic types (SR, RR) get ±1 to absorb the stop-window
// race where a final report slips past Collector.Stop() on one side
// but not the other.
var rtcpPerTypeTolerance = map[string]int{
	"SR": 1,
	"RR": 1,
}

// rtcpPassthroughMatchTypes lists the per-type counters that
// rtcp_passthrough compares between A.RTCPSent and B.RTCPRecv.
//
// CONSTRAINT: diago v0.28.0 only invokes the outbound RTCP write hook
// for SR/RR — see
// /home/jarrod/go/pkg/mod/github.com/emiago/diago@v0.28.0/media/rtp_session.go:527-569,
// which only constructs *rtcp.SenderReport or *rtcp.ReceiverReport in
// writeRTCP(). So SDES/BYE/PLI/FIR/NACK/Other can never appear in
// Stats.RTCPSent (rtcpSourceSSRCsSent likewise stays empty for those
// types). Matching them against B.RTCPRecv would always false-fail
// any cert §11.3.6 transcoding-off run where the SBC forwards
// feedback RTCP (codex completeness review HIGH, 2026-06-04).
//
// rtcp_passthrough therefore proves passthrough on the SR/RR cadence
// + SSRC continuity. Verifying feedback-RTCP passthrough (PLI/FIR/
// NACK) requires either an alternative endpoint with a wire-level
// hook beneath diago, or external packet injection — both out of
// cluster-5 scope.
var rtcpPassthroughMatchTypes = []string{"SR", "RR"}

// EvaluateCrossLegCheck evaluates a check that requires comparing two
// legs of a bridged call (e.g., SBC passthrough). statsA is one leg of
// the bridged call; statsB the other. Passthrough asserts that RTCP
// packets crossing the SBC arrive on the far side with matching
// per-type counts (per-type tolerance per rtcpPerTypeTolerance) AND
// that the source SSRC of every RTCP packet A sends shows up in B's
// received-source set — without the SSRC continuity gate a
// transcoding SBC that terminates and regenerates RTCP with a fresh
// SSRC silently passes (cert §11.3.6.3-6 transcoding-on case).
//
// A completely silent plane (no RTCP either direction) is treated as
// a fail rather than a vacuous pass: passthrough is only meaningful
// if there is at least some RTCP to forward in each direction.
func EvaluateCrossLegCheck(check string, statsA, statsB Stats) assert.Result {
	rule := types.AssertRule{
		Domain:   types.AssertMedia,
		Subject:  check,
		Operator: types.AssertPresent,
	}

	switch check {
	case "rtcp_terminated":
		// Inverse of passthrough: cert §11.3.6.3/.5 (transcoding=on).
		// SBC terminates the trunk-side RTCP and originates fresh RTCP
		// to Teams. Pass condition: RTCP IS present on both legs (A
		// sent something AND B received something — both sides of the
		// pipe show evidence) AND zero SSRC overlap in either
		// direction (A.sent ∩ B.recv = ∅ AND B.sent ∩ A.recv = ∅).
		//
		// The observation gate uses && (not || as in rtcp_passthrough,
		// where downstream count-match catches one-sided silence). For
		// termination, "A sent but nothing arrived at B" is itself the
		// fail case (the SBC dropped the stream entirely instead of
		// regenerating) — so both halves of each direction must show
		// activity.
		observedAB := statsA.RTCPSent.Total() > 0 && statsB.RTCPRecv.Total() > 0
		observedBA := statsB.RTCPSent.Total() > 0 && statsA.RTCPRecv.Total() > 0
		passthroughAB := ssrcOverlap(statsA.RTCPSourcesSent, statsB.RTCPSourcesRecv)
		passthroughBA := ssrcOverlap(statsB.RTCPSourcesSent, statsA.RTCPSourcesRecv)
		passed := observedAB && observedBA && !passthroughAB && !passthroughBA
		actual := fmt.Sprintf("A→B observed=%v ssrc_overlap=%v; B→A observed=%v ssrc_overlap=%v",
			observedAB, passthroughAB, observedBA, passthroughBA)
		if !passed {
			var detail []string
			if !observedAB {
				detail = append(detail, "A→B no observations")
			}
			if !observedBA {
				detail = append(detail, "B→A no observations")
			}
			if passthroughAB {
				detail = append(detail, "A→B SSRC overlap (looks like passthrough)")
			}
			if passthroughBA {
				detail = append(detail, "B→A SSRC overlap (looks like passthrough)")
			}
			if len(detail) > 0 {
				actual += " [" + strings.Join(detail, "; ") + "]"
			}
		}
		return assert.Result{Rule: rule, Passed: passed, Actual: actual}

	case "rtcp_passthrough":
		matchAB, badAB := matchRTCPPassthrough(statsA.RTCPSent, statsB.RTCPRecv)
		matchBA, badBA := matchRTCPPassthrough(statsB.RTCPSent, statsA.RTCPRecv)
		// SSRC continuity: every source SSRC observed sending on A
		// must show up in B's received source set (and vice versa).
		ssrcAB, missingAB := ssrcContinuity(statsA.RTCPSourcesSent, statsB.RTCPSourcesRecv)
		ssrcBA, missingBA := ssrcContinuity(statsB.RTCPSourcesSent, statsA.RTCPSourcesRecv)
		// Non-vacuous gate: each direction must have at least one
		// observation (either sent on A or received on B for A→B,
		// symmetrically for B→A) — otherwise we'd green-light a
		// completely silent RTCP plane.
		observedAB := statsA.RTCPSent.Total() > 0 || statsB.RTCPRecv.Total() > 0
		observedBA := statsB.RTCPSent.Total() > 0 || statsA.RTCPRecv.Total() > 0

		passed := matchAB && matchBA && ssrcAB && ssrcBA && observedAB && observedBA

		actual := fmt.Sprintf("A→B counts=%v ssrc=%v observed=%v; B→A counts=%v ssrc=%v observed=%v",
			matchAB, ssrcAB, observedAB, matchBA, ssrcBA, observedBA)
		if !passed {
			var detail []string
			if badAB != "" {
				detail = append(detail, "A→B counts: "+badAB)
			}
			if badBA != "" {
				detail = append(detail, "B→A counts: "+badBA)
			}
			if missingAB != "" {
				detail = append(detail, "A→B missing SSRCs in B.recv: "+missingAB)
			}
			if missingBA != "" {
				detail = append(detail, "B→A missing SSRCs in A.recv: "+missingBA)
			}
			if !observedAB {
				detail = append(detail, "A→B no observations (both A.sent and B.recv empty)")
			}
			if !observedBA {
				detail = append(detail, "B→A no observations (both B.sent and A.recv empty)")
			}
			if len(detail) > 0 {
				actual += " [" + strings.Join(detail, "; ") + "]"
			}
		}
		return assert.Result{
			Rule:   rule,
			Passed: passed,
			Actual: actual,
		}

	default:
		return assert.Result{
			Rule:   rule,
			Passed: false,
			Error:  fmt.Sprintf("unknown cross-leg check: %q", check),
		}
	}
}

// matchRTCPPassthrough compares per-type sent vs received counts for
// the types diago surfaces on the write hook (see
// rtcpPassthroughMatchTypes). Types outside that set
// (SDES/BYE/PLI/FIR/NACK/Other) are intentionally skipped because
// diago never populates them in Stats.RTCPSent — matching them would
// guarantee false-fail on any real cert §11.3.6 transcoding-off run
// where the SBC forwards feedback RTCP.
//
// Returns (passed, mismatch-description).
func matchRTCPPassthrough(sent, recv RTCPTypeCounts) (bool, string) {
	pick := func(c RTCPTypeCounts, name string) int {
		switch name {
		case "SR":
			return c.SR
		case "RR":
			return c.RR
		}
		return 0
	}
	var bad []string
	for _, name := range rtcpPassthroughMatchTypes {
		s := pick(sent, name)
		r := pick(recv, name)
		delta := s - r
		if delta < 0 {
			delta = -delta
		}
		if delta > rtcpPerTypeTolerance[name] {
			bad = append(bad, fmt.Sprintf("%s sent=%d recv=%d", name, s, r))
		}
	}
	if len(bad) == 0 {
		return true, ""
	}
	return false, strings.Join(bad, "; ")
}

// ssrcContinuity asserts every SSRC that originated RTCP from one leg
// shows up in the receiving leg's source set. Returns (passed,
// missing-description). An empty sender set is treated as trivially
// continuous (the non-vacuous gate handles the "no observation" case).
func ssrcContinuity(sentSources, recvSources map[uint32]int) (bool, string) {
	if len(sentSources) == 0 {
		return true, ""
	}
	var missing []string
	for ssrc := range sentSources {
		if _, ok := recvSources[ssrc]; !ok {
			missing = append(missing, fmt.Sprintf("0x%08X", ssrc))
		}
	}
	if len(missing) == 0 {
		return true, ""
	}
	return false, strings.Join(missing, ",")
}

// ssrcOverlap reports whether ANY SSRC appears in both sets. Used by
// rtcp_terminated to detect when the SBC is in fact forwarding (any
// overlap means the test should NOT pass as "terminated").
func ssrcOverlap(a, b map[uint32]int) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	for ssrc := range a {
		if _, ok := b[ssrc]; ok {
			return true
		}
	}
	return false
}

// ReadsRTP reports a check judged from the RTP this side received.
func ReadsRTP(check string) bool {
	switch check {
	case "ssrc_stable", "ssrc_nonzero", "bidirectional", "no_clipping", "cn_present", "dtmf_telephone_event":
		return true
	}
	return false
}

// IsCrossLegCheck reports whether the named check requires comparing two legs
// and therefore cannot be evaluated by a single Collector.
func IsCrossLegCheck(check string) bool {
	switch check {
	case "rtcp_passthrough", "rtcp_terminated":
		return true
	default:
		return false
	}
}

// evaluateSSRCConstant passes when everything the call received, from its
// start, carried one non-zero SSRC.
func evaluateSSRCConstant(rule types.AssertRule, sources []SSRCCount) assert.Result {
	if sources == nil {
		return assert.Result{Rule: rule, Error: "the call's RTP is not tracked"}
	}
	seen := make([]string, len(sources))
	for i, s := range sources {
		seen[i] = fmt.Sprintf("ssrc=%d packets=%d", s.SSRC, s.Packets)
	}
	actual := strings.Join(seen, ", ")
	switch {
	case len(sources) == 0:
		return assert.Result{Rule: rule, Error: "no RTP received on the call"}
	case len(sources) > 1:
		return assert.Result{Rule: rule, Actual: actual, Error: fmt.Sprintf("%d SSRCs on the call", len(sources))}
	case sources[0].SSRC == 0:
		return assert.Result{Rule: rule, Actual: actual, Error: "SSRC is zero"}
	}
	return assert.Result{Rule: rule, Passed: true, Actual: actual}
}
