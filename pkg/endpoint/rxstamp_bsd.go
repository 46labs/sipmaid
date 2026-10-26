//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package endpoint

import (
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// macOS and the BSDs stamp in microseconds (SO_TIMESTAMP).
const (
	rxStampOpt  = unix.SO_TIMESTAMP
	rxStampMsg  = unix.SCM_TIMESTAMP
	rxStampSize = int(unsafe.Sizeof(unix.Timeval{}))
)

func rxStampDecode(b []byte) time.Time {
	return time.Unix((*unix.Timeval)(unsafe.Pointer(&b[0])).Unix())
}
