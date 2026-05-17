// Package media provides per-participant RTP/RTCP statistics collection
// and media-quality check evaluation for sipmaid test scenarios.
package media

import "time"

// Stats is a snapshot of accumulated media statistics for one participant leg.
type Stats struct {
	Participant string
	Duration    time.Duration
	SSRCRecv    []uint32
	SSRCSent    []uint32
	PacketsRecv int
	PacketsSent int
	RTCPRecv    int
	RTCPSent    int
	EnergyRecv  float64
	EnergySent  float64
	CNDetected  bool
	Clipping    bool
}
