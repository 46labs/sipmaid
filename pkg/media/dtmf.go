package media

import "github.com/pion/rtp"

// RFC 4733 (which obsoletes RFC 2833) telephone-event payload format:
//
//	 0                   1                   2                   3
//	 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
//	+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
//	|     event     |E|R| volume    |          duration             |
//	+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
//
// event:    0-15 = '0'-'9','*','#','A'-'D'; 16 = flash (RFC 4733 §3.2)
// E:        end-of-event marker (bit 7 of byte 1)
// R:        reserved, MUST be 0 (bit 6 of byte 1)
// volume:   power level in dBm0 absolute value (bits 0-5 of byte 1; 0-63)
// duration: in RTP timebase (typically 8000 Hz)
const (
	dtmfPayloadLen      = 4
	dtmfPTMin           = 96  // RFC 3551 §6 dynamic PT range start
	dtmfPTMax           = 127 // RFC 3551 §6 dynamic PT range end
	dtmfEventMax        = 16  // RFC 4733 §3.2 + flash extension
	dtmfReservedBitMask = 0x40
	dtmfEndOfEventMask  = 0x80
	dtmfVolumeMask      = 0x3F
)

// parseDTMFEvents attempts to decode pkt as one or more RFC 4733
// telephone-event records. Returns nil when the packet is not a
// well-formed DTMF packet; otherwise returns one DTMFEvent per 4-byte
// block in the payload (RFC 4733 §2.5 permits packed payloads —
// "multiple events MAY be encoded in a single RTP packet").
//
// Detection is HEURISTIC: any RTP packet with PT in the dynamic range
// (96-127) AND a payload length that is a positive multiple of 4 AND
// every 4-byte block satisfies the telephone-event shape (R bit clear,
// event <= 16) is treated as DTMF. This avoids plumbing the negotiated
// SDP a=rtpmap PT through the Collector at the cost of accepting any
// dynamic-PT stream that happens to satisfy the payload shape across
// every block.
//
// False-positive surface (codex round 5 finding):
//
//   - A non-DTMF dynamic-PT stream that happens to carry exactly 4
//     bytes (or N×4) per packet AND whose byte-1 bit-6 is clear AND
//     whose byte-0 is 0-16 would trip detection. The realistic
//     candidates are RFC 3389 CN remapped to a dynamic PT (rare; CN is
//     normally at static PT 13) and synthetic test payloads. RED (RFC
//     2198) is naturally excluded: its redundancy header has the F bit
//     set (byte-0 ≥ 0x80), which always exceeds dtmfEventMax. Standard
//     Opus DTX frames are 1-2 bytes, not 4.
//
//   - The R-bit-clear check is technically tighter than RFC 4733 §2.3.1
//     ("the receiver MUST ignore" the R bit). We keep it as a heuristic
//     discriminator — it's the cheapest way to reject non-DTMF traffic
//     that happens to share the 4-byte shape. A spec-conformant
//     evaluator (one that processes packets, not classifies streams)
//     would not gate on R; sub-cycle #4's purpose is the latter.
//
// SDP-plumbed PT detection is a deliberate non-goal for sub-cycle #4
// — see plan decision record. A hybrid path (prefer SDP PT, fall back
// to heuristic) is the right escalation if a real cert scenario
// surfaces a collision.
func parseDTMFEvents(pkt *rtp.Packet) []DTMFEvent {
	if pkt == nil {
		return nil
	}
	pt := pkt.PayloadType
	if pt < dtmfPTMin || pt > dtmfPTMax {
		return nil
	}
	if len(pkt.Payload) == 0 || len(pkt.Payload)%dtmfPayloadLen != 0 {
		return nil
	}

	nBlocks := len(pkt.Payload) / dtmfPayloadLen
	events := make([]DTMFEvent, 0, nBlocks)
	for i := 0; i < nBlocks; i++ {
		off := i * dtmfPayloadLen
		event := pkt.Payload[off]
		if event > dtmfEventMax {
			return nil // any malformed block invalidates the whole packet
		}
		if pkt.Payload[off+1]&dtmfReservedBitMask != 0 {
			return nil
		}
		endOfEvent := pkt.Payload[off+1]&dtmfEndOfEventMask != 0
		volume := pkt.Payload[off+1] & dtmfVolumeMask
		duration := uint16(pkt.Payload[off+2])<<8 | uint16(pkt.Payload[off+3])
		events = append(events, DTMFEvent{
			Event:          event,
			Duration:       duration,
			EndOfEvent:     endOfEvent,
			Volume:         volume,
			SSRC:           pkt.SSRC,
			StartTimestamp: pkt.Timestamp,
			PayloadType:    pt,
		})
	}
	return events
}

// dtmfEventKey uniquely identifies one DTMF event for aggregation.
// RFC 4733 §2.5: all packets of one event share the same RTP timestamp.
// SSRC is included so concurrent streams from different sources don't
// merge their events.
type dtmfEventKey struct {
	ssrc      uint32
	timestamp uint32
}
