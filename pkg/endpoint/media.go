package endpoint

import (
	"context"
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

// playWAVFollowing plays a WAV file loops times back to back as G.711 RTP paced
// at 20ms; current is read per frame, so a codec change moves the next frame.
// The first burst frames are held until the last of them is due, then sent
// back to back, marker on the first, each with the timestamp and sequence
// number it would have had paced, as network jitter delivers them; the
// frames after keep the 20 ms cadence.
func playWAVFollowing(ctx context.Context, wavPath string, loops int, burst int, current func() (*media.RTPPacketWriter, uint8)) error {
	writer, payloadType := current()
	f, wavReader, err := openWAV(wavPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	// Create PCM encoder that encodes PCM16 → G.711 and writes to RTP.
	encoder, err := audio.NewPCMEncoderWriter(payloadType, writer)
	if err != nil {
		return fmt.Errorf("create PCM encoder: %w", err)
	}

	// 320 bytes = 160 samples * 2 bytes/sample = 20ms at 8kHz mono PCM16.
	const frameSize = 320
	buf := make([]byte, frameSize)

	held := burstFrames{left: burst}

	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for left := max(loops, 1) - 1; ; {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}

		n, readErr := wavReader.Read(buf)
		if errors.Is(readErr, io.EOF) && left > 0 {
			_ = f.Close()
			if f, wavReader, err = openWAV(wavPath); err != nil {
				return err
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
			if pt != media.CodecAudioUlaw.PayloadType && pt != media.CodecAudioAlaw.PayloadType {
				return fmt.Errorf("codec changed mid-playback to payload type %d, which is not G.711", pt)
			}
			if encoder, err = audio.NewPCMEncoderWriter(pt, w); err != nil {
				return fmt.Errorf("create PCM encoder: %w", err)
			}
			writer, payloadType = w, pt
		}
		switch {
		case held.left > 0:
			if n > 0 {
				if err := held.hold(payloadType, buf[:n]); err != nil {
					return err
				}
			}
			if held.left == 0 || errors.Is(readErr, io.EOF) {
				if err := held.flush(writer); err != nil {
					return err
				}
			}
		case n > 0:
			if _, err := encoder.Write(buf[:n]); err != nil {
				return fmt.Errorf("encode/write RTP: %w", err)
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("read wav: %w", readErr)
		}
	}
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

// hold encodes one PCM16 frame with payloadType and keeps it.
func (b *burstFrames) hold(payloadType uint8, pcm []byte) error {
	enc, err := audio.NewPCMEncoder(payloadType)
	if err != nil {
		return fmt.Errorf("create burst encoder: %w", err)
	}
	encoded := make([]byte, len(pcm)) // G.711 is a byte per 2-byte sample
	n, err := enc.EncoderTo(encoded, pcm)
	if err != nil {
		return fmt.Errorf("encode burst frame: %w", err)
	}
	b.frames = append(b.frames, heldFrame{payload: encoded[:n], payloadType: payloadType})
	b.left--
	return nil
}

// flush sends the held frames back to back, marker on the first. WriteSamples
// does not wait on the writer's clock, and advances the timestamp a frame's
// samples (one byte each in G.711) per packet. The last goes through Write,
// which sends it at once and records the writer's clock a frame later, as a
// paced frame does: the next talkspurt's ResetTimestamp times its pause from
// that, and would otherwise count this burst again. ClockEnable resets the
// ticker first, so Write reads a fresh tick, not one left from the hold.
func (b *burstFrames) flush(w *media.RTPPacketWriter) error {
	for i, f := range b.frames {
		var err error
		if i == len(b.frames)-1 {
			w.ClockEnable()
			_, err = w.Write(f.payload)
		} else {
			_, err = w.WriteSamples(f.payload, uint32(len(f.payload)), i == 0, f.payloadType)
		}
		if err != nil {
			return fmt.Errorf("write burst frame: %w", err)
		}
	}
	b.frames, b.left = nil, 0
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

// startRecordRTP reads incoming RTP packets, decodes G.711 (PCMU or PCMA)
// to PCM16 on the RTP clock (recordCursor), and writes to a WAV file. It runs in a background goroutine until the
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
			n, readErr := reader.ReadRTP(rawBuf, &pkt)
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
			// leg is not read as ulaw. Anything else (telephone-event,
			// Opus) is not audio this recorder can render.
			var decoded int
			var decErr error
			switch pkt.PayloadType {
			case 0:
				decoded, decErr = audio.DecodeUlawTo(pcmBuf[:len(payload)*2], payload)
			case 8:
				decoded, decErr = audio.DecodeAlawTo(pcmBuf[:len(payload)*2], payload)
			default:
				continue
			}
			if decErr != nil {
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
