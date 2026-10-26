//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package endpoint

import (
	"net"
	"time"

	"golang.org/x/sys/unix"
)

// rxStampOOB sizes the control buffer for one receive stamp.
var rxStampOOB = unix.CmsgSpace(rxStampSize)

// enableRxStamps asks the kernel to stamp each datagram on receipt, so a
// reader that runs late still learns when it arrived.
func enableRxStamps(conn *net.UDPConn) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	if err := raw.Control(func(fd uintptr) {
		serr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, rxStampOpt, 1)
	}); err != nil {
		return err
	}
	return serr
}

// readStamped reads one datagram and when the kernel received it.
func readStamped(conn *net.UDPConn, buf, oob []byte) (int, net.Addr, time.Time, error) {
	n, oobn, _, from, err := conn.ReadMsgUDP(buf, oob)
	if err != nil {
		return 0, nil, time.Time{}, err
	}
	return n, from, rxStamp(oob[:oobn]), nil
}

// rxStamp is the kernel's receive time in oob, or now when it carries none.
func rxStamp(oob []byte) time.Time {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err == nil {
		for _, m := range msgs {
			if m.Header.Level == unix.SOL_SOCKET && m.Header.Type == rxStampMsg && len(m.Data) >= rxStampSize {
				return rxStampDecode(m.Data)
			}
		}
	}
	return time.Now()
}
