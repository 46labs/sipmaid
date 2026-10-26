//go:build !linux && !darwin && !dragonfly && !freebsd && !netbsd && !openbsd

package endpoint

import (
	"net"
	"time"
)

const rxStampOOB = 0

// enableRxStamps is a no-op where the kernel has no receive stamp
// (Windows): datagrams are stamped when read.
func enableRxStamps(*net.UDPConn) error { return nil }

func readStamped(conn *net.UDPConn, buf, _ []byte) (int, net.Addr, time.Time, error) {
	n, from, err := conn.ReadFrom(buf)
	return n, from, time.Now(), err
}
