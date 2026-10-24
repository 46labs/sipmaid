//go:build integration

package endpoint

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/require"
)

// A datagram diago cannot parse leaves the receive pump running: the RTP
// after it still reaches a window.
func TestRTPPumpSurvivesBadPacket(t *testing.T) {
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
