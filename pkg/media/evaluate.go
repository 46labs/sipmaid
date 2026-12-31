package media

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/types"
)

// check is one @assert.media check name: how it is judged against a
// collector's Stats, whether it reads the RTP this side received (a recorder
// must then drive the reads) and whether it compares two legs
// (EvaluateCrossLegCheck).
type check struct {
	eval     func(rule types.AssertRule, stats Stats) assert.Result
	readsRTP bool
	crossLeg bool
}

// present is a check judged by one predicate over Stats, reported with actual.
func present(readsRTP bool, judge func(Stats) (passed bool, actual string)) check {
	return check{readsRTP: readsRTP, eval: func(rule types.AssertRule, s Stats) assert.Result {
		passed, actual := judge(s)
		return assert.Result{Rule: rule, Passed: passed, Actual: actual}
	}}
}

var checks = map[string]check{
	"ssrc_stable": present(true, func(s Stats) (bool, string) {
		return len(s.SSRCRecv) == 1, fmt.Sprintf("ssrc_count=%d", len(s.SSRCRecv))
	}),
	// An SSRC must have been seen: none at all proves nothing.
	"ssrc_nonzero": present(true, func(s Stats) (bool, string) {
		return len(s.SSRCRecv)+len(s.SSRCSent) > 0 && !slices.Contains(s.SSRCRecv, 0) && !slices.Contains(s.SSRCSent, 0),
			fmt.Sprintf("recv_ssrcs=%v sent_ssrcs=%v", s.SSRCRecv, s.SSRCSent)
	}),
	// Sound in a direction is G.711 energy, or on a leg that negotiated a
	// codec the collector cannot decode, packets too large to be silence
	// (Stats.VoicedRecv, gated by Stats.OpaqueCodec).
	"bidirectional": present(true, func(s Stats) (bool, string) {
		passed := s.PacketsRecv > 0 &&
			(s.EnergyRecv >= 10.0 || (s.OpaqueCodec && s.VoicedRecv > 0)) &&
			s.PacketsSent > 0 &&
			(s.EnergySent >= 10.0 || (s.OpaqueCodec && s.VoicedSent > 0))
		return passed, fmt.Sprintf("recv_pkts=%d recv_energy=%.2f recv_voiced=%d sent_pkts=%d sent_energy=%.2f sent_voiced=%d",
			s.PacketsRecv, s.EnergyRecv, s.VoicedRecv, s.PacketsSent, s.EnergySent, s.VoicedSent)
	}),
	// Clipping is judged on received G.711 audio: none, only CN or DTMF, or
	// a codec the collector cannot decode, judges nothing.
	"no_clipping": present(true, func(s Stats) (bool, string) {
		return s.AudioRecv > 0 && !s.OpaqueCodec && !s.Clipping,
			fmt.Sprintf("audio_recv=%d opaque_codec=%v clipping=%v", s.AudioRecv, s.OpaqueCodec, s.Clipping)
	}),
	"rtcp_present": present(false, func(s Stats) (bool, string) {
		return s.RTCPRecv.Total() > 0, fmt.Sprintf("rtcp_recv=%d", s.RTCPRecv.Total())
	}),
	"rtcp_generated": present(false, func(s Stats) (bool, string) {
		return s.RTCPSent.Total() > 0, fmt.Sprintf("rtcp_sent=%d", s.RTCPSent.Total())
	}),
	"rtcp_sr_present": present(false, func(s Stats) (bool, string) {
		return s.RTCPRecv.SR > 0, fmt.Sprintf("sr_recv=%d", s.RTCPRecv.SR)
	}),
	// The peer received an SR this participant sent and reported on it: RTCP
	// flowed both ways (RFC 3550 §6.4.1 LSR).
	"rtcp_round_trip": present(false, func(s Stats) (bool, string) {
		return s.RTCPRoundTrips > 0, fmt.Sprintf("round_trips=%d sr_sent=%d", s.RTCPRoundTrips, s.RTCPSent.SR)
	}),
	// A report arrived, and each of its blocks names an SSRC this
	// participant sent in the step: no block for SSRC 0 or for a source the
	// peer never heard. A report with no block passes, as before any RTP.
	"rtcp_report_ssrc_known": present(false, func(s Stats) (bool, string) {
		known := s.RTCPRecv.SR+s.RTCPRecv.RR > 0
		for ssrc := range s.RTCPBlocksRecv {
			known = known && slices.Contains(s.SSRCSent, ssrc)
		}
		return known, fmt.Sprintf("reports=%d block_ssrcs=%v sent_ssrcs=%v", s.RTCPRecv.SR+s.RTCPRecv.RR, s.RTCPBlocksRecv, s.SSRCSent)
	}),
	// Every received report block has fraction lost and cumulative lost 0,
	// and one arrived. Cumulative lost counts from the stream's start, so a
	// loss in an earlier step fails it too.
	"rtcp_loss_none": present(false, func(s Stats) (bool, string) {
		blocks := 0
		for _, n := range s.RTCPBlocksRecv {
			blocks += n
		}
		actual := fmt.Sprintf("blocks=%d lossy=%d", blocks, s.RTCPLossyRecv)
		if s.RTCPLossyRecv > 0 {
			actual += " first: " + s.RTCPFirstLoss
		}
		return blocks > 0 && s.RTCPLossyRecv == 0, actual
	}),
	"rtcp_rr_present": present(false, func(s Stats) (bool, string) {
		return s.RTCPRecv.RR > 0, fmt.Sprintf("rr_recv=%d", s.RTCPRecv.RR)
	}),
	"rtcp_pli_present": present(false, func(s Stats) (bool, string) {
		return s.RTCPRecv.PLI > 0, fmt.Sprintf("pli_recv=%d", s.RTCPRecv.PLI)
	}),
	"rtcp_fir_present": present(false, func(s Stats) (bool, string) {
		return s.RTCPRecv.FIR > 0, fmt.Sprintf("fir_recv=%d", s.RTCPRecv.FIR)
	}),
	"rtcp_nack_present": present(false, func(s Stats) (bool, string) {
		return s.RTCPRecv.NACK > 0, fmt.Sprintf("nack_recv=%d", s.RTCPRecv.NACK)
	}),
	// A trunk that omits RTCP (cert §11.3.6.4/.6): the receiving leg saw no
	// RTCP of any type, the negative companion to rtcp_present.
	"rtcp_absent": present(false, func(s Stats) (bool, string) {
		return s.RTCPRecv.Total() == 0, fmt.Sprintf("rtcp_recv_total=%d", s.RTCPRecv.Total())
	}),
	"cn_present": present(true, func(s Stats) (bool, string) {
		return s.CNDetected, fmt.Sprintf("cn_detected=%v", s.CNDetected)
	}),
	// CN in place of audio, as from an SBC that turns silence into CN.
	"cn_only": present(true, func(s Stats) (bool, string) {
		return s.CNRecv > 0 && s.AudioRecv == 0, fmt.Sprintf("cn_recv=%d audio_recv=%d", s.CNRecv, s.AudioRecv)
	}),
	// No CN packet took an audio frame's slot, as when a sender fills a frame
	// that missed its read; audio on a negotiated type must have arrived, or
	// it proves nothing.
	"cn_in_speech_absent": present(true, func(s Stats) (bool, string) {
		if s.CNInSpeech == 0 {
			return s.NegotiatedAudioRecv > 0, fmt.Sprintf("cn_in_speech=0 audio_recv=%d", s.NegotiatedAudioRecv)
		}
		return false, fmt.Sprintf("cn_in_speech=%d first_seq=%d ssrc=%d", s.CNInSpeech, s.CNInSpeechSeq, s.CNInSpeechSSRC)
	}),
	// This endpoint emitted at least one CN (PT 13) packet, whatever the
	// peer received.
	"cn_generated": present(false, func(s Stats) (bool, string) {
		return s.CNSent, fmt.Sprintf("cn_sent=%v", s.CNSent)
	}),
	// SDP only: the local and remote descriptions both carry a=rtcp-mux.
	// rtcp_mux adds the wire proof.
	"rtcp_mux_negotiated": present(false, func(s Stats) (bool, string) {
		return s.LocalSDPRTCPMux && s.RemoteSDPRTCPMux,
			fmt.Sprintf("local_offered=%v remote_answered=%v rtcp_recv=%d", s.LocalSDPRTCPMux, s.RemoteSDPRTCPMux, s.RTCPRecv.Total())
	}),
	// Wire proof: both descriptions carry a=rtcp-mux and the peer's RTCP
	// arrived on this side's RTP port.
	"rtcp_mux": present(false, func(s Stats) (bool, string) {
		return s.LocalSDPRTCPMux && s.RemoteSDPRTCPMux && s.RTCPOnRTPPort > 0,
			fmt.Sprintf("local_sdp=%v remote_sdp=%v rtcp_on_rtp_port=%d", s.LocalSDPRTCPMux, s.RemoteSDPRTCPMux, s.RTCPOnRTPPort)
	}),
	// No RTP reached the socket in the step and its tail, as through a hold
	// the peer must not fill with comfort noise or silence.
	"rtp_absent": present(false, func(s Stats) (bool, string) {
		return s.SRTP.RTP == 0, fmt.Sprintf("rtp_recv=%d", s.SRTP.RTP)
	}),
	"rtp_continuous": {eval: func(_ types.AssertRule, s Stats) assert.Result {
		return EvaluateContinuity(DefaultContinuityBound, s.Continuity)
	}},
	"frames_in_order": {eval: func(_ types.AssertRule, s Stats) assert.Result {
		return EvaluateFramesInOrder(s.Frames)
	}},
	"ssrc_constant": {eval: func(rule types.AssertRule, s Stats) assert.Result {
		return evaluateSSRCConstant(rule, s.Sources)
	}},
	// Every inbound datagram authenticated under the negotiated key.
	"srtp_secure": {eval: func(rule types.AssertRule, s Stats) assert.Result {
		res := assert.Result{Rule: rule, Passed: true, Actual: s.SRTP.String()}
		switch {
		case s.SRTP.RTPBad+s.SRTP.RTCPBad > 0:
			res.Passed, res.Error = false, fmt.Sprintf("%d datagram(s) failed SRTP authentication under the negotiated key", s.SRTP.RTPBad+s.SRTP.RTCPBad)
		case s.SRTP.RTPOK == 0:
			res.Passed, res.Error = false, "no SRTP authenticated under the negotiated key"
		}
		return res
	}},
	"srtcp_present": {eval: func(rule types.AssertRule, s Stats) assert.Result {
		res := assert.Result{Rule: rule, Passed: s.SRTP.RTCPOK > 0, Actual: s.SRTP.String()}
		if !res.Passed {
			res.Error = "no SRTCP authenticated under the negotiated key"
		}
		return res
	}},
	// At least one RFC 4733 telephone-event on the receive side; the
	// Collector's detection (dynamic PT 96-127, 4-byte payload) already
	// enforces the shape.
	"dtmf_telephone_event": present(true, func(s Stats) (bool, string) {
		return len(s.DTMFEvents) > 0, fmt.Sprintf("dtmf_event_count=%d", len(s.DTMFEvents))
	}),
	"rtcp_passthrough": {crossLeg: true},
	"rtcp_terminated":  {crossLeg: true},
}

// EvaluateCheck evaluates one named media check against the collected stats.
// The Rule field is always populated so callers can correlate the result
// back to the check name. A cross-leg or unknown check sets Error and leaves
// Passed false.
func EvaluateCheck(name string, stats Stats) assert.Result {
	rule := types.AssertRule{Domain: types.AssertMedia, Subject: name, Operator: types.AssertPresent}
	c, ok := checks[name]
	switch {
	case !ok:
		return assert.Result{Rule: rule, Error: fmt.Sprintf("unknown media check: %q", name)}
	case c.crossLeg:
		return assert.Result{Rule: rule, Error: name + " requires cross-leg comparison; call EvaluateCrossLegCheck"}
	}
	return c.eval(rule, stats)
}

// Checks is every media check name, sorted: what validate accepts.
func Checks() []string { return slices.Sorted(maps.Keys(checks)) }

// KnownCheck reports a media check name.
func KnownCheck(name string) bool {
	_, ok := checks[name]
	return ok
}

// ReadsRTP reports a check judged from the RTP this side received.
func ReadsRTP(name string) bool { return checks[name].readsRTP }

// IsCrossLegCheck reports a check that compares two legs and so cannot be
// evaluated by a single Collector.
func IsCrossLegCheck(name string) bool { return checks[name].crossLeg }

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
// diago invokes the outbound RTCP write hook only for the SR or RR that
// writeRTCP builds (media/rtp_session.go), so SDES, BYE, PLI, FIR, NACK and
// Other never appear in Stats.RTCPSent. Matching them against B.RTCPRecv
// would always fail a transcoding-off run (cert §11.3.6) where the SBC
// forwards feedback RTCP. rtcp_passthrough proves passthrough on the SR/RR
// cadence and SSRC continuity; feedback passthrough needs a hook beneath
// diago or packet injection.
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
