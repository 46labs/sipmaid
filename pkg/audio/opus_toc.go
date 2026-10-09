package audio

import (
	"errors"
	"fmt"
	"time"
)

// OpusPacketDuration reads the packet's duration from its TOC byte (RFC
// 6716 §3.1): the configuration gives the frame size, the code the frame
// count (code 3 carries it in the next byte). RTP timestamps advance by
// this duration at 48 kHz (RFC 7587 §4.1).
func OpusPacketDuration(packet []byte) (time.Duration, error) {
	if len(packet) == 0 {
		return 0, errors.New("opus: empty packet")
	}
	toc := packet[0]
	config := toc >> 3
	var frame time.Duration
	switch {
	case config <= 11: // SILK-only: 10, 20, 40, 60 ms in groups of four
		frame = []time.Duration{10, 20, 40, 60}[config%4] * time.Millisecond
	case config <= 15: // hybrid: 10, 20 ms in groups of two
		frame = []time.Duration{10, 20}[config%2] * time.Millisecond
	default: // CELT-only: 2.5, 5, 10, 20 ms in groups of four
		frame = []time.Duration{2500, 5000, 10000, 20000}[(config-16)%4] * time.Microsecond
	}
	frames := 1
	switch toc & 0x03 {
	case 1, 2:
		frames = 2
	case 3:
		if len(packet) < 2 {
			return 0, errors.New("opus: code 3 packet without frame count byte")
		}
		frames = int(packet[1] & 0x3f)
		if frames == 0 {
			return 0, errors.New("opus: code 3 packet with zero frames")
		}
	}
	d := frame * time.Duration(frames)
	if d > 120*time.Millisecond {
		return 0, fmt.Errorf("opus: packet duration %s exceeds 120 ms", d)
	}
	return d, nil
}
