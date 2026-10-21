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

// parseDTMFEvents decodes pkt as RFC 4733 telephone-event records, one
// DTMFEvent per 4-byte block (§2.5 allows several per packet), or returns
// nil when it is not one. Detection is a heuristic, so no negotiated payload
// type reaches the Collector: a dynamic PT (96-127), a payload of N×4 bytes,
// and every block with the R bit clear and event <= 16. A non-DTMF stream of
// that shape would match (CN remapped off PT 13, synthetic payloads); RED's
// F bit and Opus DTX's 1-2 byte frames keep those out. Requiring R clear is
// stricter than §2.3.1, which says to ignore it.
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
	for i := range nBlocks {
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
