package audio

import (
	"bytes"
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
	var d oggDemux
	for pageNo := 0; ; pageNo++ {
		p, err := readOggPage(r, pageNo)
		if err != nil {
			if errors.Is(err, io.EOF) && pageNo > 0 {
				break
			}
			return nil, err
		}
		if p.continued != (d.partial != nil) {
			return nil, fmt.Errorf("ogg: page %d: continuation flag %v but partial packet %v", pageNo, p.continued, d.partial != nil)
		}
		if err := d.pushPage(p); err != nil {
			return nil, err
		}
	}
	return d.finish()
}

// oggPageData is one Ogg page: its lacing table and body. The CRC is not
// checked: the files are test assets read from disk.
type oggPageData struct {
	continued bool
	lacing    []byte
	body      []byte
}

// readOggPage reads the next page. io.EOF at a page boundary is returned as
// is; a truncated page is an error.
func readOggPage(r io.Reader, pageNo int) (oggPageData, error) {
	var hdr [27]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) && pageNo > 0 {
			return oggPageData{}, fmt.Errorf("ogg: truncated page %d header", pageNo)
		}
		if errors.Is(err, io.EOF) && pageNo > 0 {
			return oggPageData{}, io.EOF
		}
		return oggPageData{}, fmt.Errorf("ogg: page %d: %w", pageNo, err)
	}
	if string(hdr[:4]) != "OggS" {
		return oggPageData{}, fmt.Errorf("ogg: page %d: bad capture pattern %q", pageNo, hdr[:4])
	}
	if hdr[4] != 0 {
		return oggPageData{}, fmt.Errorf("ogg: page %d: unsupported stream structure version %d", pageNo, hdr[4])
	}
	p := oggPageData{continued: hdr[5]&0x01 != 0, lacing: make([]byte, int(hdr[26]))}
	if _, err := io.ReadFull(r, p.lacing); err != nil {
		return oggPageData{}, fmt.Errorf("ogg: page %d: lacing table: %w", pageNo, err)
	}
	total := 0
	for _, l := range p.lacing {
		total += int(l)
	}
	p.body = make([]byte, total)
	if _, err := io.ReadFull(r, p.body); err != nil {
		return oggPageData{}, fmt.Errorf("ogg: page %d: body: %w", pageNo, err)
	}
	return p, nil
}

// oggDemux reassembles packets from pages: partial is the packet under
// construction, headers counts the OpusHead and OpusTags packets consumed.
type oggDemux struct {
	packets [][]byte
	partial []byte
	headers int
}

// pushPage walks a page's segments, completing a packet at every segment
// shorter than 255 bytes.
func (d *oggDemux) pushPage(p oggPageData) error {
	off := 0
	for _, l := range p.lacing {
		d.partial = append(d.partial, p.body[off:off+int(l)]...)
		off += int(l)
		if l == 255 {
			continue // packet continues in the next segment
		}
		pkt := d.partial
		d.partial = nil
		if err := d.pushPacket(pkt); err != nil {
			return err
		}
	}
	if d.partial != nil && len(d.partial) == 0 {
		d.partial = nil
	}
	return nil
}

// pushPacket files a completed packet: the first two must be the Opus
// headers, a zero-length packet carries no frame, the rest are audio.
func (d *oggDemux) pushPacket(pkt []byte) error {
	switch d.headers {
	case 0:
		if !bytes.HasPrefix(pkt, []byte("OpusHead")) {
			return errors.New("ogg: first packet is not OpusHead")
		}
	case 1:
		if !bytes.HasPrefix(pkt, []byte("OpusTags")) {
			return errors.New("ogg: second packet is not OpusTags")
		}
	default:
		if len(pkt) > 0 {
			d.packets = append(d.packets, pkt)
		}
		return nil
	}
	d.headers++
	return nil
}

// finish checks that the stream ended at a packet boundary and carried
// headers and audio.
func (d *oggDemux) finish() ([][]byte, error) {
	if d.partial != nil {
		return nil, errors.New("ogg: stream ends inside a packet")
	}
	if d.headers < 2 {
		return nil, errors.New("ogg: stream has no Opus headers")
	}
	if len(d.packets) == 0 {
		return nil, errors.New("ogg: stream has no audio packets")
	}
	return d.packets, nil
}
