package endpoint

import (
	"context"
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

// playWAVFollowing plays a WAV file as G.711 RTP paced at 20ms until done
// or cancelled. current is read per frame, so a codec change mid-file
// moves the next frame to the new writer and codec.
func playWAVFollowing(ctx context.Context, wavPath string, current func() (*media.RTPPacketWriter, uint8)) error {
	writer, payloadType := current()
	f, err := os.Open(wavPath)
	if err != nil {
		return fmt.Errorf("open wav file: %w", err)
	}
	defer func() { _ = f.Close() }()

	wavReader := audio.NewWavReader(f)
	if err := wavReader.ReadHeaders(); err != nil {
		return fmt.Errorf("read wav headers: %w", err)
	}

	// Create PCM encoder that encodes PCM16 → G.711 and writes to RTP.
	encoder, err := audio.NewPCMEncoderWriter(payloadType, writer)
	if err != nil {
		return fmt.Errorf("create PCM encoder: %w", err)
	}

	// 320 bytes = 160 samples * 2 bytes/sample = 20ms at 8kHz mono PCM16.
	const frameSize = 320
	buf := make([]byte, frameSize)

	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	bytes := 0
	packets := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}

		n, readErr := wavReader.Read(buf)
		bytes += n
		if w, pt := current(); w != writer || pt != payloadType {
			if pt != media.CodecAudioUlaw.PayloadType && pt != media.CodecAudioAlaw.PayloadType {
				return fmt.Errorf("codec changed mid-playback to payload type %d, which is not G.711", pt)
			}
			if encoder, err = audio.NewPCMEncoderWriter(pt, w); err != nil {
				return fmt.Errorf("create PCM encoder: %w", err)
			}
			writer, payloadType = w, pt
		}
		if n > 0 {
			if _, err := encoder.Write(buf[:n]); err != nil {
				return fmt.Errorf("encode/write RTP: %w", err)
			}
			packets++
		}
		if readErr == io.EOF {
			fmt.Printf("RTP WAV file (bytes: %d, packets: %d) has been sent\n", bytes, packets)
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("read wav: %w", readErr)
		}
	}
}

// startRecordRTP reads incoming RTP packets, decodes G.711 (PCMU or PCMA)
// to PCM16 on the RTP clock (recordCursor), and writes to a WAV file. It runs in a background goroutine until the
// returned cancel function is called, at which point the WAV header is
// finalized and the file is closed.
//
// It uses MediaSession.StopRTP with short deadlines before each read so the
// goroutine can respond to cancellation without blocking indefinitely on
// the UDP socket.
func startRecordRTP(ctx context.Context, wavPath string, reader RTPReaderWriter, mediaSess *media.MediaSession) (cancel func(), err error) {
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
	wg.Add(1)

	go func() {
		defer wg.Done()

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

			// Set a short read deadline so we can check for cancellation
			// periodically instead of blocking forever on the socket.
			_ = mediaSess.StopRTP(1, 100*time.Millisecond)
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
				if nerr, ok := readErr.(net.Error); ok && nerr.Timeout() {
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
	}()

	cancelFn := func() {
		// Immediately unblock any pending read.
		_ = mediaSess.StopRTP(1, 0)
		recCancel()
		wg.Wait()
		// Clear the deadline so the session can be reused.
		_ = mediaSess.StartRTP(1)
		_ = wavWriter.Close()
		_ = f.Close()
	}

	return cancelFn, nil
}
