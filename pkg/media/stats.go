// Package media provides per-participant RTP/RTCP statistics collection
// and media-quality check evaluation for sipmaid test scenarios.
package media

import (
	"fmt"
	"time"
)

// RTCPTypeCounts breaks down RTCP packets observed in one direction
// (read or write) by type, so assertions tell reports (SR, RR) from
// feedback (PLI, FIR, NACK) and BYE.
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

// Total returns the sum across all RTCP types.
func (c RTCPTypeCounts) Total() int {
	return c.SR + c.RR + c.SDES + c.BYE + c.PLI + c.FIR + c.NACK + c.Other
}

// DTMFEvent is one telephone-event (RFC 4733 / RFC 2833) digit observed
// on the receive side. Multiple RTP packets carrying the same digit
// (start + intermediate + end packets with the same RTP timestamp)
// collapse into a single DTMFEvent entry; Duration tracks the largest
// value reported across those packets, and EndOfEvent latches true when
// the final (E=1) packet is seen. `@assert.media dtmf_telephone_event`
// reads it.
type DTMFEvent struct {
	Event          uint8  // event code: 0-9='0'-'9', 10='*', 11='#', 12-15='A'-'D', 16=flash
	Duration       uint16 // duration in RTP timebase (typically 8000 Hz)
	EndOfEvent     bool   // true once the final packet for this event was observed
	Volume         uint8  // dBm0 absolute value (0-63)
	SSRC           uint32 // sender SSRC
	StartTimestamp uint32 // RTP timestamp shared by every packet of the event
	PayloadType    uint8  // dynamic PT used by this stream (96-127)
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
	// RTCPRoundTrips counts received report blocks about this participant's
	// SSRC whose LSR echoes an SR it sent in the window.
	RTCPRoundTrips int
	// RTCPBlocksRecv counts the received report blocks by the SSRC each
	// names. RTCPLossyRecv counts those with fraction lost or cumulative
	// lost above 0, and RTCPFirstLoss describes the first of them.
	RTCPBlocksRecv map[uint32]int
	RTCPLossyRecv  int
	RTCPFirstLoss  string
	RTCPSent       RTCPTypeCounts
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
	// VoicedRecv / VoicedSent count packets of a codec the collector cannot
	// decode (Opus, for one) whose payload is larger than a silence or DTX
	// frame. Energy stays zero for those codecs; this is the evidence that
	// sound flowed.
	VoicedRecv int
	VoicedSent int
	// OpaqueCodec is set by the runner when the leg negotiated a codec other
	// than G.711, so that VoicedRecv / VoicedSent may stand in for energy. A
	// G.711 leg on a dynamic payload type keeps the energy requirement.
	OpaqueCodec bool
	CNDetected  bool
	// CNRecv and AudioRecv count received CN and audio-codec packets.
	CNRecv    int
	AudioRecv int
	// NegotiatedAudioRecv counts audio received on a negotiated audio type;
	// before a committed session it is AudioRecv.
	NegotiatedAudioRecv int
	// CNInSpeech counts received CN packets that took an audio frame's slot:
	// audio packets one sequence number before and after on their SSRC, each
	// one frame step from it in timestamp. CNInSpeechSeq and CNInSpeechSSRC
	// name the first.
	CNInSpeech     int
	CNInSpeechSeq  uint16
	CNInSpeechSSRC uint32
	// CNSent is true when this endpoint ATTEMPTED to emit at least one
	// RFC 3389 Comfort Noise (PT 13) RTP packet. It is set by
	// Collector.OnRTPWrite, which (per endpoint.RTPObserver semantics)
	// fires for every WriteRTP attempt — including the diago codec-
	// mismatch path that always succeeds on the wire, AND the rarer
	// real-network-error path that does not. Scenarios read CNSent as
	// "the sender intended to emit CN". It is no proof of wire delivery,
	// and neither is the pcap, which records failed writes too.
	CNSent   bool
	Clipping bool
	// LevelsRecv is the level of each received audio packet with samples in
	// the first 200 ms of the step, in arrival order (level_steady).
	LevelsRecv []PacketLevel

	// FirstSoundRecv and FirstSoundSent are when the first packet carrying
	// sound was received and sent; zero for none.
	FirstSoundRecv, FirstSoundSent time.Time

	// PayloadRecv / PayloadSent count RTP packets by payload type.
	PayloadRecv map[uint8]int
	PayloadSent map[uint8]int

	// DTMFEvents is the receive-side telephone-event log for this leg.
	// Insertion order is preserved: the first time a
	// new (SSRC, StartTimestamp) pair is seen the event is appended;
	// subsequent packets for the same pair update the existing entry.
	DTMFEvents []DTMFEvent

	// LocalSDPRTCPMux and RemoteSDPRTCPMux are true when the endpoint's
	// negotiated local and remote SDP carry `a=rtcp-mux`. Set by the runner.
	LocalSDPRTCPMux  bool
	RemoteSDPRTCPMux bool

	// RTCPOnRTPPort counts RTCP that arrived on the RTP port over the call,
	// from an endpoint with rtcp_mux=true. Set by the runner.
	RTCPOnRTPPort int64

	// SRTP counts the step's inbound datagrams on an srtp=sdes endpoint by
	// whether they authenticated under the committed remote key. Set by the
	// runner.
	SRTP SRTPCounts

	// Continuity is the rtp_continuous window this step took; nil when the
	// call is not tracked.
	Continuity *ContinuityWindow

	// Frames is the frames_in_order window this step took; nil when the
	// call's frames are not tracked.
	Frames *FramesWindow

	// Sources is every SSRC the call received from its start, with packet
	// counts, for ssrc_constant; nil when the call is not tracked.
	Sources []SSRCCount
}

// SRTPCounts are inbound RTP and RTCP datagrams by whether they
// authenticated under the committed remote SDES key.
type SRTPCounts struct {
	RTPOK, RTPBad, RTCPOK, RTCPBad int64
	// RTP is every RTP datagram that reached the RTP port, authenticated or
	// not, with or without SDES (rtp_absent).
	RTP int64
}

func (c SRTPCounts) String() string {
	return fmt.Sprintf("srtp ok=%d bad=%d srtcp ok=%d bad=%d", c.RTPOK, c.RTPBad, c.RTCPOK, c.RTCPBad)
}

// Sub is c's counts since base.
func (c SRTPCounts) Sub(base SRTPCounts) SRTPCounts {
	return SRTPCounts{c.RTPOK - base.RTPOK, c.RTPBad - base.RTPBad, c.RTCPOK - base.RTCPOK, c.RTCPBad - base.RTCPBad, c.RTP - base.RTP}
}
