package endpoint

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/require"
)

// A datagram diago cannot parse leaves the receive pump running: the RTP
// after it still reaches a window.
func TestRTPPumpSurvivesBadPacket(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	p := newPair(t, ctx, rtpArmed())
	uac, uas := p.UAC, p.UAS
	defer uas.ReceiveRTP()()

	laddr := uas.RTPSession().Sess.Laddr
	conn, err := net.Dial("udp", laddr.String())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	_, err = conn.Write([]byte{0x80, 0x00, 0x01}) // shorter than an RTP header
	require.NoError(t, err)

	require.NoError(t, uac.RtpWriter().Writer().WriteRTP(&rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: 0, SequenceNumber: 7, SSRC: 0xCAFEBABE},
		Payload: make([]byte, 160),
	}))

	buf := make([]byte, media.RTPBufSize)
	for {
		var pkt rtp.Packet
		_, err := uas.RtpReader().Reader().ReadRTP(buf, &pkt)
		if errors.Is(err, os.ErrDeadlineExceeded) && ctx.Err() == nil {
			continue
		}
		require.NoError(t, err)
		require.Equal(t, uint32(0xCAFEBABE), pkt.SSRC)
		return
	}
}

// holdFirstRead blocks the pump on the first packet it reads, after the
// pump took the packet's arrival time and before it queues it.
type holdFirstRead struct {
	once         sync.Once
	held, resume chan struct{}
}

func (h *holdFirstRead) OnRTPRead(*rtp.Packet, time.Time) {
	h.once.Do(func() {
		close(h.held)
		<-h.resume
	})
}

func (h *holdFirstRead) OnRTPWrite(*rtp.Packet, time.Time) {}

// RTP that arrived before a window opened stays out of it, even when the
// pump reads it only after the window opened.
func TestRTPPumpStalledAcrossWindowOpen(t *testing.T) {
	t.Parallel()

	if rxStampOOB == 0 {
		t.Skip("no kernel receive stamps on this platform")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	p := newPair(t, ctx, rtpArmed())
	uac, uas := p.UAC, p.UAS
	hold := &holdFirstRead{held: make(chan struct{}), resume: make(chan struct{})}
	path := uas.currentCall.media.load().path
	path.mu.Lock()
	path.obs = hold
	path.mu.Unlock()
	send := func(seq uint16) {
		t.Helper()
		require.NoError(t, uac.RtpWriter().Writer().WriteRTP(&rtp.Packet{
			Header:  rtp.Header{Version: 2, PayloadType: 0, SequenceNumber: seq, SSRC: 0xCAFEBABE},
			Payload: make([]byte, 160),
		}))
	}

	// Hold the pump on 1, so 2 waits in the transport's queue until the
	// window below is open.
	send(1)
	select {
	case <-hold.held:
	case <-ctx.Done():
		t.Fatal("pump never read 1")
	}
	send(2)
	wire := uas.currentCall.wire
	require.Eventually(t, func() bool { return wire.srtpCounts().RTP >= 2 }, 5*time.Second, time.Millisecond, "2 never reached the transport")
	// A step's collector installed now does not count 2 either.
	var mu sync.Mutex
	var observed []uint16
	uas.SetRTPObserver(readObserver(func(p *rtp.Packet) {
		mu.Lock()
		defer mu.Unlock()
		observed = append(observed, p.SequenceNumber)
	}))
	release := uas.ReceiveRTP()
	defer release()
	close(hold.resume)
	send(3)

	buf := make([]byte, media.RTPBufSize)
	for {
		var pkt rtp.Packet
		_, err := uas.RtpReader().Reader().ReadRTP(buf, &pkt)
		if errors.Is(err, os.ErrDeadlineExceeded) && ctx.Err() == nil {
			continue
		}
		require.NoError(t, err)
		require.Equal(t, uint16(3), pkt.SequenceNumber, "a packet that arrived before the window reached it")
		break
	}
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []uint16{3}, observed)
}

type readObserver func(*rtp.Packet)

func (f readObserver) OnRTPRead(p *rtp.Packet, _ time.Time) { f(p) }
func (readObserver) OnRTPWrite(*rtp.Packet, time.Time)      {}

// RTP on a payload type outside the session's codecs, on its own SSRC as
// comfort noise often is, is reported once per call, not per packet. The
// sender writes it through its RTP path, as an echo would: through diago's
// RTPSession that write would keep its RTCP lock and hang Stop.
//
//nolint:paralleltest // swaps the default logger
func TestRTPPumpReportsUnknownPTOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var buf bytes.Buffer
	var mu sync.Mutex
	log.SetOutput(lockedWriter{&mu, &buf})
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	p := newPair(t, ctx, rtpArmed())
	uac, uas := p.UAC, p.UAS
	defer uas.ReceiveRTP()()
	send := func(ssrc uint32, pt uint8, seq uint16) {
		t.Helper()
		require.NoError(t, uac.RtpWriter().Writer().WriteRTP(&rtp.Packet{
			Header:  rtp.Header{Version: 2, PayloadType: pt, SequenceNumber: seq, SSRC: ssrc},
			Payload: make([]byte, 160),
		}))
	}
	send(0xA, 0, 1)
	for seq := uint16(2); seq <= 4; seq++ {
		send(0xB, 13, seq)
	}
	send(0xA, 0, 5)

	buf2 := make([]byte, media.RTPBufSize)
	for {
		var pkt rtp.Packet
		_, err := uas.RtpReader().Reader().ReadRTP(buf2, &pkt)
		if errors.Is(err, os.ErrDeadlineExceeded) && ctx.Err() == nil {
			continue
		}
		require.NoError(t, err)
		if pkt.SSRC == 0xA && pkt.SequenceNumber == 5 {
			break
		}
	}
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, 1, strings.Count(buf.String(), "payload type 13,"), buf.String())
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}
