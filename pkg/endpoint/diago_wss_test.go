//go:build integration

package endpoint

import (
	"bufio"
	"context"
	"crypto/tls"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// captureUpgrade starts a UAC over wss with the given Origin, points it at a
// TLS peer that records the WebSocket upgrade request and then closes, and
// returns that request. The INVITE itself fails because the peer never
// answers; only the upgrade is under test.
func captureUpgrade(t *testing.T, origin string) *http.Request {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cert, err := generateSelfSignedCert("127.0.0.1")
	require.NoError(t, err)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()

	got := make(chan *http.Request, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			return
		}
		got <- req
	}()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return ln.Addr().String() })
	require.NoError(t, uac.Start(ctx, types.Participant{
		Name: "UAC", Bind: freeTCPPort(t), Transport: "wss", TLSInsecure: true, Origin: origin,
	}))
	t.Cleanup(func() { _ = uac.Stop() })

	go func() {
		_ = uac.Send(ctx, types.Step{From: "UAC", To: "DUT", Method: "INVITE", Type: types.StepTypeSend})
	}()

	select {
	case req := <-got:
		return req
	case <-time.After(5 * time.Second):
		t.Fatal("no WebSocket upgrade request reached the peer")
		return nil
	}
}

// TestDiagoWSSUpgradeRequest pins RFC 7118 §4.1 (subprotocol "sip") and the
// Origin a browser sends, which OpenSIPS proto_wss can require. The second
// endpoint proves the Origin does not leak to a UA started without one, that
// is, that ws.DefaultDialer is restored after sipgo.NewUA.
func TestDiagoWSSUpgradeRequest(t *testing.T) {
	req := captureUpgrade(t, "https://portal.test")
	assert.Equal(t, "websocket", strings.ToLower(req.Header.Get("Upgrade")))
	assert.Equal(t, "sip", req.Header.Get("Sec-WebSocket-Protocol"))
	assert.Equal(t, "https://portal.test", req.Header.Get("Origin"))

	req = captureUpgrade(t, "")
	assert.Equal(t, "sip", req.Header.Get("Sec-WebSocket-Protocol"))
	assert.Empty(t, req.Header.Get("Origin"), "Origin leaked from the previous endpoint")
}

// TestDiagoWSSLoopbackCall drives INVITE, 200, ACK and a UAS-initiated BYE
// between two wss endpoints. The BYE is the in-dialog case: it is addressed
// to the UAC's Contact, which carries transport=ws per RFC 7118 §5.2, and
// must still travel over wss to the UAC's listener.
func TestDiagoWSSLoopbackCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	uacAddr := freeTCPPort(t)
	uasAddr := freeTCPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{
		Name: "UAS", Bind: uasAddr, Transport: "wss", TLSInsecure: true,
	}))
	t.Cleanup(func() { _ = uas.Stop() })

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{
		Name: "UAC", Bind: uacAddr, Transport: "wss", TLSInsecure: true, Origin: "https://portal.test",
	}))
	t.Cleanup(func() { _ = uac.Stop() })

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	hdrs := uas.LastReceivedHeaders()
	assert.True(t, strings.HasPrefix(hdrs["Via"], "SIP/2.0/WSS "), "Via: %q", hdrs["Via"])
	assert.Contains(t, hdrs["Contact"], "sip:uac@"+uacAddr+";transport=ws")
	require.NotNil(t, uac.LastSentTransport().TLS, "UAC client-side TLS state")
	require.NotNil(t, uas.LastReceivedTransport().TLS, "UAS server-side TLS state")

	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	assert.Contains(t, uac.LastReceivedHeaders()["Contact"], ";transport=ws", "2xx Contact")

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	// In-dialog, UAS to UAC. sipgo would pick plain ws from the Contact's
	// transport parameter; pinTransport keeps it on wss.
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", Method: "BYE", Type: types.StepTypeSend}))
	_, err = uac.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(uac.LastReceivedHeaders()["Via"], "SIP/2.0/WSS "), "BYE Via")
	require.NotNil(t, uac.LastReceivedTransport().TLS, "UAC accepted the UAS's wss connection")

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uas.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
}

// TestDiagoWSSEndpointAcceptsInbound is the wss twin of the TLS listener
// contract: a UAC-named endpoint terminates TLS on its bind port.
func TestDiagoWSSEndpointAcceptsInbound(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	addr := freeTCPPort(t)
	d := NewDiago("UAC")
	require.NoError(t, d.Start(ctx, types.Participant{Name: "UAC", Bind: addr, Transport: "wss"}))
	t.Cleanup(func() { _ = d.Stop() })

	conn, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true})
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.Handshake())
	require.NotNil(t, d.LastReceivedTransport().TLS)
}

// TestDiagoWSSSingleConnection pins that one WebSocket carries every request
// an endpoint sends, as a browser's does. sipgo keys its WSS pool by the local
// address (the laddr/raddr swap in transport_wss.go), which with an ephemeral
// local port dials anew per request; behind a load balancer those dials land
// on different replicas. The peer here counts TLS accepts across two REGISTERs.
func TestDiagoWSSSingleConnection(t *testing.T) {
	ports := wssRegisterTwice(t, false)
	assert.Len(t, ports, 1, "TLS connections opened for two requests: %v", ports)
}

// TestDiagoWSSReconnectAfterPeerClose pins the other half: once the peer has
// closed the WebSocket, the next request dials afresh instead of failing on
// the address of a connection that is gone.
func TestDiagoWSSReconnectAfterPeerClose(t *testing.T) {
	ports := wssRegisterTwice(t, true)
	require.Len(t, ports, 2, "TLS connections opened when the peer closed after the first: %v", ports)
	// The re-dial comes from a fresh ephemeral port, not the dead
	// connection's: the host:0 alias sipgo leaves behind must not be trusted.
	assert.NotEqual(t, ports[0], ports[1], "second connection reused the closed connection's local port")
}

// wssRegisterTwice runs two REGISTERs from one wss endpoint against a peer
// that answers 200 and, when closeAfterFirst is set, drops the connection
// after its first answer. It returns the client address of every TLS
// connection the peer accepted.
func wssRegisterTwice(t *testing.T, closeAfterFirst bool) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cert, err := generateSelfSignedCert("127.0.0.1")
	require.NoError(t, err)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()

	accepted := make(chan string, 8)
	upgrader := ws.Upgrader{Protocol: func(p []byte) bool { return string(p) == "sip" }}
	parser := sip.NewParser()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- conn.RemoteAddr().String()
			go func() {
				defer func() { _ = conn.Close() }()
				if _, err := upgrader.Upgrade(conn); err != nil {
					return
				}
				for {
					data, err := wsutil.ReadClientText(conn)
					if err != nil {
						return
					}
					msg, err := parser.ParseSIP(data)
					if err != nil {
						continue
					}
					req, ok := msg.(*sip.Request)
					if !ok {
						continue
					}
					res := sip.NewResponseFromRequest(req, 200, "OK", nil)
					if err := wsutil.WriteServerText(conn, []byte(res.String())); err != nil {
						return
					}
					if closeAfterFirst {
						return
					}
				}
			}()
		}
	}()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return ln.Addr().String() })
	require.NoError(t, uac.Start(ctx, types.Participant{
		Name: "UAC", Bind: freeTCPPort(t), Transport: "wss", TLSInsecure: true, Origin: "https://portal.test",
	}))
	t.Cleanup(func() { _ = uac.Stop() })

	for i := 0; i < 2; i++ {
		if i == 1 && closeAfterFirst {
			// sipgo learns of the close from its read loop; give it the
			// chance before the next send asks for a connection.
			require.Eventually(t, func() bool {
				_, err := uac.client.TransportLayer().GetConnection("wss", uac.wssConnKey)
				return err != nil
			}, 5*time.Second, 10*time.Millisecond, "closed WebSocket still in sipgo's pool")
		}
		require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "DUT", Method: "REGISTER", Type: types.StepTypeSend}))
		_, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
		require.NoError(t, err, "REGISTER %d", i+1)
	}
	var ports []string
	for {
		select {
		case p := <-accepted:
			ports = append(ports, p)
			continue
		default:
		}
		return ports
	}
}
