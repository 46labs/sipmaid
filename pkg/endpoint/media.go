package endpoint

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/emiago/diago/audio"
	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
)

// frameEncoder codes a 20 ms frame of 8 kHz PCM16 into dst as RTP payload
// and returns the bytes written.
type frameEncoder func(dst, lpcm []byte) (int, error)

// g711Encoder returns the frameEncoder for PCMU or PCMA.
func g711Encoder(pt uint8) (frameEncoder, error) {
	if pt != media.CodecAudioUlaw.PayloadType && pt != media.CodecAudioAlaw.PayloadType {
		return nil, fmt.Errorf("payload type %d is not G.711", pt)
	}
	enc, err := audio.NewPCMEncoder(pt)
	if err != nil {
		return nil, fmt.Errorf("create PCM encoder: %w", err)
	}
	return enc.EncoderTo, nil
}

// playWAVEncoded plays a WAV file loops times back to back as RTP coded by
// encoderFor, asked again when the writer or codec changes, a 20 ms frame per
// packet, marker on the first. Each frame is due 20 ms after
// the one before was due, so frames due in a process stall go out when it ends
// and the stream keeps wall-clock time; diago's Write paces on a ticker that
// drops them. current is read per frame, so a codec change moves the next
// frame. The first burst frames are held until the last of them is due, then
// sent back to back, each with the timestamp and sequence number it would
// have had paced, as network jitter delivers them. With shape.late, every
// late-th frame after the first is held one frame and sent back to back with
// the frame after it, as a packet one ptime late arrives. With shape.skew the
// frames are due a skewed 20 ms apart, as a sender whose clock runs off true
// paces them, each still 20 ms of timestamp. With shape.resume the first
// frame carries no marker; with shape.oneStream a new writer ends the send
// (errNewStream). The first frame is due a frame after at; it returns when
// the last frame sent was due to end, and the writer the last frame went out
// on (nil when none did).
func playWAVEncoded(ctx context.Context, at time.Time, wavPath string, loops int, shape sendShape, current func() (*media.RTPPacketWriter, uint8), encoderFor func(w *media.RTPPacketWriter, pt uint8) (frameEncoder, error)) (time.Time, *media.RTPPacketWriter, error) {
	writer, payloadType := current()
	f, wavReader, err := openWAV(wavPath)
	if err != nil {
		return at, nil, err
	}
	defer func() { _ = f.Close() }()

	encode, err := encoderFor(writer, payloadType)
	if err != nil {
		return at, nil, err
	}

	// 320 bytes = 160 samples * 2 bytes/sample = 20ms at 8kHz mono PCM16.
	const frameSize = 320
	buf := make([]byte, frameSize)
	payload := make([]byte, frameSize/2) // G.711 and G.722 at 8 kHz are a byte per sample
	marker := !shape.resume

	held := burstFrames{left: shape.burst}
	var late lateFrame
	// sentOn is the writer the last frame sent went out on; nil until one did.
	var sentOn *media.RTPPacketWriter
	flushLate := func(w *media.RTPPacketWriter, due time.Time) error {
		if late.payload == nil {
			return nil
		}
		if err := late.flush(w, due); err != nil {
			return err
		}
		sentOn = w
		return nil
	}
	sent := 0 // frames of this talkspurt sent or held
	// A frame held late was due before any deadline that cuts the send: it
	// goes out as the window closes.
	cut := func(err error) error {
		if errors.Is(err, context.DeadlineExceeded) {
			if ferr := flushLate(writer, late.due); ferr != nil {
				return ferr
			}
		}
		return err
	}

	step := shape.frame()
	next := at.Add(step)
	timer := time.NewTimer(time.Until(next))
	defer timer.Stop()

	for left := max(loops, 1) - 1; ; next = next.Add(step) {
		timer.Reset(time.Until(next))
		if err := waitDue(ctx, timer, next); err != nil {
			return next, sentOn, cut(err)
		}

		n, readErr := wavReader.Read(buf)
		if errors.Is(readErr, io.EOF) && left > 0 {
			_ = f.Close()
			if f, wavReader, err = openWAV(wavPath); err != nil {
				return next, sentOn, err
			}
			left--
			readErr = nil
			// An empty frame takes the next repeat's first, keeping the 20 ms cadence.
			if n == 0 {
				n, readErr = wavReader.Read(buf)
			}
		}
		// A file that ends inside a frame sends it padded with silence, as a
		// fixed-ptime sender does: every packet advances the timestamp 20 ms.
		if n > 0 && n < frameSize {
			clear(buf[n:])
			n = frameSize
		}
		if w, pt := current(); w != writer || pt != payloadType {
			if shape.oneStream && w != writer {
				return next, sentOn, errNewStream
			}
			if encode, err = encoderFor(w, pt); err != nil {
				return next, sentOn, fmt.Errorf("codec changed mid-playback: %w", err)
			}
			// A held frame goes out on the stream it belongs to.
			if err := flushLate(writer, next); err != nil {
				return next, sentOn, err
			}
			// A new writer starts a new stream, its first frame never held.
			if w != writer {
				marker, sent = true, 0
			}
			writer, payloadType = w, pt
		}
		var frame []byte
		if n > 0 {
			m, err := encode(payload, buf[:n])
			if err != nil {
				return next, sentOn, fmt.Errorf("encode frame: %w", err)
			}
			frame = payload[:m]
		}
		switch {
		case held.left > 0:
			if frame != nil {
				held.hold(frame, payloadType)
				sent++
			}
			if held.left == 0 || errors.Is(readErr, io.EOF) {
				if len(held.frames) > 0 {
					if err := held.flush(writer, marker, next); err != nil {
						return next, sentOn, err
					}
					sentOn = writer
				}
				marker = false
			}
		case frame != nil && shape.late > 1 && sent%shape.late == shape.late-1 && late.payload == nil:
			late.hold(frame, payloadType, next)
			sent++
		case frame != nil:
			if err := flushLate(writer, next); err != nil {
				return next, sentOn, err
			}
			if err := writeDue(writer, next, frame, uint32(len(frame)), marker, payloadType); err != nil { //nolint:gosec // a frame is 160 bytes
				return next, sentOn, fmt.Errorf("write RTP: %w", err)
			}
			sentOn = writer
			marker = false
			sent++
		}
		if errors.Is(readErr, io.EOF) {
			if late.payload != nil {
				// The last frame was held: it goes out a frame late on its own,
				// and the play still ends when that frame was due to end.
				end := next
				if frame != nil {
					end = next.Add(step)
					timer.Reset(time.Until(end))
					if err := waitDue(ctx, timer, end); err != nil {
						return end, sentOn, cut(err)
					}
				}
				if err := flushLate(writer, end); err != nil {
					return end, sentOn, err
				}
				return end, sentOn, nil
			}
			if frame != nil {
				return next.Add(step), sentOn, nil
			}
			return next, sentOn, nil
		}
		if readErr != nil {
			return next, sentOn, fmt.Errorf("read wav: %w", readErr)
		}
	}
}

// waitDue waits for timer, set for due, or the end of ctx, and reports
// whether what is due goes out: it does when due falls before ctx's deadline,
// though a stall ran past it, as it is inside the playback window; it does
// not when due is at or past the deadline, or ctx was cancelled. After a
// stall the timer can fire before ctx's own timer has ended it: what is due
// at or past the deadline waits for ctx to end.
func waitDue(ctx context.Context, timer *time.Timer, due time.Time) error {
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
	deadline, ok := ctx.Deadline()
	if ok && !due.Before(deadline) {
		<-ctx.Done()
	}
	err := ctx.Err()
	if ok && errors.Is(err, context.DeadlineExceeded) && due.Before(deadline) {
		return nil
	}
	return err
}

// burstFrames holds a talkspurt's first frames, G.711 encoded, until the last
// of them is due.
type burstFrames struct {
	left   int // frames still to hold
	frames []heldFrame
}

type heldFrame struct {
	payload     []byte
	payloadType uint8
}

// hold keeps a copy of one encoded frame.
func (b *burstFrames) hold(frame []byte, payloadType uint8) {
	b.frames = append(b.frames, heldFrame{payload: bytes.Clone(frame), payloadType: payloadType})
	b.left--
}

// flush sends the held frames back to back, marker on the first when marker
// is set, each advancing the timestamp its samples (a byte each in G.711).
func (b *burstFrames) flush(w *media.RTPPacketWriter, marker bool, due time.Time) error {
	// Due together at release: the burst is jitter the scenario asked for.
	defer declare(w.SSRC, due)()
	for i, f := range b.frames {
		if _, err := w.WriteSamples(f.payload, uint32(len(f.payload)), marker && i == 0, f.payloadType); err != nil { //nolint:gosec // a frame is 160 bytes
			return fmt.Errorf("write burst frame: %w", err)
		}
	}
	b.frames, b.left = nil, 0
	return nil
}

// sendShape is how a send departs from the 20 ms cadence: burst holds a
// talkspurt's first frames, late holds every late-th frame one frame, and
// skew is the sender's clock error in ppm (clock_skew).
type sendShape struct {
	burst, late, skew int
	// hold keeps the stream going after the send (hold.go), holdCut only
	// after a send the window cut; resume starts it on the stream a hold
	// kept going, no marker on its first frame.
	hold, holdCut, resume bool
	// oneStream ends the send when the writer changes, rather than start a
	// new stream on the new one.
	oneStream bool
}

// frame is the time between frames on a clock skew ppm off true: a slow
// clock (negative) takes longer than 20 ms to count 20 ms.
func (s sendShape) frame() time.Duration {
	return time.Duration(int64(sendWait) * 1_000_000 / int64(1_000_000+s.skew))
}

// lateGap separates a late frame from the packet sent after it.
const lateGap = time.Millisecond

// lateFrame is one frame held a frame late, due at due.
type lateFrame struct {
	payload     []byte
	payloadType uint8
	due         time.Time
}

// hold keeps a copy of frame.
func (l *lateFrame) hold(frame []byte, payloadType uint8, due time.Time) {
	l.payload, l.payloadType, l.due = bytes.Clone(frame), payloadType, due
}

// flush sends the held frame, if any, declared due at due: it is due with
// the frame it arrives with, so the lateness is the path's to the receiver.
func (l *lateFrame) flush(w *media.RTPPacketWriter, due time.Time) error {
	if l.payload == nil {
		return nil
	}
	defer declare(w.SSRC, due)()
	if _, err := w.WriteSamples(l.payload, uint32(len(l.payload)), false, l.payloadType); err != nil { //nolint:gosec // a frame is 160 bytes
		return fmt.Errorf("write late frame: %w", err)
	}
	l.payload = nil
	// Sent at once after it, the next packet can overtake it on a path that
	// handles the two in parallel.
	time.Sleep(lateGap)
	return nil
}

// openWAV opens a WAV file positioned at its first sample.
func openWAV(path string) (*os.File, *audio.WavReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("open wav file: %w", err)
	}
	r := audio.NewWavReader(f)
	if err := r.ReadHeaders(); err != nil {
		_ = f.Close()
		return nil, nil, fmt.Errorf("read wav headers: %w", err)
	}
	return f, r, nil
}

// rtpAudioReader is an RTP reader that also returns the audio the call
// decoded for a packet (rtpPath.ReadRTPAudio).
type rtpAudioReader interface {
	ReadRTPAudio(buf []byte, pkt *rtp.Packet) (int, []int16, error)
}

// startRecordRTP reads incoming RTP packets, decodes G.711 (PCMU or PCMA),
// or takes G.722 as the call decoded it (rtpAudioReader), to PCM16 on the
// RTP clock (recordCursor), and writes to a WAV file. It runs in a background goroutine until the
// returned cancel function is called, at which point the WAV header is
// finalized and the file is closed. reader's reads time out periodically
// (rtpInbox.read), so the goroutine sees cancellation.
func startRecordRTP(ctx context.Context, wavPath string, reader RTPReaderWriter) (cancel func(), err error) {
	f, err := os.Create(wavPath)
	if err != nil {
		return nil, fmt.Errorf("create wav file: %w", err)
	}

	wavWriter := audio.NewWavWriter(f)
	wavWriter.SampleRate = 8000
	wavWriter.BitDepth = 16
	wavWriter.NumChans = 1
	wavWriter.AudioFormat = 1 // PCM

	recCtx, recCancel := context.WithCancel(ctx)

	var wg sync.WaitGroup

	wg.Go(func() {
		// Buffer for raw RTP packet data (header + payload).
		rawBuf := make([]byte, 1500)
		// PCM16 is 2x the size of ulaw data.
		pcmBuf := make([]byte, 3000)
		var pkt rtp.Packet
		// Silence for gaps on the RTP clock (see recordCursor), 160
		// samples per write.
		silence := make([]byte, 320)
		var cursor recordCursor

		for {
			if recCtx.Err() != nil {
				return
			}

			// diago reuses a payload slice that is large enough without
			// re-slicing it (rtp_parse.go rtpUnmarshalPayload), so a short
			// packet after a long one keeps the long length. Hand it an
			// empty slice every time.
			pkt.Payload = pkt.Payload[:0]
			var n int
			var pcm []int16
			var readErr error
			if ar, ok := reader.(rtpAudioReader); ok {
				n, pcm, readErr = ar.ReadRTPAudio(rawBuf, &pkt)
			} else {
				n, readErr = reader.ReadRTP(rawBuf, &pkt)
			}
			if recCtx.Err() != nil {
				return
			}
			if readErr != nil {
				// Timeout errors are expected; just loop and retry.
				var nerr net.Error
				if errors.As(readErr, &nerr) && nerr.Timeout() {
					continue
				}
				// Other errors (e.g. closed connection) mean we should stop.
				return
			}
			if n == 0 {
				continue
			}

			payload := pkt.Payload
			if len(payload) == 0 {
				continue
			}

			// Decode G.711 → PCM16 by the packet's payload type, so a PCMA
			// leg is not read as ulaw; G.722 arrives decoded. Anything else
			// (telephone-event, Opus) is not audio this recorder can render.
			var decoded int
			var decErr error
			switch {
			case pcm != nil:
				for i, s := range pcm {
					binary.LittleEndian.PutUint16(pcmBuf[2*i:], uint16(s)) //nolint:gosec // PCM16 reinterprets the bits
				}
				decoded = 2 * len(pcm)
			case pkt.PayloadType == 0:
				decoded, decErr = audio.DecodeUlawTo(pcmBuf[:len(payload)*2], payload)
			case pkt.PayloadType == 8:
				decoded, decErr = audio.DecodeAlawTo(pcmBuf[:len(payload)*2], payload)
			default:
				continue
			}
			if decErr != nil || decoded == 0 {
				continue
			}
			fill, skip := cursor.advance(pkt.SSRC, pkt.Timestamp, decoded/2)
			if skip {
				continue
			}
			for fill > 0 {
				n := min(fill, len(silence)/2)
				if _, err := wavWriter.Write(silence[:n*2]); err != nil {
					return
				}
				fill -= n
			}
			if decoded > 0 {
				if _, err := wavWriter.Write(pcmBuf[:decoded]); err != nil {
					return
				}
			}
		}
	})

	cancelFn := func() {
		recCancel()
		wg.Wait()
		_ = wavWriter.Close()
		_ = f.Close()
	}

	return cancelFn, nil
}
