package endpoint

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// bindOn returns a free port from the shared claim pool, rebased onto host.
// Loopback is a /8, so binding 127.0.0.2 while advertising 127.0.0.1 gives a
// real bind/advertise split on one machine.
func bindOn(t *testing.T, host string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(freeUDPPort(t))
	require.NoError(t, err)
	return net.JoinHostPort(host, port)
}

// TestAdvertisedAddressOnTheWire is the acceptance gate for the bind/advertise
// split: a UAC that binds 127.0.0.2 and advertises 127.0.0.3 (SIP) plus
// 127.0.0.4 (media) must put the ADVERTISED addresses in Via, Contact, From,
// and the SDP c= / o= lines of the INVITE the peer actually receives.
//
// The UAS only receives here. Replying would send the 200 back to the INVITE's
// source (127.0.0.2), and nothing listens on the advertised address in a
// single-host test — that is the NAT the attributes exist for.
func TestAdvertisedAddressOnTheWire(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	const (
		advSIPHost   = "127.0.0.3"
		advSIPPort   = "15999"
		advMediaHost = "127.0.0.4"
	)
	advSIP := net.JoinHostPort(advSIPHost, advSIPPort)

	uasAddr := freeUDPPort(t)
	uacBind := bindOn(t, "127.0.0.2")

	uas := NewDiago("UAS")
	require.NoError(t, uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      uasAddr,
		Transport: "udp",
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
		Name:           "UAC",
		Bind:           uacBind,
		AdvertiseSIP:   advSIP,
		AdvertiseMedia: advMediaHost,
		Transport:      "udp",
	}))
	t.Cleanup(func() { _ = uac.Stop() })

	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
	}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	hdrs := uas.LastReceivedHeaders()
	assert.Contains(t, hdrs["Via"], advSIP, "Via sent-by")
	assert.Contains(t, hdrs["Contact"], "sip:uac@"+advSIP, "Contact")
	assert.Contains(t, hdrs["From"], advSIPHost, "From URI host")

	// The bind address must appear in none of them.
	bindHost, _, err := net.SplitHostPort(uacBind)
	require.NoError(t, err)
	for _, name := range []string{"Via", "Contact", "From"} {
		assert.NotContains(t, hdrs[name], bindHost, "%s leaked the bind host", name)
	}

	body := string(uas.LastReceivedBody())
	require.NotEmpty(t, body, "INVITE carried no SDP")
	assert.Contains(t, body, "c=IN IP4 "+advMediaHost, "SDP connection address")
	for line := range strings.SplitSeq(body, "\n") {
		if strings.HasPrefix(line, "o=") {
			assert.Contains(t, line, advMediaHost, "SDP origin address")
		}
	}
	assert.NotContains(t, body, bindHost, "SDP leaked the bind host")
}

// TestAdvertisedAddressDefaultsToBind is the no-regression half: with no
// advertise_* attributes, every advertised field stays the bind address.
func TestAdvertisedAddressDefaultsToBind(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uasAddr := freeUDPPort(t)
	uacAddr := freeUDPPort(t)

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
		Name: "UAC", Bind: uacAddr, Transport: "udp",
	}))
	t.Cleanup(func() { _ = uac.Stop() })

	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
	}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	hdrs := uas.LastReceivedHeaders()
	assert.Contains(t, hdrs["Via"], uacAddr)
	assert.Contains(t, hdrs["Contact"], "sip:uac@"+uacAddr)
	assert.Contains(t, string(uas.LastReceivedBody()), "c=IN IP4 127.0.0.1")
}

// TestWildcardBindAdvertises covers the combination the attributes exist for
// locally: a wildcard bind (reachable on every interface, unroutable as an
// advertisement) paired with advertise_sip. It is also the regression test for
// the pool key — a wildcard UDP listener registers as "[::]:port", so keying
// the readiness poll and the client's connection address on the literal
// "0.0.0.0:port" times out at Start.
//
// The UAS replies here, and the 200 has to arrive on the wildcard socket, so
// the test proves the advertised address is reachable and not just written.
func TestWildcardBindAdvertises(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uasAddr := freeUDPPort(t)
	advertised := freeUDPPort(t) // 127.0.0.1:port — what the UAC claims
	_, uacPort, err := net.SplitHostPort(advertised)
	require.NoError(t, err)
	uacBind := net.JoinHostPort("0.0.0.0", uacPort)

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
		Name:           "UAC",
		Bind:           uacBind,
		AdvertiseSIP:   advertised,
		AdvertiseMedia: "127.0.0.1",
		Transport:      "udp",
	}))
	t.Cleanup(func() { _ = uac.Stop() })

	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
	}))
	_, err = uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	hdrs := uas.LastReceivedHeaders()
	assert.Contains(t, hdrs["Via"], advertised)
	assert.Contains(t, hdrs["Contact"], "sip:uac@"+advertised)
	assert.NotContains(t, hdrs["Via"], "0.0.0.0")
	assert.Contains(t, string(uas.LastReceivedBody()), "c=IN IP4 127.0.0.1")

	// The response must reach the wildcard-bound socket.
	require.NoError(t, uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
}
