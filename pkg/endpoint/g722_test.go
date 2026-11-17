package endpoint

import (
	"context"
	"encoding/binary"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sipaudio "github.com/46labs/sipmaid/pkg/audio"
	sipmedia "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
)

// g722Tone codes frames 20 ms frames of a 1 kHz tone at peak 6000 with enc.
func g722Tone(t *testing.T, enc frameEncoder, frames int) [][]byte {
	t.Helper()
	out := make([][]byte, frames)
	pcm := make([]byte, 320)
	for f := range out {
		for i := range 160 {
			s := int16(6000 * math.Sin(2*math.Pi*1000*float64(f*160+i)/8000))
			binary.LittleEndian.PutUint16(pcm[2*i:], uint16(s)) //nolint:gosec // PCM16 reinterprets the bits
		}
		out[f] = make([]byte, 160)
		n, err := enc(out[f], pcm)
		require.NoError(t, err)
		require.Equal(t, 160, n)
	}
	return out
}

func peak16(pcm []int16) int {
	p := 0
	for _, s := range pcm {
		p = max(p, int(math.Abs(float64(s))))
	}
	return p
}

// g722Streams keeps a decoder per SSRC and direction for the call: a stream
// decodes at its level from its first packet on, a second SSRC gets its own
// decoder, and other payload types, a session that did not negotiate G.722,
// and late packets are left out.
func TestG722StreamsKeepEachDecoder(t *testing.T) {
	t.Parallel()
	g722 := []media.Codec{codecAudioG722, media.CodecTelephoneEvent8000}
	pkt := func(ssrc uint32, seq uint16, pt uint8, payload []byte) *rtp.Packet {
		return &rtp.Packet{Header: rtp.Header{PayloadType: pt, SSRC: ssrc, SequenceNumber: seq}, Payload: payload}
	}
	frames := g722Tone(t, sipaudio.NewG722Encoder().EncodeTo, 40)
	var s g722Streams
	for _, sent := range []bool{false, true} {
		for i, f := range frames {
			pcm := s.decode(sent, pkt(1, uint16(65530+i), 9, f), g722) //nolint:gosec // wraps on purpose
			require.Len(t, pcm, 160)
			if i >= 5 {
				assert.InDelta(t, 6000, peak16(pcm), 300, "sent=%v frame %d", sent, i)
			}
		}
	}
	// SSRC 2 starts mid-tone: its own decoder, not SSRC 1's adapted one.
	pcm := s.decode(false, pkt(2, 0, 9, frames[30]), g722)
	assert.Less(t, peak16(pcm), 3000, "a new stream's decoder starts at rest")
	assert.Nil(t, s.decode(false, pkt(1, 40, 0, frames[0]), g722), "PCMU")
	assert.Nil(t, s.decode(false, pkt(1, 40, 9, nil), g722), "empty payload")
	assert.Nil(t, s.decode(false, pkt(3, 0, 9, frames[0]), []media.Codec{media.CodecAudioUlaw}), "G.722 not negotiated")
	for _, seq := range []uint16{33, 20} {
		late := s.decode(false, pkt(1, seq, 9, frames[39]), g722)
		assert.NotNil(t, late, "a duplicate or late packet is G.722 all the same")
		assert.Empty(t, late, "but no samples: it stays out of the decoder")
	}
	assert.Len(t, s.decode(false, pkt(1, 34, 9, frames[0]), g722), 160, "the stream continues past them")
}

// The call's WAV encoder for G.722 is one encoder per writer across plays:
// frames coded through two lookups decode as one stream, and a new writer, a
// new SSRC, starts a new stream. G.711 gets its encoder, and a payload type
// sipmaid does not encode is refused.
func TestCallWAVEncoderKeepsStream(t *testing.T) {
	t.Parallel()
	c := &call{}
	w1, w2 := &media.RTPPacketWriter{}, &media.RTPPacketWriter{}
	first, err := c.wavEncoder(w1, 9)
	require.NoError(t, err)
	a := g722Tone(t, first, 20)
	second, err := c.wavEncoder(w1, 9)
	require.NoError(t, err)
	b := g722Tone(t, second, 20)
	dec := sipaudio.NewG722Decoder()
	for i, f := range append(a, b...) {
		if pcm := dec.Decode(f); i >= 5 {
			assert.InDelta(t, 6000, peak16(pcm), 600, "frame %d", i)
		}
	}
	third, err := c.wavEncoder(w2, 9)
	require.NoError(t, err)
	dec = sipaudio.NewG722Decoder()
	for i, f := range g722Tone(t, third, 20) {
		if pcm := dec.Decode(f); i >= 5 {
			assert.InDelta(t, 6000, peak16(pcm), 600, "new writer, frame %d", i)
		}
	}
	_, err = c.wavEncoder(w1, 0)
	require.NoError(t, err, "PCMU")
	_, err = c.wavEncoder(w1, 8)
	require.NoError(t, err, "PCMA")
	_, err = c.wavEncoder(w1, 18)
	require.Error(t, err, "G.729")
}

// audioRecorder is an AudioRTPObserver that keeps what reached it.
type audioRecorder struct {
	mu                        sync.Mutex
	read, write               int
	readAudio, writeAudio     int
	lastReadPCM, lastWritePCM []int16
}

func (r *audioRecorder) OnRTPRead(*rtp.Packet, time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.read++
}

func (r *audioRecorder) OnRTPWrite(*rtp.Packet, time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.write++
}

func (r *audioRecorder) OnRTPReadAudio(_ *rtp.Packet, pcm []int16, _ time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.readAudio++
	r.lastReadPCM = pcm
}

func (r *audioRecorder) OnRTPWriteAudio(_ *rtp.Packet, pcm []int16, _ time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writeAudio++
	r.lastWritePCM = pcm
}

// plainRecorder counts the plain notifications only.
type plainRecorder struct {
	mu          sync.Mutex
	read, write int
}

func (r *plainRecorder) OnRTPRead(*rtp.Packet, time.Time) {
	r.mu.Lock()
	r.read++
	r.mu.Unlock()
}

func (r *plainRecorder) OnRTPWrite(*rtp.Packet, time.Time) {
	r.mu.Lock()
	r.write++
	r.mu.Unlock()
}

// Decoded audio reaches an AudioRTPObserver through the fan-out and the
// arrival filter, and a plain observer beside it gets the packet as before;
// a packet without audio reaches both plainly, and arrivedSince still drops
// what arrived before it.
func TestNotifyAudio(t *testing.T) {
	t.Parallel()
	now := time.Now()
	audioObs, plainObs := &audioRecorder{}, &plainRecorder{}
	obs := fanoutRTPObserver{arrivedSince{RTPObserver: audioObs, since: now}, plainObs, nil}
	pkt := &rtp.Packet{Header: rtp.Header{PayloadType: 9}, Payload: []byte{1}}
	pcm := []int16{42}

	notifyRead(obs, pkt, pcm, now)
	notifyWrite(obs, pkt, pcm, now)
	notifyRead(obs, pkt, nil, now)
	notifyWrite(obs, pkt, nil, now)
	notifyRead(obs, pkt, pcm, now.Add(-time.Second))

	assert.Equal(t, 1, audioObs.readAudio)
	assert.Equal(t, 1, audioObs.writeAudio)
	assert.Equal(t, pcm, audioObs.lastReadPCM)
	assert.Equal(t, pcm, audioObs.lastWritePCM)
	assert.Equal(t, 1, audioObs.read, "a packet without audio arrives plainly")
	assert.Equal(t, 1, audioObs.write)
	assert.Equal(t, 3, plainObs.read, "the plain observer gets every read, the early one included")
	assert.Equal(t, 2, plainObs.write)
}

// A G.722 call on loopback: the offer carries G722/8000, and a WAV played
// twice with a gap between (two sends) arrives as one stream. With a fresh
// encoder for the second play the far decoder, adapted to the first, would
// read its first frames several times too loud.
func TestG722LoopbackCall(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	g722 := types.Participant{Codec: "g722"}
	p := newPair(t, ctx, withUAC(g722), withUAS(g722), negotiated("G722"))
	uac, uas := p.UAC, p.UAS
	assert.Contains(t, string(uas.RemoteNegotiatedSDP()), "a=rtpmap:9 G722/8000")
	assert.Equal(t, "G722", uas.NegotiatedCodec())

	collector := sipmedia.New("UAS")
	uas.SetRTPObserver(collector)
	collector.Start()
	rec := filepath.Join(t.TempDir(), "rec.wav")
	require.NoError(t, uas.RecordAudio(ctx, rec))
	const tone = "../../audio/tone-1khz.wav"
	playback := sipaudio.Playback{Count: 2, Gap: 60 * time.Millisecond}
	require.NoError(t, uac.PlayAudio(ctx, tone, playback))
	out, err := uas.StopRecording()
	require.NoError(t, err)
	collector.Stop()

	ref, _, err := sipaudio.ReadWAVPCM(tone)
	require.NoError(t, err)
	got, rate, err := sipaudio.ReadWAVPCM(out)
	require.NoError(t, err)
	require.Equal(t, 8000, rate)
	refPeak, gotPeak, loud := 0, 0, 0
	for i := 0; i+1 < len(ref); i += 2 {
		refPeak = max(refPeak, int(math.Abs(float64(int16(binary.LittleEndian.Uint16(ref[i:])))))) //nolint:gosec // PCM16 reinterprets the bits
	}
	for i := 0; i+1 < len(got); i += 2 {
		s := int(math.Abs(float64(int16(binary.LittleEndian.Uint16(got[i:]))))) //nolint:gosec // PCM16 reinterprets the bits
		gotPeak = max(gotPeak, s)
		if s > refPeak*9/10 {
			loud++
		}
	}
	assert.Less(t, gotPeak, refPeak*11/10, "no frame above the tone's level (peak %d, tone %d)", gotPeak, refPeak)
	assert.Greater(t, loud, 1000, "the tone arrives at its level")

	score, err := sipaudio.CompareWAVFiles(tone, out, playback)
	require.NoError(t, err)
	assert.Greater(t, score, 0.9, "both plays match the WAV")

	stats := collector.Stats()
	assert.Greater(t, stats.EnergyRecv, 10.0, "energy read from G.722")
	assert.Zero(t, stats.VoicedRecv, "decoded, not counted as opaque")
	assert.False(t, stats.FirstSoundRecv.IsZero())
	assert.False(t, strings.Contains(string(uac.RemoteNegotiatedSDP()), "PCMU"), "the answer narrows to G.722")
}
