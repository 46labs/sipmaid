//go:build integration

package endpoint

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/capture"
	"github.com/46labs/sipmaid/pkg/types"
)

// readPcap returns the UDP layers of every IPv4/UDP packet in the file.
func readPcap(t *testing.T, path string) []*layers.UDP {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	r, err := pcapgo.NewReader(f)
	require.NoError(t, err)
	require.Equal(t, layers.LinkTypeRaw, r.LinkType())

	var out []*layers.UDP
	for {
		data, _, err := r.ReadPacketData()
		if err != nil {
			break
		}
		pkt := gopacket.NewPacket(data, layers.LayerTypeIPv4, gopacket.Default)
		udp, _ := pkt.Layer(layers.LayerTypeUDP).(*layers.UDP)
		if udp != nil {
			out = append(out, udp)
		}
	}
	return out
}

// TestDiagoCapture_SIPMessages_RecordedToPcap is the acceptance gate for
// sub-cycle #3 SIP capture. With SetCapture wired BEFORE Start, an
// INVITE/200/ACK exchange between two Diago endpoints must produce a
// pcap file on each side containing UDP frames whose payload contains
// the SIP method strings.
func TestDiagoCapture_SIPMessages_RecordedToPcap(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	dir := t.TempDir()
	uacPath := filepath.Join(dir, "uac.pcap")
	uasPath := filepath.Join(dir, "uas.pcap")

	uacW, err := capture.New(uacPath)
	require.NoError(t, err)
	uasW, err := capture.New(uasPath)
	require.NoError(t, err)

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetCapture(uasW)
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      uasAddr,
		Transport: "udp",
	}))
	t.Cleanup(func() { _ = uas.Stop() })

	uac := NewDiago("UAC")
	uac.SetCapture(uacW)
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{
		Name:      "UAC",
		Bind:      uacAddr,
		Transport: "udp",
	}))
	t.Cleanup(func() { _ = uac.Stop() })

	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
	}))
	_, err = uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	require.NoError(t, uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)

	require.NoError(t, uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend,
	}))

	// Give the ACK transport a beat, then close. SIP capture writes
	// fire synchronously at append-to-msgLog time, so no other wait is
	// required.
	time.Sleep(200 * time.Millisecond)
	require.NoError(t, uacW.Close())
	require.NoError(t, uasW.Close())

	// UAC pcap should contain the outbound INVITE, outbound ACK, and
	// inbound 200. Verify by scanning payloads for the method strings.
	uacPkts := readPcap(t, uacPath)
	require.NotEmpty(t, uacPkts, "UAC pcap must contain at least one UDP frame")
	dumpPayloadsOnFail(t, "UAC", uacPkts)
	assertPayloadContains(t, "UAC", uacPkts, "INVITE sip:")
	assertPayloadContains(t, "UAC", uacPkts, "SIP/2.0 200")
	assertPayloadContains(t, "UAC", uacPkts, "ACK sip:")

	// UAS pcap should contain the inbound INVITE, outbound 200, and
	// inbound ACK.
	uasPkts := readPcap(t, uasPath)
	require.NotEmpty(t, uasPkts, "UAS pcap must contain at least one UDP frame")
	dumpPayloadsOnFail(t, "UAS", uasPkts)
	assertPayloadContains(t, "UAS", uasPkts, "INVITE sip:")
	assertPayloadContains(t, "UAS", uasPkts, "SIP/2.0 200")
	assertPayloadContains(t, "UAS", uasPkts, "ACK sip:")
}

func assertPayloadContains(t *testing.T, who string, pkts []*layers.UDP, needle string) {
	t.Helper()
	for _, p := range pkts {
		if len(p.Payload) > 0 && bytesContainsString(p.Payload, needle) {
			return
		}
	}
	assert.Failf(t, "missing payload",
		"%s pcap: no UDP frame contains %q (across %d frames)",
		who, needle, len(pkts))
}

func dumpPayloadsOnFail(t *testing.T, who string, pkts []*layers.UDP) {
	t.Helper()
	if !t.Failed() {
		t.Cleanup(func() {
			if !t.Failed() {
				return
			}
			for i, p := range pkts {
				t.Logf("%s pkt %d: %s:%d -> %s:%d (%d bytes): %s",
					who, i, "?", p.SrcPort, "?", p.DstPort, len(p.Payload),
					firstLine(p.Payload))
			}
		})
	}
}

func firstLine(b []byte) string {
	if i := indexByte(b, '\r'); i >= 0 {
		return string(b[:i])
	}
	if i := indexByte(b, '\n'); i >= 0 {
		return string(b[:i])
	}
	if len(b) > 80 {
		return string(b[:80]) + "..."
	}
	return string(b)
}

func indexByte(b []byte, c byte) int {
	for i, x := range b {
		if x == c {
			return i
		}
	}
	return -1
}

// TestDiagoCapture_RTP_RecordedToPcap verifies that with SetCapture
// wired, RTP packets written by an endpoint are recorded into its pcap
// file (outbound) AND into the peer's pcap file (inbound, via the
// peer's read loop).
func TestDiagoCapture_RTP_RecordedToPcap(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	dir := t.TempDir()
	uacPath := filepath.Join(dir, "uac.pcap")
	uasPath := filepath.Join(dir, "uas.pcap")

	uacW, err := capture.New(uacPath)
	require.NoError(t, err)
	uasW, err := capture.New(uasPath)
	require.NoError(t, err)

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetCapture(uasW)
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	t.Cleanup(func() { _ = uas.Stop() })

	uac := NewDiago("UAC")
	uac.SetCapture(uacW)
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}))
	t.Cleanup(func() { _ = uac.Stop() })

	// Standard INVITE/200/ACK to establish a media session on both sides.
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))

	// Give ACK a beat so RTP session initializes on both sides.
	time.Sleep(100 * time.Millisecond)

	// UAS-side reader loop: pump UAC->UAS RTP packets through the
	// observer chain so the UAS pcap records them as inbound RTP.
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			buf := make([]byte, media.RTPBufSize)
			pkt := &rtp.Packet{}
			if _, err := uas.RtpReader().Reader().ReadRTP(buf, pkt); err != nil {
				return
			}
		}
	}()

	// UAC writes 5 RTP packets.
	const nPackets = 5
	for i := 0; i < nPackets; i++ {
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    0, // PCMU
				SequenceNumber: uint16(1000 + i),
				Timestamp:      uint32(160 * i),
				SSRC:           0xCAFEBABE,
			},
			Payload: make([]byte, 160),
		}
		require.NoError(t, uac.RtpWriter().Writer().WriteRTP(pkt))
		time.Sleep(5 * time.Millisecond)
	}

	// Allow inbound RTP to be observed by UAS before closing.
	time.Sleep(200 * time.Millisecond)

	require.NoError(t, uacW.Close())
	require.NoError(t, uasW.Close())

	// UAC pcap: must contain at least nPackets outbound RTP frames.
	uacPkts := readPcap(t, uacPath)
	dumpPayloadsOnFail(t, "UAC", uacPkts)
	rtpCount := countRTPFrames(uacPkts, 0xCAFEBABE)
	assert.GreaterOrEqual(t, rtpCount, nPackets, "UAC pcap RTP frame count")

	// UAS pcap: must contain at least nPackets inbound RTP frames.
	uasPkts := readPcap(t, uasPath)
	dumpPayloadsOnFail(t, "UAS", uasPkts)
	rtpCount = countRTPFrames(uasPkts, 0xCAFEBABE)
	assert.GreaterOrEqual(t, rtpCount, nPackets, "UAS pcap RTP frame count")
}

// countRTPFrames returns the number of UDP payloads in pkts that
// successfully unmarshal as RTP with the given SSRC. Used as a robust
// "saw an RTP packet" assertion that doesn't rely on port-range
// heuristics.
func countRTPFrames(pkts []*layers.UDP, ssrc uint32) int {
	n := 0
	for _, p := range pkts {
		var rp rtp.Packet
		if err := rp.Unmarshal(p.Payload); err != nil {
			continue
		}
		if rp.SSRC == ssrc {
			n++
		}
	}
	return n
}

func bytesContainsString(haystack []byte, needle string) bool {
	if needle == "" {
		return true
	}
	nb := []byte(needle)
	for i := 0; i+len(nb) <= len(haystack); i++ {
		if string(haystack[i:i+len(nb)]) == needle {
			return true
		}
	}
	return false
}
