//go:build !linux

package endpoint

import "net"

// readBufferSize is 0 (unknown) where the granted size is not read back.
func readBufferSize(*net.UDPConn) int { return 0 }
