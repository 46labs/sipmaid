//go:build integration

package endpoint

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/types"
)

// Does Stop() close the ACCEPTED connections, or only the listener?
//
// This is the distinction that matters in production. A peer (OpenSIPS) keeps
// its TCP connection to the runner in its own pool for tcp_connection_lifetime,
// well beyond one scenario. If the runner's Stop() never closes its side, the
// peer never sees a FIN, believes the connection is still good, and REUSES it
// for the next scenario — writing an INVITE into a socket whose owning endpoint
// is gone. The scenario then times out at 5s with no new connection attempt,
// hence no "new TLS connection established" and no ECONNREFUSED in the peer's
// log. That is exactly the shape observed on synthetic 2026-07-30 for stages
// 1, 1b, 2, 3 and 6-repro.
//
// Mechanism under test: sipgo's Server.Close() is a no-op (server.go:277).
// Accepted connections are owned by the UserAgent's transport layer, released
// only by UserAgent.Close() -> ua.tp.Close() (ua.go:105). Diago.Stop() closes
// the server and the client but never the UA, and cancelling the server context
// closes the LISTENER (proved separately) — not necessarily the accepted conns.
func TestDiagoTLSStopClosesAcceptedConn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	addr := freeTCPPort(t)
	d := NewDiago("UAS")
	if err := d.Start(ctx, types.Participant{
		Name: "UAS", Bind: addr, Transport: "tls",
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	conn, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.Handshake(); err != nil {
		t.Fatalf("handshake: %v", err)
	}

	if err := d.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// From the peer's side: after Stop(), a read should hit EOF/RST promptly if
	// the runner closed its end. If it blocks until the deadline, the peer has
	// no way to know the connection is dead — and will happily reuse it.
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 1)
	_, err = conn.Read(buf)

	switch {
	case err == nil:
		t.Fatalf("peer read returned data after Stop() — connection still live")
	case errors.Is(err, io.EOF), errors.Is(err, net.ErrClosed):
		t.Logf("connection closed cleanly after Stop(): %v", err)
	default:
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			t.Fatalf("LEAK REPRODUCED: peer saw no FIN 3s after Stop() — the accepted "+
				"connection is still open. A real peer would reuse this socket for the "+
				"next scenario and its INVITE would go nowhere. (read err: %v)", err)
		}
		t.Logf("connection closed after Stop() with: %v", err)
	}
}
