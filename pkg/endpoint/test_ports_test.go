package endpoint

import (
	"math/rand/v2"
	"net"
	"strconv"
	"sync"
	"testing"
)

// allocatedPorts tracks every UDP/TCP port returned by freeUDPPort /
// freeTCPPort within the test process, so two calls never return the same
// port:
//   - within one test (uacAddr == uasAddr from back-to-back calls)
//   - across tests (test1's Diago still bound, or a peer still
//     retransmitting to it, when test2 asks for a port)
//
// After a port is dispensed it is never handed back. Process-lifetime
// accumulation is fine: bounded test count against a 5K-port range.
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

// Ports come from below the kernel's ephemeral range (Linux default
// 32768-60999). A port the kernel hands out for :0 is free only until the
// next :0 bind anywhere on the host, so between this helper closing it and
// the test binding it, another process (a parallel test package's RTP
// sockets, another checkout's tests) could take it. Nothing allocates from
// this range implicitly, so that cannot happen here. It stops below the
// compose DUT's rtpengine range (30000-30099, host networking), and the
// root package's TestScenarios takes 25000-29999.
const (
	testPortMin = 20000
	testPortMax = 24999
)

// freeUDPPort returns a free UDP "127.0.0.1:port" ready for the Bind
// field. Guarantees the returned port has not been dispensed earlier in
// this process.
func freeUDPPort(t *testing.T) string {
	t.Helper()
	return freePort(t, func(addr string) error {
		conn, err := net.ListenPacket("udp", addr)
		if err == nil {
			_ = conn.Close()
		}
		return err
	})
}

// freeTCPPort returns a free TCP "127.0.0.1:port". Same guarantees as
// freeUDPPort.
func freeTCPPort(t *testing.T) string {
	t.Helper()
	return freePort(t, func(addr string) error {
		l, err := net.Listen("tcp", addr)
		if err == nil {
			_ = l.Close()
		}
		return err
	})
}

func freePort(t *testing.T, probe func(addr string) error) string {
	t.Helper()
	const maxAttempts = 256
	for range maxAttempts {
		port := strconv.Itoa(testPortMin + rand.IntN(testPortMax-testPortMin+1))
		addr := net.JoinHostPort("127.0.0.1", port)
		// Probed on every address: a port a daemon holds on the host's
		// other interfaces is free on loopback but not to a wildcard bind.
		if probe(net.JoinHostPort("0.0.0.0", port)) != nil || !claimPort(addr) {
			continue
		}
		return addr
	}
	t.Fatalf("no free port in %d-%d after %d attempts", testPortMin, testPortMax, maxAttempts)
	return ""
}
