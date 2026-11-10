//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package endpoint

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// The stamp is the kernel's receive time, not the read's.
func TestRxStampIsReceiptTime(t *testing.T) {
	t.Parallel()

	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, enableRxStamps(conn))
	raw, err := conn.SyscallConn()
	require.NoError(t, err)

	tx, err := net.DialUDP("udp", nil, conn.LocalAddr().(*net.UDPAddr))
	require.NoError(t, err)
	defer func() { _ = tx.Close() }()
	_, err = tx.Write([]byte{1})
	require.NoError(t, err)

	// Mark once the datagram is queued on the socket, before reading it.
	queued := func() bool {
		var perr error
		require.NoError(t, raw.Control(func(fd uintptr) {
			_, _, perr = unix.Recvfrom(int(fd), make([]byte, 1), unix.MSG_PEEK|unix.MSG_DONTWAIT)
		}))
		return perr == nil
	}
	require.Eventually(t, queued, 5*time.Second, time.Millisecond)
	mark := time.Now()

	buf, oob := make([]byte, 8), make([]byte, rxStampOOB)
	n, _, at, err := readStamped(conn, buf, oob)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.False(t, at.After(mark), "stamp %v after the datagram was queued by %v", at, mark)
}
