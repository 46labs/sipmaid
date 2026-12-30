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
// scenarios.
//
// IPv6 source/destination addresses are rejected. The cert scenarios are
// IPv4-only; an IPv6 Writer can be added without breaking the v4 API.
package capture

import (
	"bufio"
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

// queueLen is how many packets WriteUDP queues before it waits for the file.
const queueLen = 4096

// Writer wraps a libpcap-format file and synthesizes IPv4 + UDP frames
// around caller-supplied payloads. A goroutine writes the file, so a disk
// that takes long to write does not hold up the caller, which may be
// sending RTP. Close reports a write error.
//
// Writer is safe for concurrent use by multiple goroutines.
type Writer struct {
	mu     sync.RWMutex
	closed bool
	queue  chan packet
	done   chan struct{}
	closer io.Closer
	// err is the first write error; Close reads it once done is closed.
	err error
}

type packet struct {
	ci   gopacket.CaptureInfo
	data []byte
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
	bw := bufio.NewWriter(w)
	pw := pcapgo.NewWriter(bw)
	if err := pw.WriteFileHeader(snaplen, layers.LinkTypeRaw); err != nil {
		return nil, fmt.Errorf("capture: write pcap header: %w", err)
	}
	if err := bw.Flush(); err != nil {
		return nil, fmt.Errorf("capture: write pcap header: %w", err)
	}
	cw := &Writer{queue: make(chan packet, queueLen), done: make(chan struct{}), closer: closer}
	go cw.run(pw, bw)
	return cw, nil
}

// run writes queued packets in order and flushes whenever the queue is empty.
func (w *Writer) run(pw *pcapgo.Writer, bw *bufio.Writer) {
	defer close(w.done)
	for p := range w.queue {
		if err := pw.WritePacket(p.ci, p.data); err != nil {
			w.fail(fmt.Errorf("capture: write packet: %w", err))
		}
		if len(w.queue) == 0 {
			if err := bw.Flush(); err != nil {
				w.fail(fmt.Errorf("capture: write packet: %w", err))
			}
		}
	}
	if err := bw.Flush(); err != nil {
		w.fail(fmt.Errorf("capture: write packet: %w", err))
	}
}

func (w *Writer) fail(err error) {
	if w.err == nil {
		w.err = err
	}
}

// WriteUDP synthesizes an IPv4 + UDP frame around payload and queues it
// for the file with the given timestamp.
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

	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.closed {
		return ErrClosed
	}
	w.queue <- packet{ci: gopacket.CaptureInfo{Timestamp: ts, CaptureLength: len(data), Length: len(data)}, data: data}
	return nil
}

// Close writes the queued packets and finalizes the pcap file. Safe to
// call multiple times; the second and subsequent calls are no-ops.
func (w *Writer) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	close(w.queue)
	w.mu.Unlock()
	<-w.done
	err := w.err
	if w.closer != nil {
		if cerr := w.closer.Close(); err == nil {
			err = cerr
		}
	}
	return err
}
