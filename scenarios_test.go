package sipmaid

import (
	"bytes"
	"context"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestScenarios runs every DUT-free scenario in tests/ on loopback, from the
// repo root (audio/ paths). Binds 15060/15062 move to free ports: pkg/runner
// uses those.
func TestScenarios(t *testing.T) {
	files, err := filepath.Glob("tests/*.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no scenarios in tests/")
	}
	used := map[string]bool{}
	ports := strings.NewReplacer("127.0.0.1:15060", freeUDPAddr(t, used), "127.0.0.1:15062", freeUDPAddr(t, used))

	dir := t.TempDir()
	var paths []string
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(src, []byte("type=passthrough")) {
			continue
		}
		p := filepath.Join(dir, filepath.Base(f))
		if err := os.WriteFile(p, []byte(ports.Replace(string(src))), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}

	var out bytes.Buffer
	if err := Run(context.Background(), paths, WithOutput(&out)); err != nil {
		t.Fatalf("scenarios failed: %v\n%s", err, out.String())
	}
}

// freeUDPAddr returns a free loopback UDP address in 25000-29999: below the
// ephemeral range and rtpengine's 30000-30099, and off pkg/endpoint's
// 20000-24999, which runs in parallel.
func freeUDPAddr(t *testing.T, used map[string]bool) string {
	t.Helper()
	for range 256 {
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(25000+rand.IntN(5000)))
		if used[addr] {
			continue
		}
		conn, err := net.ListenPacket("udp", addr)
		if err != nil {
			continue
		}
		_ = conn.Close()
		used[addr] = true
		return addr
	}
	t.Fatal("no free UDP port")
	return ""
}
