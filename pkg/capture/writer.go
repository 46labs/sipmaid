// Package capture writes synthesized UDP packets to a libpcap-format
// file for post-test debugging. SIP, RTP, and RTCP traffic observed by
// sipmaid endpoints is wrapped in synthetic IPv4 + UDP headers so the
// resulting file opens directly in Wireshark / tshark with the right
// dissector applied.
//
// On-disk format is classic libpcap (LINKTYPE_RAW = 101): each packet
// begins with the IPv4 header. No Ethernet framing is synthesized
// because sipmaid never observes L2 — RTP/RTCP arrive as parsed pion
// types, SIP arrives as parsed sipgo messages.
//
// pcapng is not used. pcapng's per-interface metadata blocks add no
// value for fully synthetic frames and Wireshark/tshark read classic
// pcap natively.
//
// SIP-over-TCP/TLS is not captured by this package — Writer only
// synthesizes UDP frames. SIP-over-UDP, RTP, and RTCP cover the cert
// scenarios that drive cluster-5.
//
// IPv6 source/destination addresses are rejected. The cert scenarios
// driving cluster-5 are IPv4-only; an IPv6 Writer can be added later
// without breaking the v4 API.
package capture

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"
)

// snaplen is the maximum captured packet length recorded in the pcap
// file header. 65535 is the libpcap convention for "capture the entire
// packet" and the upper bound on a single IPv4 datagram.
const snaplen = 65535

// ErrClosed is returned by WriteUDP after Close has been called.
var ErrClosed = errors.New("capture: writer closed")

// ErrIPv6Unsupported is returned by WriteUDP when either address is
// not an IPv4 address. See the package doc for rationale.
var ErrIPv6Unsupported = errors.New("capture: IPv6 addresses not supported")

// Writer wraps a libpcap-format file and synthesizes IPv4 + UDP frames
// around caller-supplied payloads.
//
// Writer is safe for concurrent use by multiple goroutines.
type Writer struct {
	mu     sync.Mutex
	pcap   *pcapgo.Writer
	closer io.Closer
	closed bool
}

// New opens the named file for writing and returns a Writer that
// records a classic libpcap header with LINKTYPE_RAW.
func New(filename string) (*Writer, error) {
	f, err := os.Create(filename)
	if err != nil {
		return nil, fmt.Errorf("capture: open %q: %w", filename, err)
	}
	w, err := newWriter(f, f)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return w, nil
}

// NewWriter wraps an arbitrary io.Writer (typically a *os.File or
// bytes.Buffer). closer is invoked by Close; pass nil if the underlying
// writer doesn't need closing.
func NewWriter(w io.Writer, closer io.Closer) (*Writer, error) {
	return newWriter(w, closer)
}

func newWriter(w io.Writer, closer io.Closer) (*Writer, error) {
	pw := pcapgo.NewWriter(w)
	if err := pw.WriteFileHeader(snaplen, layers.LinkTypeRaw); err != nil {
		return nil, fmt.Errorf("capture: write pcap header: %w", err)
	}
	return &Writer{pcap: pw, closer: closer}, nil
}

// WriteUDP synthesizes an IPv4 + UDP frame around payload and appends
// it to the pcap file with the given timestamp.
//
// srcIP and dstIP must be IPv4 (To4() non-nil). srcPort and dstPort are
// the UDP source / destination ports. payload may be empty.
func (w *Writer) WriteUDP(srcIP, dstIP net.IP, srcPort, dstPort uint16, payload []byte, ts time.Time) error {
	src4 := srcIP.To4()
	dst4 := dstIP.To4()
	if src4 == nil || dst4 == nil {
		return ErrIPv6Unsupported
	}

	ip := &layers.IPv4{
		Version:  4,
		IHL:      5,
		TTL:      64,
		Protocol: layers.IPProtocolUDP,
		SrcIP:    src4,
		DstIP:    dst4,
	}
	udp := &layers.UDP{
		SrcPort: layers.UDPPort(srcPort),
		DstPort: layers.UDPPort(dstPort),
	}
	if err := udp.SetNetworkLayerForChecksum(ip); err != nil {
		return fmt.Errorf("capture: set udp checksum context: %w", err)
	}

	buf := gopacket.NewSerializeBuffer()
	opts := gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}
	if err := gopacket.SerializeLayers(buf, opts, ip, udp, gopacket.Payload(payload)); err != nil {
		return fmt.Errorf("capture: serialize udp frame: %w", err)
	}
	data := buf.Bytes()

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return ErrClosed
	}

	ci := gopacket.CaptureInfo{
		Timestamp:     ts,
		CaptureLength: len(data),
		Length:        len(data),
	}
	if err := w.pcap.WritePacket(ci, data); err != nil {
		return fmt.Errorf("capture: write packet: %w", err)
	}
	return nil
}

// Close finalizes the pcap file. Safe to call multiple times; the
// second and subsequent calls are no-ops.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	if w.closer != nil {
		return w.closer.Close()
	}
	return nil
}
