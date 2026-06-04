// Package media provides per-participant RTP/RTCP statistics collection
// and media-quality check evaluation for sipmaid test scenarios.
package media

import "time"

// RTCPTypeCounts breaks down RTCP packets observed in one direction
// (read or write) by RTCP packet type. Cluster 5 #1: replaces the
// pre-cluster-5 "single counter" model so cert assertions can
// distinguish SR/RR (regular reporting) from feedback messages
// (PLI/FIR/NACK) and from session-termination (BYE).
type RTCPTypeCounts struct {
	SR    int // RFC 3550 Sender Report
	RR    int // RFC 3550 Receiver Report
	SDES  int // RFC 3550 Source Description
	BYE   int // RFC 3550 Goodbye
	PLI   int // RFC 4585 Picture Loss Indication (PSFB)
	FIR   int // RFC 5104 Full Intra Request (PSFB)
	NACK  int // RFC 4585 Generic NACK (RTPFB)
	Other int // any RTCP type not enumerated above (APP, XR, REMB, TCC, ...)
}

// Total returns the sum across all RTCP types, equivalent to the
// pre-cluster-5 single-counter value.
func (c RTCPTypeCounts) Total() int {
	return c.SR + c.RR + c.SDES + c.BYE + c.PLI + c.FIR + c.NACK + c.Other
}

// Stats is a snapshot of accumulated media statistics for one participant leg.
type Stats struct {
	Participant string
	Duration    time.Duration
	SSRCRecv    []uint32
	SSRCSent    []uint32
	PacketsRecv int
	PacketsSent int
	RTCPRecv    RTCPTypeCounts
	RTCPSent    RTCPTypeCounts
	// RTCPSourcesRecv / Sent record the set of source SSRCs that
	// originated RTCP packets in each direction (the SSRC field on
	// SR/RR, the SenderSSRC on feedback packets, or each chunk SSRC
	// on SDES). Used by the cross-leg passthrough check to require
	// SSRC continuity from leg A's sent set to leg B's received set
	// — without this, count-only passthrough silently accepts an SBC
	// that terminates one stream's RTCP and regenerates it with a
	// fresh SSRC (cert §11.3.6 transcoding-on case).
	RTCPSourcesRecv map[uint32]int
	RTCPSourcesSent map[uint32]int
	EnergyRecv      float64
	EnergySent      float64
	CNDetected      bool
	Clipping        bool
}
