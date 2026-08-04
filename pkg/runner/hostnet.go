package runner

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// hostNetStat is a point-in-time snapshot of kernel network-health counters,
// used to attribute benchmark drops to the host (buffer overruns, conntrack
// exhaustion) rather than the harness or DUT. Linux-specific: each field is 0
// when its /proc source is unavailable (non-Linux, or conntrack not loaded).
type hostNetStat struct {
	udpInErrors     int // /proc/net/snmp  Udp:InErrors      (cumulative)
	udpRcvbufErrors int // /proc/net/snmp  Udp:RcvbufErrors  (cumulative)
	conntrack       int // nf_conntrack_count                (instantaneous)
}

// readHostNet snapshots the kernel network counters. Never errors — missing
// sources read as 0 so the sampler stays simple and cross-platform.
func readHostNet() hostNetStat {
	in, rcv := readUDPErrors("/proc/net/snmp")
	return hostNetStat{
		udpInErrors:     in,
		udpRcvbufErrors: rcv,
		conntrack:       readIntFile("/proc/sys/net/netfilter/nf_conntrack_count"),
	}
}

// readUDPErrors parses the two "Udp:" lines of /proc/net/snmp (a header naming
// the columns, then the values) and returns InErrors and RcvbufErrors.
func readUDPErrors(path string) (inErrors, rcvbufErrors int) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer func() { _ = f.Close() }()

	var header, values string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "Udp: ") {
			continue
		}
		if header == "" {
			header = line
		} else {
			values = line
			break
		}
	}
	return parseUDPErrors(header, values)
}

// parseUDPErrors maps the snmp Udp header names to their values positionally.
func parseUDPErrors(header, values string) (inErrors, rcvbufErrors int) {
	h := strings.Fields(header)
	v := strings.Fields(values)
	if len(h) == 0 || len(h) != len(v) {
		return 0, 0
	}
	for i, name := range h {
		switch name {
		case "InErrors":
			inErrors = atoiSafe(v[i])
		case "RcvbufErrors":
			rcvbufErrors = atoiSafe(v[i])
		}
	}
	return inErrors, rcvbufErrors
}

func readIntFile(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return atoiSafe(strings.TrimSpace(string(b)))
}

func atoiSafe(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
