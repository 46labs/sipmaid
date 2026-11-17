package audio

import (
	"encoding/binary"
	"fmt"

	"github.com/gotranspile/g722"
)

// G.722 at 64 kbit/s, coded from and to 8 kHz PCM16: the lower sub-band
// only, so a 20 ms frame is 160 samples, 160 bytes and 160 ticks of the
// codec's 8000 Hz RTP clock (RFC 3551 §4.5.2). The bitstream is standard
// G.722; a 16 kHz decoder reads it at the same level.
//
// G.722 is ADPCM: encoder and decoder each adapt to the audio so far, and a
// decoder only follows an encoder that has coded every frame since both
// started. Keep one G722Encoder per stream sent and one G722Decoder per
// stream received, for the whole stream.

// G722Encoder codes little-endian PCM16 at 8 kHz to G.722.
type G722Encoder struct {
	enc *g722.Encoder
	pcm []int16
}

// NewG722Encoder returns an encoder at the start of a stream.
func NewG722Encoder() *G722Encoder {
	return &G722Encoder{enc: g722.NewEncoder(g722.Rate64000, g722.FlagSampleRate8000)}
}

// EncodeTo codes lpcm into dst, a byte per sample, and returns the bytes
// written. It has the signature of diago's PCMEncoder.EncoderTo.
func (e *G722Encoder) EncodeTo(dst, lpcm []byte) (int, error) {
	n := len(lpcm) / 2
	if len(dst) < n {
		return 0, fmt.Errorf("g722 encode: %d bytes of room for %d samples", len(dst), n)
	}
	e.pcm = e.pcm[:0]
	for i := range n {
		e.pcm = append(e.pcm, int16(binary.LittleEndian.Uint16(lpcm[2*i:]))) //nolint:gosec // PCM16 reinterprets the bits
	}
	return e.enc.Encode(dst, e.pcm), nil
}

// G722Decoder decodes G.722 to PCM16 at 8 kHz.
type G722Decoder struct {
	dec *g722.Decoder
}

// NewG722Decoder returns a decoder at the start of a stream.
func NewG722Decoder() *G722Decoder {
	return &G722Decoder{dec: g722.NewDecoder(g722.Rate64000, g722.FlagSampleRate8000)}
}

// Decode returns the samples of one packet's payload, a sample per byte.
func (d *G722Decoder) Decode(payload []byte) []int16 {
	pcm := make([]int16, len(payload))
	return pcm[:d.dec.Decode(pcm, payload)]
}
