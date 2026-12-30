package capture_test

import (
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/capture"
)

// readPackets opens a pcap file, asserts the link type is LINKTYPE_RAW
// (101 — IPv4 header at offset 0), and returns the decoded IPv4 layers
// paired with their CaptureInfo (so timestamp / length assertions work).
type capturedPacket struct {
	pkt gopacket.Packet
	ci  gopacket.CaptureInfo
}

func readPackets(t *testing.T, path string) []capturedPacket {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	r, err := pcapgo.NewReader(f)
	require.NoError(t, err)
	require.Equal(t, layers.LinkTypeRaw, r.LinkType(), "pcap link type must be LINKTYPE_RAW")

	var pkts []capturedPacket
	for {
		data, ci, err := r.ReadPacketData()
		if err != nil {
			break
		}
		pkt := gopacket.NewPacket(data, layers.LayerTypeIPv4, gopacket.Default)
		pkts = append(pkts, capturedPacket{pkt: pkt, ci: ci})
	}
	return pkts
}

func TestNew_CreatesValidPcapHeader(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "empty.pcap")

	w, err := capture.New(path)
	require.NoError(t, err)
	require.NoError(t, w.Close())

	// Re-open and confirm the file header is a valid libpcap header with
	// LINKTYPE_RAW. Zero packets follow.
	pkts := readPackets(t, path)
	assert.Len(t, pkts, 0)
}

func TestWriteUDP_AppendsParseablePacket(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "one.pcap")

	w, err := capture.New(path)
	require.NoError(t, err)

	src := net.IPv4(10, 0, 0, 1)
	dst := net.IPv4(10, 0, 0, 2)
	payload := []byte("hello")
	ts := time.Date(2026, 6, 4, 12, 0, 0, 0, time.UTC)

	require.NoError(t, w.WriteUDP(src, dst, 5060, 5061, payload, ts))
	require.NoError(t, w.Close())

	pkts := readPackets(t, path)
	require.Len(t, pkts, 1)

	ip4Layer := pkts[0].pkt.Layer(layers.LayerTypeIPv4)
	require.NotNil(t, ip4Layer, "packet must have an IPv4 layer")
	ip4 := ip4Layer.(*layers.IPv4)
	assert.True(t, ip4.SrcIP.Equal(src), "src IP mismatch: got %s want %s", ip4.SrcIP, src)
	assert.True(t, ip4.DstIP.Equal(dst), "dst IP mismatch: got %s want %s", ip4.DstIP, dst)
	assert.Equal(t, layers.IPProtocolUDP, ip4.Protocol)

	udpLayer := pkts[0].pkt.Layer(layers.LayerTypeUDP)
	require.NotNil(t, udpLayer, "packet must have a UDP layer")
	udp := udpLayer.(*layers.UDP)
	assert.Equal(t, layers.UDPPort(5060), udp.SrcPort)
	assert.Equal(t, layers.UDPPort(5061), udp.DstPort)
	assert.Equal(t, payload, udp.Payload)
}

func TestWriteUDP_TwoPackets_PreservesOrderAndTimestamps(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "two.pcap")

	w, err := capture.New(path)
	require.NoError(t, err)

	src := net.IPv4(192, 168, 1, 10)
	dst := net.IPv4(192, 168, 1, 20)
	t0 := time.Date(2026, 6, 4, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(50 * time.Millisecond)

	require.NoError(t, w.WriteUDP(src, dst, 5004, 5005, []byte("first"), t0))
	require.NoError(t, w.WriteUDP(dst, src, 5005, 5004, []byte("second"), t1))
	require.NoError(t, w.Close())

	pkts := readPackets(t, path)
	require.Len(t, pkts, 2)

	udp0 := pkts[0].pkt.Layer(layers.LayerTypeUDP).(*layers.UDP)
	udp1 := pkts[1].pkt.Layer(layers.LayerTypeUDP).(*layers.UDP)

	assert.Equal(t, []byte("first"), udp0.Payload)
	assert.Equal(t, []byte("second"), udp1.Payload)

	// Truncate to microseconds — libpcap classic format has microsecond
	// resolution. Comparing at nanosecond resolution would falsely fail.
	assert.Equal(t, t0.Truncate(time.Microsecond), pkts[0].ci.Timestamp.UTC())
	assert.Equal(t, t1.Truncate(time.Microsecond), pkts[1].ci.Timestamp.UTC())
}

func TestWriteUDP_ConcurrentWriters_NoCorruption(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "concurrent.pcap")

	w, err := capture.New(path)
	require.NoError(t, err)

	const goroutines = 4
	const perGoroutine = 50
	const totalExpected = goroutines * perGoroutine

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := range goroutines {
		go func(g int) {
			defer wg.Done()
			src := net.IPv4(10, 0, 0, byte(g+1))
			dst := net.IPv4(10, 0, 0, 100)
			ts := time.Date(2026, 6, 4, 12, 0, 0, 0, time.UTC)
			for i := range perGoroutine {
				err := w.WriteUDP(src, dst, uint16(5060+g), 5061, []byte{byte(i)}, ts)
				assert.NoError(t, err)
			}
		}(g)
	}
	wg.Wait()
	require.NoError(t, w.Close())

	pkts := readPackets(t, path)
	require.Len(t, pkts, totalExpected, "all concurrent writes must be persisted")

	// Confirm every packet parses to a valid UDP frame (no truncation /
	// header corruption from interleaved writes).
	for i, p := range pkts {
		udpLayer := p.pkt.Layer(layers.LayerTypeUDP)
		require.NotNil(t, udpLayer, "packet %d missing UDP layer", i)
		udp := udpLayer.(*layers.UDP)
		require.Len(t, udp.Payload, 1, "packet %d payload length", i)
	}
}

func TestWriteUDP_EmptyPayload_OK(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "empty-payload.pcap")

	w, err := capture.New(path)
	require.NoError(t, err)

	src := net.IPv4(127, 0, 0, 1)
	dst := net.IPv4(127, 0, 0, 1)
	ts := time.Date(2026, 6, 4, 12, 0, 0, 0, time.UTC)

	require.NoError(t, w.WriteUDP(src, dst, 9999, 9998, nil, ts))
	require.NoError(t, w.Close())

	pkts := readPackets(t, path)
	require.Len(t, pkts, 1)

	udp := pkts[0].pkt.Layer(layers.LayerTypeUDP).(*layers.UDP)
	assert.Empty(t, udp.Payload)
}

func TestWriteUDP_AfterClose_Errors(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "closed.pcap")

	w, err := capture.New(path)
	require.NoError(t, err)
	require.NoError(t, w.Close())

	err = w.WriteUDP(net.IPv4(1, 2, 3, 4), net.IPv4(5, 6, 7, 8), 1000, 2000, []byte("x"), time.Now())
	require.Error(t, err, "WriteUDP after Close must error")
}

func TestClose_Idempotent(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "idempotent.pcap")

	w, err := capture.New(path)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	require.NoError(t, w.Close(), "second Close must be a no-op, not an error")
}

func TestWriteUDP_NonIPv4Source_Errors(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "v6.pcap")

	w, err := capture.New(path)
	require.NoError(t, err)
	defer func() { _ = w.Close() }()

	v6 := net.ParseIP("2001:db8::1")
	require.NotNil(t, v6)
	require.True(t, v6.To4() == nil, "fixture must be a pure IPv6 address")

	err = w.WriteUDP(v6, net.IPv4(10, 0, 0, 1), 5060, 5061, []byte("x"), time.Now())
	// IPv6 is out of scope for sub-cycle #3; error rather than silently
	// truncating or corrupting the frame.
	require.Error(t, err, "IPv6 source must be rejected explicitly")
}

// stalledFile, once stalled, blocks every Write until release is closed.
type stalledFile struct {
	stalled atomic.Bool
	release chan struct{}
	mu      sync.Mutex
	buf     []byte
}

func (f *stalledFile) Write(p []byte) (int, error) {
	if f.stalled.Load() {
		<-f.release
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buf = append(f.buf, p...)
	return len(p), nil
}

// TestWriteUDP_SlowFile_DoesNotBlock: a file that does not take writes
// holds up no caller; Close writes every queued packet in order.
func TestWriteUDP_SlowFile_DoesNotBlock(t *testing.T) {
	t.Parallel()
	f := &stalledFile{release: make(chan struct{})}
	w, err := capture.NewWriter(f, nil)
	require.NoError(t, err)
	f.stalled.Store(true)

	src, dst := net.IPv4(192, 168, 1, 10), net.IPv4(192, 168, 1, 20)
	const n = 100
	written := make(chan error, 1)
	go func() {
		for i := range n {
			if err := w.WriteUDP(src, dst, 5004, 5005, []byte{byte(i)}, time.Now()); err != nil {
				written <- err
				return
			}
		}
		written <- nil
	}()
	select {
	case err := <-written:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("WriteUDP waited for the file")
	}
	close(f.release)
	require.NoError(t, w.Close())

	path := filepath.Join(t.TempDir(), "slow.pcap")
	require.NoError(t, os.WriteFile(path, f.buf, 0o600))
	pkts := readPackets(t, path)
	require.Len(t, pkts, n)
	for i, p := range pkts {
		udp := p.pkt.Layer(layers.LayerTypeUDP).(*layers.UDP)
		assert.Equal(t, []byte{byte(i)}, udp.Payload, "packet %d", i)
	}
}

type failingFile struct{ n int }

func (f *failingFile) Write(p []byte) (int, error) {
	f.n++
	if f.n > 1 { // the header, flushed on its own, goes through
		return 0, os.ErrClosed
	}
	return len(p), nil
}

// TestClose_ReportsWriteError: an error the file returned comes back from Close.
func TestClose_ReportsWriteError(t *testing.T) {
	t.Parallel()
	w, err := capture.NewWriter(&failingFile{}, nil)
	require.NoError(t, err)
	require.NoError(t, w.WriteUDP(net.IPv4(192, 168, 1, 10), net.IPv4(192, 168, 1, 20), 5004, 5005, make([]byte, 5000), time.Now()))
	require.ErrorIs(t, w.Close(), os.ErrClosed)
}
