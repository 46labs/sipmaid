//go:build integration

package endpoint

import (
	"net"
	"testing"
)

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
