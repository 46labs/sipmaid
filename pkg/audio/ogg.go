package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// OpusPackets demuxes an Ogg Opus stream (RFC 7845) into its Opus packets,
// in order, skipping the OpusHead and OpusTags headers. Packets are
// reassembled across pages per the Ogg lacing rules (RFC 3533 §6): a
// segment of 255 bytes continues in the next segment, and a page whose
// last packet is unterminated continues on the next page.
func OpusPackets(r io.Reader) ([][]byte, error) {
	var packets [][]byte
	var partial []byte
	headers := 0
	for pageNo := 0; ; pageNo++ {
		var hdr [27]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) && pageNo > 0 {
				break
			}
			if errors.Is(err, io.ErrUnexpectedEOF) && pageNo > 0 {
				return nil, fmt.Errorf("ogg: truncated page %d header", pageNo)
			}
			return nil, fmt.Errorf("ogg: page %d: %w", pageNo, err)
		}
		if string(hdr[:4]) != "OggS" {
			return nil, fmt.Errorf("ogg: page %d: bad capture pattern %q", pageNo, hdr[:4])
		}
		if hdr[4] != 0 {
			return nil, fmt.Errorf("ogg: page %d: unsupported stream structure version %d", pageNo, hdr[4])
		}
		continued := hdr[5]&0x01 != 0
		if continued != (partial != nil) {
			return nil, fmt.Errorf("ogg: page %d: continuation flag %v but partial packet %v", pageNo, continued, partial != nil)
		}
		nSeg := int(hdr[26])
		lacing := make([]byte, nSeg)
		if _, err := io.ReadFull(r, lacing); err != nil {
			return nil, fmt.Errorf("ogg: page %d: lacing table: %w", pageNo, err)
		}
		total := 0
		for _, l := range lacing {
			total += int(l)
		}
		body := make([]byte, total)
		if _, err := io.ReadFull(r, body); err != nil {
			return nil, fmt.Errorf("ogg: page %d: body: %w", pageNo, err)
		}
		// CRC is not checked: the files are test assets read from disk.
		_ = binary.LittleEndian.Uint32(hdr[22:26])

		off := 0
		for _, l := range lacing {
			partial = append(partial, body[off:off+int(l)]...)
			off += int(l)
			if l == 255 {
				continue // packet continues in the next segment
			}
			pkt := partial
			partial = nil
			if headers < 2 {
				if headers == 0 && !bytes.HasPrefix(pkt, []byte("OpusHead")) {
					return nil, errors.New("ogg: first packet is not OpusHead")
				}
				if headers == 1 && !bytes.HasPrefix(pkt, []byte("OpusTags")) {
					return nil, errors.New("ogg: second packet is not OpusTags")
				}
				headers++
				continue
			}
			if len(pkt) == 0 {
				continue // a zero-length packet carries no Opus frame
			}
			packets = append(packets, pkt)
		}
		if partial != nil && len(partial) == 0 {
			partial = nil
		}
	}
	if partial != nil {
		return nil, errors.New("ogg: stream ends inside a packet")
	}
	if headers < 2 {
		return nil, errors.New("ogg: stream has no Opus headers")
	}
	if len(packets) == 0 {
		return nil, errors.New("ogg: stream has no audio packets")
	}
	return packets, nil
}
