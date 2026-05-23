//go:build integration

package endpoint

import (
	"net"
	"testing"
)

// freeUDPPort asks the kernel for a free UDP port on 127.0.0.1 and
// returns "127.0.0.1:port" ready for the Bind field.
func freeUDPPort(t *testing.T) string {
	t.Helper()
	addr, err := net.ResolveUDPAddr("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve free UDP port: %v", err)
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		t.Fatalf("listen on free UDP port: %v", err)
	}
	bound := conn.LocalAddr().String()
	_ = conn.Close()
	return bound
}

// freeTCPPort asks the kernel for a free TCP port on 127.0.0.1.
// Used by tests that bind TCP/TLS endpoints.
func freeTCPPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on free TCP port: %v", err)
	}
	bound := l.Addr().String()
	_ = l.Close()
	return bound
}
