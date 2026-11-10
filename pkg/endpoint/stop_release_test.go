package endpoint

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestStopReleasesListener: once Stop returns, the SIP port is free for the
// next scenario's endpoint on every transport, a wildcard bind included
// (dut-advertise-wildcard-bind follows a 127.0.0.1 scenario on the same ports
// in the DUT suite).
func TestStopReleasesListener(t *testing.T) {
	t.Parallel()

	for _, transport := range []string{types.TransportUDP, types.TransportTCP, types.TransportTLS, types.TransportWS, types.TransportWSS} {
		t.Run(transport, func(t *testing.T) {
			t.Parallel()

			free, rebind := freeTCPPort, func(addr string) (io.Closer, error) { return net.Listen("tcp", addr) }
			if transport == types.TransportUDP {
				free, rebind = freeUDPPort, func(addr string) (io.Closer, error) { return net.ListenPacket("udp", addr) }
			}
			uacAddr, uasAddr := free(t), free(t)
			for i := range 30 {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				uas := NewDiago("UAS")
				require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: transport, TLSInsecure: true}))
				uac := NewDiago("UAC")
				uac.SetTargetResolver(func(string) string { return uasAddr })
				require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: transport, TLSInsecure: true}))

				require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "OPTIONS", Type: types.StepTypeSend}))
				_, err := uas.Expect(ctx, types.Step{Method: "OPTIONS", Type: types.StepTypeSend}, 5*time.Second)
				require.NoError(t, err)
				require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}))
				_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
				require.NoError(t, err)

				require.NoError(t, uac.Stop())
				require.NoError(t, uas.Stop())
				cancel()
				for _, addr := range []string{uacAddr, uasAddr} {
					_, port, _ := net.SplitHostPort(addr)
					l, err := rebind(net.JoinHostPort("0.0.0.0", port))
					require.NoError(t, err, "iteration %d: the port %s is still bound after Stop", i, addr)
					_ = l.Close()
				}
			}
		})
	}
}

// TestStartFailsFastOnBusyPort: a listener that cannot bind fails Start with
// its own error at once, not after the five-second readiness wait.
func TestStartFailsFastOnBusyPort(t *testing.T) {
	t.Parallel()

	addr := freeUDPPort(t)
	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	holder, err := net.ListenPacket("udp", net.JoinHostPort("0.0.0.0", port))
	require.NoError(t, err)
	t.Cleanup(func() { _ = holder.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	started := time.Now()
	err = NewDiago("UAS").Start(ctx, types.Participant{Name: "UAS", Bind: addr, Transport: "udp"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "address already in use")
	assert.Less(t, time.Since(started), 3*time.Second, "Start waited out the readiness timeout")
}

// TestStartIPv6Bind: every transport starts on an IPv6 bind; the stream
// transports' client port is bracketed with it.
func TestStartIPv6Bind(t *testing.T) {
	t.Parallel()

	probe, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skipf("no IPv6 loopback: %v", err)
	}
	_ = probe.Close()
	for _, transport := range []string{types.TransportUDP, types.TransportTCP, types.TransportTLS, types.TransportWS, types.TransportWSS} {
		t.Run(transport, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			d := NewDiago("UAS")
			require.NoError(t, d.Start(ctx, types.Participant{Name: "UAS", Bind: "[::1]:0", Transport: transport}))
			require.NoError(t, d.Stop())
		})
	}
}

// TestStartCancelled: a context that has ended fails Start on every
// transport, not only on UDP's pool wait.
func TestStartCancelled(t *testing.T) {
	t.Parallel()

	for _, transport := range []string{types.TransportUDP, types.TransportTCP, types.TransportTLS, types.TransportWS, types.TransportWSS} {
		t.Run(transport, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			d := NewDiago("UAS")
			require.ErrorIs(t, d.Start(ctx, types.Participant{Name: "UAS", Bind: "127.0.0.1:0", Transport: transport}), context.Canceled)
			require.NoError(t, d.Stop())
		})
	}
}
