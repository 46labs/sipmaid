package endpoint

import (
	"net"

	"golang.org/x/sys/unix"
)

// readBufferSize is the receive buffer the kernel granted conn after
// SetReadBuffer, 0 when unknown. Linux stores twice the size set (socket(7)).
func readBufferSize(conn *net.UDPConn) int {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0
	}
	var size int
	if raw.Control(func(fd uintptr) {
		size, err = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUF)
	}) != nil || err != nil {
		return 0
	}
	return size / 2
}
