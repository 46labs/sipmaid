package endpoint

import (
	"sync"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"

	"github.com/46labs/sipmaid/pkg/audio"
	sipmedia "github.com/46labs/sipmaid/pkg/media"
)

var _ AudioRTPObserver = (*sipmedia.Collector)(nil)

// codecAudioG722 is G.722 at 64 kbit/s on its static payload type. Its RTP
// clock is 8000 Hz although it samples at 16 kHz (RFC 3551 §4.5.2).
var codecAudioG722 = media.Codec{PayloadType: 9, SampleRate: 8000, SampleDur: 20 * time.Millisecond, NumChannels: 1, Name: "G722"}

// g722Streams decodes a call's G.722 RTP, received and sent, for the step
// that observes or records it. G.722 is ADPCM: a decoder follows its stream
// only from the stream's first packet, so each SSRC keeps one decoder for
// the call, fed every packet whether a step is watching or not.
type g722Streams struct {
	mu   sync.Mutex
	recv map[uint32]*audio.G722Decoder
	sent map[uint32]*audio.G722Decoder
}

// decode returns the audio of a G.722 packet, nil for any other.
func (s *g722Streams) decode(sent bool, pkt *rtp.Packet) []int16 {
	if pkt.PayloadType != codecAudioG722.PayloadType || len(pkt.Payload) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	streams := &s.recv
	if sent {
		streams = &s.sent
	}
	if *streams == nil {
		*streams = map[uint32]*audio.G722Decoder{}
	}
	dec := (*streams)[pkt.SSRC]
	if dec == nil {
		dec = audio.NewG722Decoder()
		(*streams)[pkt.SSRC] = dec
	}
	return dec.Decode(pkt.Payload)
}

// wavEncoder returns the frameEncoder for a WAV frame the call sends on pt:
// for G.722 the call's one encoder. Caller holds c.sendMu.
func (c *call) wavEncoder(pt uint8) (frameEncoder, error) {
	if pt != codecAudioG722.PayloadType {
		return g711Encoder(pt)
	}
	if c.g722 == nil {
		c.g722 = audio.NewG722Encoder()
	}
	return c.g722.EncodeTo, nil
}

// AudioRTPObserver is an RTPObserver that also takes the audio the call
// decoded for a packet: G.722 (g722Streams). Such a packet reaches
// OnRTPReadAudio or OnRTPWriteAudio in place of OnRTPRead or OnRTPWrite.
type AudioRTPObserver interface {
	RTPObserver
	OnRTPReadAudio(pkt *rtp.Packet, pcm []int16, ts time.Time)
	OnRTPWriteAudio(pkt *rtp.Packet, pcm []int16, ts time.Time)
}

// notifyRead hands o a received packet, with its audio when it has some and
// o takes it.
func notifyRead(o RTPObserver, pkt *rtp.Packet, pcm []int16, ts time.Time) {
	if a, ok := o.(AudioRTPObserver); ok && pcm != nil {
		a.OnRTPReadAudio(pkt, pcm, ts)
		return
	}
	o.OnRTPRead(pkt, ts)
}

// notifyWrite hands o a sent packet, with its audio when it has some and o
// takes it.
func notifyWrite(o RTPObserver, pkt *rtp.Packet, pcm []int16, ts time.Time) {
	if a, ok := o.(AudioRTPObserver); ok && pcm != nil {
		a.OnRTPWriteAudio(pkt, pcm, ts)
		return
	}
	o.OnRTPWrite(pkt, ts)
}
