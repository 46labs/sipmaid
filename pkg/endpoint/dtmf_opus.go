package endpoint

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/emiago/diago/media"

	"github.com/46labs/sipmaid/pkg/audio"
	sipmedia "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/sdp"
)

// codecsFor maps the participant codec attribute to diago's codec list.
// Empty keeps diago's default; nil with no error means "keep".
func codecsFor(name string) ([]media.Codec, error) {
	switch strings.ToLower(name) {
	case "":
		return nil, nil
	case "pcmu":
		return []media.Codec{media.CodecAudioUlaw, media.CodecTelephoneEvent8000}, nil
	case "pcma":
		return []media.Codec{media.CodecAudioAlaw, media.CodecTelephoneEvent8000}, nil
	case "opus":
		return []media.Codec{media.CodecAudioOpus, media.CodecTelephoneEvent8000}, nil
	case "g722":
		return []media.Codec{codecAudioG722, media.CodecTelephoneEvent8000}, nil
	}
	return nil, fmt.Errorf("unknown codec %q", name)
}

// negotiatedCodec is the audio codec the call's media session settled on,
// empty without media.
func negotiatedCodec(c *call) string {
	sess := c.mediaSession()
	if sess == nil {
		return ""
	}
	return media.CodecAudioFromSession(sess).Name
}

// clockSkew is the participant's clock_skew in ppm, 0 when unset; validate
// refuses a malformed one.
func (d *Diago) clockSkew() int {
	ppm, _ := d.cfg.ClockSkewPPM()
	return ppm
}

// playAudio sends a file as RTP in the negotiated codec: a WAV encoded to
// the G.711 variant or G.722 in use, an Ogg Opus file as Opus. The mismatches a
// peer would reject are refused here instead: a WAV on an Opus call, or
// an Opus file on a G.711 call. The plays keep one schedule: each starts
// p.Gap after the one before was due to end, so a stall delays no later play.
// p.Hold applies to the last play, or to the play the window cuts; a window
// that closes between two plays starts the hold where the next would have
// (hold.go).
func (d *Diago) playAudio(ctx context.Context, c *call, file string, p audio.Playback) error {
	if err := d.awaitWebRTC(ctx, c); err != nil {
		return err
	}
	gen := c.holdGeneration()
	count := max(p.Count, 1)
	// Back to back the plays are one send; with a gap each is its own, leaving the call free for comfort noise.
	if p.Gap <= 0 {
		_, err := d.send(ctx, c, file, count, time.Time{}, sendShape{late: p.Late, skew: d.clockSkew(), hold: p.Hold}, gen)
		return err
	}
	var at time.Time
	var prev sent
	for i := range count {
		shape := sendShape{late: p.Late, skew: d.clockSkew(), hold: p.Hold && i == count-1, holdCut: p.Hold}
		if i > 0 {
			at, shape.burst = at.Add(p.Gap), p.Burst
			timer := time.NewTimer(time.Until(at))
			err := waitDue(ctx, timer, at)
			timer.Stop()
			if err != nil {
				if p.Hold && errors.Is(err, context.DeadlineExceeded) && prev.writer != nil {
					c.startHold(gen, file, prev.writer, at.Add(shape.frame()), shape.skew, true)
				}
				return err
			}
		}
		res, err := d.send(ctx, c, file, 1, at, shape, gen)
		if err != nil {
			return err
		}
		prev, at = res, res.end
	}
	return nil
}

// send plays file loops times on the current writer, which a re-INVITE may have
// replaced, from at (now when zero), marker on the first packet (RFC 3551
// §4.1), and returns when the stream it sent was due to end. On G.711 the
// first shape.burst frames are held that many frame times, then sent back to
// back, and every shape.late-th frame after the first is sent a frame late.
// It ends the call's hold first and, when the hold ran to here on the same
// writer, goes on from the held stream: its next frame, no marker. With
// shape.hold a WAV play that ended or that the window cut starts a hold, with
// shape.holdCut only one the window cut; gen is holdGen when the playback
// started (startHold).
func (d *Diago) send(ctx context.Context, c *call, file string, loops int, at time.Time, shape sendShape, gen uint64) (sent, error) {
	held := c.acquireSend()
	defer c.sendMu.Unlock()
	v := c.media.load()
	switch {
	case v.err != nil:
		return sent{}, v.err
	case v.sess == nil:
		return sent{}, fmt.Errorf("diago %q: %w", d.name, ErrMediaDisabled)
	case v.writer == nil:
		return sent{}, fmt.Errorf("diago %q: %w", d.name, ErrRTPNotInitialized)
	}
	w, codec := v.writer, media.CodecAudioFromSession(v.sess)
	isOpusFile := strings.HasSuffix(strings.ToLower(file), ".opus")
	opus := strings.EqualFold(codec.Name, "opus")
	switch {
	case opus && !isOpusFile:
		return sent{}, fmt.Errorf("diago %q: %s on an opus call: Opus is not encoded here, play an .opus file", d.name, file)
	case !opus && isOpusFile:
		return sent{}, fmt.Errorf("diago %q: %s needs a negotiated opus codec, got %s", d.name, file, codec.Name)
	case !opus && codec.PayloadType != media.CodecAudioUlaw.PayloadType && codec.PayloadType != media.CodecAudioAlaw.PayloadType && codec.PayloadType != codecAudioG722.PayloadType:
		return sent{}, fmt.Errorf("diago %q: cannot play %s as %s", d.name, file, codec.Name)
	}

	shape.resume = !opus && held != nil && held.resumable && held.writer == w
	if shape.resume {
		at = held.end.Add(-shape.frame())
	} else {
		at = c.sendStart(at)
		c.resumeClock(w, int(codec.SampleRate), at)
	}
	var end time.Time
	var last *media.RTPPacketWriter
	var err error
	if opus {
		end, err = playOpusToRTP(ctx, at, file, loops, w, codec.PayloadType, func() uint8 {
			return media.CodecAudioFromSession(c.media.load().sess).PayloadType
		})
	} else {
		end, last, err = playWAVEncoded(ctx, at, file, loops, shape, c.currentWriter, c.wavEncoder)
	}
	c.sentAt = end
	cut := errors.Is(err, context.DeadlineExceeded)
	if last != nil && (shape.hold && (err == nil || cut) || shape.holdCut && cut) {
		c.startHold(gen, file, last, end, shape.skew, false)
	}
	return sent{end: end, writer: last}, err
}

// sent is what a send leaves a hold after it: when it was due to end, and the
// writer its last WAV frame went out on (nil on Opus or with none sent).
type sent struct {
	end    time.Time
	writer *media.RTPPacketWriter
}

// playOpusToRTP sends the packets of an Ogg Opus file loops times as RTP
// with the negotiated Opus payload type, each paced and timestamped by its
// own duration from the TOC byte (RFC 6716 §3.1; 48 kHz clock, RFC 7587
// §4.1), marker on the first, from at. Opus is not encoded here; the file is
// pre-encoded. It returns when the last packet sent was due to end.
func playOpusToRTP(ctx context.Context, at time.Time, path string, loops int, w *media.RTPPacketWriter, payloadType uint8, currentPT func() uint8) (time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return at, fmt.Errorf("open opus file: %w", err)
	}
	packets, err := audio.OpusPackets(f)
	_ = f.Close()
	if err != nil {
		return at, fmt.Errorf("%s: %w", path, err)
	}
	// The first packet waits a frame, as a WAV send's does, so repeats share one timeline.
	next := at.Add(sendWait)
	timer := time.NewTimer(time.Until(next))
	defer timer.Stop()
	for n := range max(loops, 1) * len(packets) {
		i, pkt := n%len(packets), packets[n%len(packets)]
		dur, err := audio.OpusPacketDuration(pkt)
		if err != nil {
			return next, fmt.Errorf("%s packet %d: %w", path, i, err)
		}
		if err := waitDue(ctx, timer, next); err != nil {
			return next, err
		}
		// Opus is not re-encoded here: a re-INVITE that moved the call
		// off this codec ends the playback rather than mislabel it.
		if pt := currentPT(); pt != payloadType {
			return next, fmt.Errorf("%s: codec changed mid-playback to payload type %d", path, pt)
		}
		step := uint32(dur.Seconds() * float64(media.CodecAudioOpus.SampleRate))
		if err := writeDue(w, next, pkt, step, n == 0, payloadType); err != nil {
			return next, fmt.Errorf("write opus RTP: %w", err)
		}
		next = next.Add(dur)
		timer.Reset(time.Until(next))
	}
	// The last packet's duration belongs to the playback too: whatever
	// follows (DTMF, the next play) starts after it.
	return next, waitDue(ctx, timer, next)
}

// addPeerTelephoneEvent adds the peer's telephone-event payload type to
// sess's codecs, so diago's writer accepts DTMF with it. Owner goroutine,
// before RTP arms: the codec list is read-only after.
func addPeerTelephoneEvent(sess *media.MediaSession, body []byte) {
	pt := telephoneEventPT(body)
	if pt == 0 || sess == nil {
		return
	}
	for _, cod := range sess.Codecs {
		if cod.PayloadType == pt {
			return
		}
	}
	te := media.CodecTelephoneEvent8000
	te.PayloadType = pt
	sess.Codecs = append(sess.Codecs, te)
}

// telephoneEventPT is the dynamic payload type the peer's audio section
// announces for RFC 4733 events at 8 kHz, or 0 when it announces none.
func telephoneEventPT(remoteSDP []byte) uint8 {
	for _, f := range sdp.Formats(remoteSDP) {
		if f.Is("telephone-event") && f.Clock == 8000 && f.PT >= 96 {
			return f.PT
		}
	}
	return 0
}

const (
	dtmfUpdates     = 5   // RFC 4733 §2.5.1.4: updates every 50 ms, here one per packet
	dtmfEnds        = 3   // three end packets
	dtmfStepSamples = 160 // 20 ms at the 8 kHz telephone-event clock
)

// sendDTMF sends each digit as one telephone-event (RFC 4733): five update
// packets growing the duration, then three end packets, all on the event's
// start timestamp, 20 ms apart, on the audio stream's SSRC with the
// payload type the peer announced. The stream's clock then advances past
// the event and a gap, in the audio codec's clock rate.
func (d *Diago) sendDTMF(ctx context.Context, c *call, digits string) error {
	if err := d.awaitWebRTC(ctx, c); err != nil {
		return err
	}
	v := c.media.load()
	w, sess := v.writer, v.sess
	if v.err != nil {
		return v.err
	}
	c.mu.Lock()
	var remote []byte
	if c.negotiatedSDP != nil {
		remote = append([]byte(nil), c.negotiatedSDP...)
	}
	c.mu.Unlock()
	if w == nil || sess == nil {
		return fmt.Errorf("diago %q: %w", d.name, ErrRTPNotInitialized)
	}
	pt := telephoneEventPT(remote)
	if pt == 0 {
		return fmt.Errorf("diago %q: peer announced no telephone-event/8000, cannot send DTMF", d.name)
	}
	// The peer's payload type was added to the session's codec list when
	// its SDP was applied (applyPeerTelephoneEvent), before RTP started;
	// the list is read-only from here on, as diago requires.
	audioRate := media.CodecAudioFromSession(sess).SampleRate
	if audioRate == 0 {
		audioRate = 8000
	}
	// Each event advances the stream's clock (48 kHz on Opus) by its packets'
	// wire time, so the clock keeps wall time (RFC 3550 §5.1).
	advance := (dtmfUpdates + dtmfEnds) * dtmfStepSamples * audioRate / 8000

	// The call's hold ends first; DTMF interrupts its stream, so the play
	// after starts a talkspurt.
	c.acquireSend()
	defer c.sendMu.Unlock()
	start := c.sendStart(time.Time{})
	c.resumeClock(w, int(audioRate), start)
	// Each packet is due 20 ms after the one before: a stall delays packets,
	// never drops them, and the send ends when its last was due to.
	next := start.Add(sendWait)
	defer func() { c.sentAt = next }()
	timer := time.NewTimer(time.Until(next))
	defer timer.Stop()
	for _, ch := range digits {
		code, ok := sipmedia.DTMFCode(ch)
		if !ok {
			return fmt.Errorf("diago %q: not a DTMF digit %q", d.name, ch)
		}
		for i := 1; i <= dtmfUpdates+dtmfEnds; i++ {
			dur := min(i, dtmfUpdates) * dtmfStepSamples
			flags := byte(10) // volume -10 dBm0
			if i > dtmfUpdates {
				flags |= 0x80 // E bit
			}
			payload := []byte{code, flags, byte(dur >> 8), byte(dur)}
			if err := waitDue(ctx, timer, next); err != nil {
				return err
			}
			// A zero sample step keeps every packet of the event on its start timestamp.
			if err := writeDue(w, next, payload, 0, i == 1, pt); err != nil {
				return fmt.Errorf("diago %q: write DTMF: %w", d.name, err)
			}
			next = next.Add(sendWait)
			timer.Reset(time.Until(next))
		}
		w.DelayTimestamp(advance)
	}
	return nil
}
