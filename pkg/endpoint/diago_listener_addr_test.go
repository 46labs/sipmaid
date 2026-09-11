//go:build integration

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
