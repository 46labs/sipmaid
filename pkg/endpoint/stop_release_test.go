package endpoint

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestStopReleasesListener: once Stop returns, the SIP port is free for the
// next scenario's endpoint, a wildcard bind included (dut-advertise-wildcard-
// bind follows a 127.0.0.1 scenario on the same ports in the DUT suite).
func TestStopReleasesListener(t *testing.T) {
	uacAddr, uasAddr := freeUDPPort(t), freeUDPPort(t)
	for i := range 30 {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		uas := NewDiago("UAS")
		require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
		uac := NewDiago("UAC")
		uac.SetTargetResolver(func(string) string { return uasAddr })
		require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))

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
			conn, err := net.ListenPacket("udp", net.JoinHostPort("0.0.0.0", port))
			require.NoError(t, err, "iteration %d: the port %s is still bound after Stop", i, addr)
			_ = conn.Close()
		}
	}
}

// TestStartFailsFastOnBusyPort: a listener that cannot bind fails Start with
// its own error at once, not after the five-second readiness wait.
func TestStartFailsFastOnBusyPort(t *testing.T) {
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
