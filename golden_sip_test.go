package sipmaid

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"

	"github.com/46labs/sipmaid/pkg/types"
)

// sipPacket is one SIP datagram from an endpoint's pcap.
type sipPacket struct {
	src     string
	payload string
}

// readSIPPackets returns the SIP datagrams of a pcap in write order. RTP and
// RTCP datagrams are skipped.
func readSIPPackets(t *testing.T, path string) []sipPacket {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	r, err := pcapgo.NewReader(f)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var out []sipPacket
	for {
		data, _, err := r.ReadPacketData()
		if err != nil {
			break
		}
		p := gopacket.NewPacket(data, layers.LayerTypeIPv4, gopacket.Default)
		ip, _ := p.Layer(layers.LayerTypeIPv4).(*layers.IPv4)
		udp, _ := p.Layer(layers.LayerTypeUDP).(*layers.UDP)
		if ip == nil || udp == nil || !isSIP(udp.Payload) {
			continue
		}
		out = append(out, sipPacket{
			src:     net.JoinHostPort(ip.SrcIP.String(), strconv.Itoa(int(udp.SrcPort))),
			payload: string(udp.Payload),
		})
	}
	return out
}

var sipStartLine = regexp.MustCompile(`^(SIP/2\.0 \d{3} |[A-Z]+ \S+ SIP/2\.0\r\n)`)

func isSIP(b []byte) bool { return sipStartLine.Match(b) }

// sipNormalizer replaces values that change between runs with placeholders.
// A value keeps its placeholder wherever it repeats, numbered by first
// appearance, so which messages share a Call-ID, tag, branch, SDP origin or
// SRTP key stays in the golden.
type sipNormalizer struct {
	seen  map[string]map[string]int
	addrs map[string]string
}

func newSIPNormalizer(td *types.TestDefinition) *sipNormalizer {
	n := &sipNormalizer{seen: map[string]map[string]int{}, addrs: map[string]string{}}
	for _, p := range td.Participants {
		if p.Bind != "" {
			n.addrs[p.Bind] = "{" + p.Name + "}"
		}
	}
	return n
}

func (n *sipNormalizer) id(kind, val string) string {
	m := n.seen[kind]
	if m == nil {
		m = map[string]int{}
		n.seen[kind] = m
	}
	i, ok := m[val]
	if !ok {
		i = len(m) + 1
		m[val] = i
	}
	return fmt.Sprintf("<%s#%d>", kind, i)
}

var ipPortRE = regexp.MustCompile(`\b(\d{1,3}(?:\.\d{1,3}){3}):(\d+)\b`)

// addr rewrites every host:port: a participant's bind becomes its name, any
// other port a placeholder.
func (n *sipNormalizer) addr(s string) string {
	return ipPortRE.ReplaceAllStringFunc(s, func(m string) string {
		if name, ok := n.addrs[m]; ok {
			return name
		}
		sub := ipPortRE.FindStringSubmatch(m)
		return sub[1] + ":<port>"
	})
}

var (
	branchRE   = regexp.MustCompile(`branch=([^;,\s]+)`)
	tagRE      = regexp.MustCompile(`tag=([^;,\s>]+)`)
	receivedRE = regexp.MustCompile(`received=[^;,\s]+`)
	rportRE    = regexp.MustCompile(`rport=\d+`)
	boundaryRE = regexp.MustCompile(`boundary="?([^;"\s]+)"?`)
	// A digest answer's client nonce, and the hash over it, vary by run.
	digestRE = regexp.MustCompile(`\b(cnonce|response)="[^"]*"`)
	// Headers that vary by run or by message length and carry no behavior.
	skipHeader = map[string]bool{"content-length": true, "date": true}
)

func (n *sipNormalizer) header(name, val string) string {
	val = n.addr(val)
	switch strings.ToLower(name) {
	case "call-id", "i":
		return n.id("call-id", val)
	case "via", "v":
		val = branchRE.ReplaceAllStringFunc(val, func(m string) string {
			return "branch=" + n.id("branch", m[len("branch="):])
		})
		val = receivedRE.ReplaceAllString(val, "received=<ip>")
		val = rportRE.ReplaceAllString(val, "rport=<port>")
	case "identity":
		return "<identity>"
	case "authorization", "proxy-authorization":
		return digestRE.ReplaceAllString(val, `${1}="<${1}>"`)
	case "rseq":
		return n.id("rseq", val)
	case "rack":
		if rseq, rest, ok := strings.Cut(val, " "); ok {
			return n.id("rseq", rseq) + " " + rest
		}
	}
	return tagRE.ReplaceAllStringFunc(val, func(m string) string {
		return "tag=" + n.id("tag", m[len("tag="):])
	})
}

var (
	sdpOriginRE = regexp.MustCompile(`^o=(\S+) (\S+) (\S+) (IN IP[46] \S+)$`)
	sdpMediaRE  = regexp.MustCompile(`^m=(\S+) (\d+) (.*)$`)
	sdpConnRE   = regexp.MustCompile(`^c=(IN IP[46]) (\S+)$`)
	sdpCryptoRE = regexp.MustCompile(`inline:[^|;\s]+`)
	sdpRTCPRE   = regexp.MustCompile(`^a=rtcp:\d+`)
	sdpSSRCRE   = regexp.MustCompile(`^a=ssrc:(\d+)`)
)

// sdpLine keeps port 0 (a declined section) and 0.0.0.0 (hold) as written.
func (n *sipNormalizer) sdpLine(line string) string {
	switch {
	case sdpOriginRE.MatchString(line):
		m := sdpOriginRE.FindStringSubmatch(line)
		return fmt.Sprintf("o=%s %s %s %s", m[1], n.id("sid", m[2]), n.id("ver", m[3]), n.ip(m[4]))
	case sdpMediaRE.MatchString(line):
		m := sdpMediaRE.FindStringSubmatch(line)
		port := "<port>"
		if m[2] == "0" {
			port = "0"
		}
		return fmt.Sprintf("m=%s %s %s", m[1], port, m[3])
	case sdpConnRE.MatchString(line):
		m := sdpConnRE.FindStringSubmatch(line)
		return "c=" + m[1] + " " + n.ip(m[2])
	case sdpRTCPRE.MatchString(line):
		return "a=rtcp:<port>" + strings.TrimPrefix(line, sdpRTCPRE.FindString(line))
	case sdpSSRCRE.MatchString(line):
		m := sdpSSRCRE.FindStringSubmatch(line)
		return "a=ssrc:" + n.id("ssrc", m[1]) + strings.TrimPrefix(line, m[0])
	}
	return sdpCryptoRE.ReplaceAllStringFunc(line, func(m string) string {
		return "inline:" + n.id("key", m)
	})
}

// ip keeps loopback and the unspecified address; any other address, which
// depends on the machine, becomes a placeholder.
func (n *sipNormalizer) ip(s string) string {
	host := s
	if i := strings.LastIndex(s, " "); i >= 0 {
		host = s[i+1:]
	}
	if host == "127.0.0.1" || host == "0.0.0.0" || host == "::" || host == "::1" {
		return s
	}
	return strings.TrimSuffix(s, host) + "<ip>"
}

// message renders one SIP datagram: start line, headers sorted by name, body.
func (n *sipNormalizer) message(payload string) string {
	head, body, _ := strings.Cut(payload, "\r\n\r\n")
	lines := strings.Split(head, "\r\n")
	var b strings.Builder
	b.WriteString(n.addr(lines[0]))
	b.WriteByte('\n')

	type hdr struct{ name, val string }
	var hs []hdr
	boundary := ""
	for _, l := range lines[1:] {
		name, val, ok := strings.Cut(l, ":")
		if !ok {
			hs = append(hs, hdr{l, ""})
			continue
		}
		name, val = strings.TrimSpace(name), strings.TrimSpace(val)
		if skipHeader[strings.ToLower(name)] {
			continue
		}
		if strings.EqualFold(name, "content-type") {
			if m := boundaryRE.FindStringSubmatch(val); m != nil {
				boundary = m[1]
				val = strings.Replace(val, boundary, "<boundary>", 1)
			}
		}
		hs = append(hs, hdr{name, n.header(name, val)})
	}
	sort.SliceStable(hs, func(i, j int) bool {
		return strings.ToLower(hs[i].name) < strings.ToLower(hs[j].name)
	})
	for _, h := range hs {
		fmt.Fprintf(&b, "  %s: %s\n", h.name, h.val)
	}

	if body != "" {
		b.WriteString("  --")
		if strings.Count(body, "\r\n") != strings.Count(body, "\n") {
			b.WriteString(" mixed-eol")
		}
		b.WriteByte('\n')
		text, hadEOL := strings.CutSuffix(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
		for l := range strings.SplitSeq(text, "\n") {
			if boundary != "" {
				l = strings.ReplaceAll(l, boundary, "<boundary>")
			}
			fmt.Fprintf(&b, "  %s\n", n.sdpLine(n.addr(l)))
		}
		if !hadEOL {
			b.WriteString("  <no final eol>\n")
		}
	}
	return b.String()
}

// sentMessage is one distinct message an endpoint sent, as captured and as
// rendered, and how many byte-identical copies of it followed.
type sentMessage struct {
	raw    string
	text   string
	copies int
}

// reduceCaptures renders the SIP traffic of every endpoint pcap under dir.
// Per participant, in scenario order: the messages it sent, in order, each
// with its normalized headers and body, then the start lines of the messages
// it received, sorted. Receive order is not stable: a peer's back-to-back ACK
// and BYE reach separate handler goroutines, which log them in either order.
// Without a DUT every received message is a peer's sent one, so its content
// is already in the peer's section. Placeholders are numbered over the sent
// messages in that order, which is fixed by the scenario. A sent message
// byte-identical to an earlier one is a @retransmit copy, written on its own
// timer while the scenario moves on, so it is counted on the original instead
// of placed in the sequence.
func reduceCaptures(t *testing.T, dir string, td *types.TestDefinition) string {
	t.Helper()
	n := newSIPNormalizer(td)
	var b strings.Builder
	for _, p := range td.Participants {
		if !p.IsControlled() {
			continue
		}
		path := filepath.Join(dir, p.Name+".pcap")
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("no capture for %s: %v", p.Name, err)
		}
		fmt.Fprintf(&b, "## %s\n", p.Name)
		var sent []sentMessage
		var received []string
		for _, pkt := range readSIPPackets(t, path) {
			if pkt.src != p.Bind {
				start, _, _ := strings.Cut(pkt.payload, "\r\n")
				received = append(received, n.addr(start))
				continue
			}
			if i := slices.IndexFunc(sent, func(s sentMessage) bool { return s.raw == pkt.payload }); i >= 0 {
				sent[i].copies++
				continue
			}
			sent = append(sent, sentMessage{raw: pkt.payload, text: n.message(pkt.payload)})
		}
		for _, s := range sent {
			fmt.Fprintf(&b, "out %s", s.text)
			if s.copies > 0 {
				fmt.Fprintf(&b, "  retransmitted %dx\n", s.copies)
			}
		}
		slices.Sort(received)
		b.WriteString("in (sorted)\n")
		for _, l := range received {
			fmt.Fprintf(&b, "  %s\n", l)
		}
	}
	return b.String()
}
