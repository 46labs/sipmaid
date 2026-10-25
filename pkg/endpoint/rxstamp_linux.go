package endpoint

import (
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Linux stamps in nanoseconds (SO_TIMESTAMPNS).
const (
	rxStampOpt  = unix.SO_TIMESTAMPNS
	rxStampMsg  = unix.SCM_TIMESTAMPNS
	rxStampSize = int(unsafe.Sizeof(unix.Timespec{}))
)

func rxStampDecode(b []byte) time.Time {
	return time.Unix((*unix.Timespec)(unsafe.Pointer(&b[0])).Unix())
}
