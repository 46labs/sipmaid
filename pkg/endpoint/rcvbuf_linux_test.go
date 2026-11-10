package endpoint

import (
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The SIP listener asks for sipReadBuffer and gets it, up to rmem_max.
func TestSIPListenerReadBuffer(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("/proc/sys/net/core/rmem_max")
	if err != nil {
		t.Skip(err)
	}
	limit, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	d := NewDiago("UAC")
	l, _, _, err := d.openListener("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if got, want := readBufferSize(l.(*net.UDPConn)), min(sipReadBuffer, limit); got != want {
		t.Fatalf("receive buffer %d, want %d (min of %d asked and rmem_max %d)", got, want, sipReadBuffer, limit)
	}
}
