package runner

import (
	"os"
	"strconv"
	"strings"
)

// selfRSSMB returns this process's resident set size in MiB, read from
// /proc/self/statm (field 2 = resident pages). Returns 0 when unavailable
// (non-Linux). RSS is the harness memory-pressure signal for attribution: at
// the stress target, hundreds of thousands of per-call goroutines + buffers
// show up here.
func selfRSSMB() int {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(b))
	if len(fields) < 2 {
		return 0
	}
	residentPages, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0
	}
	// Use the actual OS page size (not a hard-coded 4 KiB) — arm64 and others
	// run 16/64 KiB pages, where a fixed multiplier underreports RSS.
	return residentPages * os.Getpagesize() / (1024 * 1024)
}
