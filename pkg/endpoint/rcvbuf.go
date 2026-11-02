package endpoint

import (
	"log"
	"net"
	"sync"
)

// sipReadBuffer is the receive buffer asked for a SIP UDP listener. sipgo
// reads the socket on one goroutine and parses inline, so the kernel buffer
// is all that holds datagrams while that goroutine stalls (a GC pause): the
// 208 KB default drops replies under load.
const sipReadBuffer = 8 << 20

var warnReadBuffer sync.Once

// sizeReadBuffer asks for sipReadBuffer on conn and warns, once per process,
// when the kernel granted less (Linux caps it at net.core.rmem_max).
func sizeReadBuffer(conn net.PacketConn) {
	uc, ok := conn.(*net.UDPConn)
	if !ok || uc.SetReadBuffer(sipReadBuffer) != nil {
		return
	}
	if got := readBufferSize(uc); got > 0 && got < sipReadBuffer {
		warnReadBuffer.Do(func() {
			log.Printf("SIP UDP receive buffer is %d bytes, below the %d asked: raise net.core.rmem_max for high-rate benchmarks", got, sipReadBuffer)
		})
	}
}
