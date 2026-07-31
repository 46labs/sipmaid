//go:build integration

package endpoint

import (
	"net"
	"sync"
	"testing"
)

// allocatedPorts tracks every UDP/TCP port returned by freeUDPPort /
// freeTCPPort within the test process. The Linux ephemeral port
// allocator can re-issue a just-closed port on the immediately
// following ListenUDP/Listen call, which produces collisions:
//   - within one test (uacAddr == uasAddr from back-to-back calls)
//   - across tests (test1's Diago still bound when test2's allocation
//     picks the same port number from the kernel pool)
//
// The pool prevents both: after a port is dispensed we never hand it
// back, so subsequent allocations retry until the kernel picks a
// previously-unseen port. Process-lifetime accumulation is fine —
// bounded test count + ~64K ephemeral range.
var (
	allocatedPortsMu sync.Mutex
	allocatedPorts   = make(map[string]struct{})
)

// claimPort registers a freshly-discovered port. Returns true if the
// port is new to this process; false if it has been seen before
// (caller retries the allocation).
func claimPort(addr string) bool {
	allocatedPortsMu.Lock()
	defer allocatedPortsMu.Unlock()
	if _, dup := allocatedPorts[addr]; dup {
		return false
	}
	allocatedPorts[addr] = struct{}{}
	return true
}

// freeUDPPort asks the kernel for a free UDP port on 127.0.0.1 and
// returns "127.0.0.1:port" ready for the Bind field. Guarantees the
// returned port has not been dispensed earlier in this process.
func freeUDPPort(t *testing.T) string {
	t.Helper()
	const maxAttempts = 64
	for attempt := 0; attempt < maxAttempts; attempt++ {
		conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("listen on free UDP port: %v", err)
		}
		bound := conn.LocalAddr().String()
		_ = conn.Close()
		if claimPort(bound) {
			return bound
		}
	}
	t.Fatalf("freeUDPPort: %d attempts all returned previously-allocated ports", maxAttempts)
	return ""
}

// freeTCPPort asks the kernel for a free TCP port on 127.0.0.1.
// Same race-avoidance as freeUDPPort.
func freeTCPPort(t *testing.T) string {
	t.Helper()
	const maxAttempts = 64
	for attempt := 0; attempt < maxAttempts; attempt++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen on free TCP port: %v", err)
		}
		bound := l.Addr().String()
		_ = l.Close()
		if claimPort(bound) {
			return bound
		}
	}
	t.Fatalf("freeTCPPort: %d attempts all returned previously-allocated ports", maxAttempts)
	return ""
}
