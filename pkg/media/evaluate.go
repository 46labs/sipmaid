package media

import (
	"fmt"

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
		passed := stats.PacketsRecv > 0 &&
			stats.EnergyRecv >= 10.0 &&
			stats.PacketsSent > 0 &&
			stats.EnergySent >= 10.0
		return assert.Result{
			Rule:   rule,
			Passed: passed,
			Actual: fmt.Sprintf("recv_pkts=%d recv_energy=%.2f sent_pkts=%d sent_energy=%.2f",
				stats.PacketsRecv, stats.EnergyRecv, stats.PacketsSent, stats.EnergySent),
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
			Passed: stats.RTCPRecv > 0,
			Actual: fmt.Sprintf("rtcp_recv=%d", stats.RTCPRecv),
		}

	case "rtcp_generated":
		return assert.Result{
			Rule:   rule,
			Passed: stats.RTCPSent > 0,
			Actual: fmt.Sprintf("rtcp_sent=%d", stats.RTCPSent),
		}

	case "cn_present":
		return assert.Result{
			Rule:   rule,
			Passed: stats.CNDetected,
			Actual: fmt.Sprintf("cn_detected=%v", stats.CNDetected),
		}

	case "rtcp_passthrough":
		return assert.Result{
			Rule:   rule,
			Passed: false,
			Error:  "check requires cross-leg comparison between two collector legs",
		}

	default:
		return assert.Result{
			Rule:   rule,
			Passed: false,
			Error:  fmt.Sprintf("unknown media check: %q", check),
		}
	}
}

// IsCrossLegCheck reports whether the named check requires comparing two legs
// and therefore cannot be evaluated by a single Collector.
func IsCrossLegCheck(check string) bool {
	return check == "rtcp_passthrough"
}
