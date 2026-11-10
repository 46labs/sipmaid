package endpoint

import (
	"context"
	"net"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestEphemeralBindAdvertisesRealPort covers bind="host:0", which run.go
// defaults benchmark endpoints to. sipgo omits a zero port when serializing a
// URI or Via (uri.go:85, headers.go:932), so advertising port 0 puts a
// portless Via and Contact on the wire and the peer reads the absent UDP port
// as 5060 — addressing its responses and in-dialog requests to the wrong
// place. The endpoint must advertise the port the listener actually got.
func TestEphemeralBindAdvertisesRealPort(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	require.NoError(t, uas.Start(ctx, types.Participant{
		Name: "UAS", Bind: uasAddr, Transport: "udp",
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
		Name: "UAC", Bind: "127.0.0.1:0", Transport: "udp",
	}))
	t.Cleanup(func() { _ = uas.Stop() })

	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
	}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	hdrs := uas.LastReceivedHeaders()
	// The port is whatever the kernel handed out, so assert on shape: a
	// non-zero port is present, and it is not the 5060 a portless Via implies.
	via := hdrs["Via"]
	require.Regexp(t, `127\.0\.0\.1:\d+`, via, "Via carries no port: %q", via)
	assert.Regexp(t, `sip:uac@127\.0\.0\.1:\d+`, hdrs["Contact"])

	_, portStr, err := net.SplitHostPort(regexp.MustCompile(`127\.0\.0\.1:\d+`).FindString(via))
	require.NoError(t, err)
	assert.NotEqual(t, "0", portStr)
	assert.NotEqual(t, "5060", portStr)
}

// TestStartRefusesWildcardBind exercises the real Start, not the model in
// TestAdvertiseValidateStartAgreement: an endpoint that binds a wildcard and
// advertises nothing must fail to start rather than advertise 0.0.0.0, and it
// must do so before it binds a socket, so the address stays free.
func TestStartRefusesWildcardBind(t *testing.T) {
	t.Parallel()

	for _, bind := range []string{"0.0.0.0:15078", "[::]:15078", ":15078"} {
		t.Run(bind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			d := NewDiago("UAC")
			err := d.Start(ctx, types.Participant{Name: "UAC", Bind: bind, Transport: "udp"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "cannot be advertised")
			t.Cleanup(func() { _ = d.Stop() })

			// The refusal precedes the listener, so the port is still free.
			c, lerr := net.ListenUDP("udp", &net.UDPAddr{Port: 15078})
			require.NoError(t, lerr, "Start bound the port before refusing")
			_ = c.Close()
		})
	}

	// The same bind with advertise_sip set starts.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d := NewDiago("UAC")
	require.NoError(t, d.Start(ctx, types.Participant{
		Name: "UAC", Bind: "0.0.0.0:15079", AdvertiseSIP: "127.0.0.1:15079", Transport: "udp",
	}))
	t.Cleanup(func() { _ = d.Stop() })
	assert.Equal(t, "127.0.0.1", d.advHost)
	assert.Equal(t, 15079, d.advPort)
	assert.Equal(t, "127.0.0.1", d.advMediaIP.String())
}
