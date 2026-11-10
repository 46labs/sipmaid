package sipmaid

import (
	"bytes"
	"context"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/46labs/sipmaid/pkg/parser"
)

// goldenExcluded names scenarios kept out of the message-sequence golden, with
// the reason. None today: every DUT-free scenario is deterministic.
var goldenExcluded = map[string]string{}

// TestScenarios runs every DUT-free scenario in tests/ on loopback, from the
// repo root (audio/ paths), and compares the SIP each endpoint captured with
// tests/golden/<scenario>.txt: a changed method or status sequence, header,
// or SDP line fails it. Each scenario runs in parallel with the others, its
// binds 15060/15062 moved to a free pair of its own and its reports and
// captures written to its own results directory.
func TestScenarios(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("tests/*.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no scenarios in tests/")
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if needsDUT(src) {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(f), ".md")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ports := strings.NewReplacer("127.0.0.1:15060", freeUDPAddr(t), "127.0.0.1:15062", freeUDPAddr(t))
			replaced := ports.Replace(string(src))
			td, err := parser.Parse(replaced)
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			dir := t.TempDir()
			p := filepath.Join(dir, filepath.Base(f))
			if err := os.WriteFile(p, []byte(replaced), 0o644); err != nil {
				t.Fatal(err)
			}
			results := filepath.Join(dir, "results")
			var out bytes.Buffer
			if err := Run(context.Background(), []string{p}, WithOutput(&out), WithResultsDir(results)); err != nil {
				t.Fatalf("scenario failed: %v\n%s", err, out.String())
			}
			if reason, ok := goldenExcluded[name]; ok {
				t.Logf("not in the golden: %s", reason)
				return
			}
			checkGolden(t, filepath.Join("tests", "golden", name+".txt"), reduceCaptures(t, filepath.Join(results, td.Name), td))
		})
	}
}

// needsDUT reports a passthrough participant aimed at a real DUT. One whose
// target is another participant's bind is a relay that relays nothing, run
// here like any other scenario.
func needsDUT(src []byte) bool {
	binds := map[string]bool{}
	var targets []string
	for _, m := range participantRE.FindAllSubmatch(src, -1) {
		attrs := map[string]string{}
		for f := range strings.FieldsSeq(string(m[1])) {
			if k, v, ok := strings.Cut(f, "="); ok {
				attrs[k] = v
			}
		}
		if attrs["type"] == "passthrough" {
			targets = append(targets, attrs["target"])
		} else if attrs["bind"] != "" {
			binds[attrs["bind"]] = true
		}
	}
	for _, t := range targets {
		if !binds[t] {
			return true
		}
	}
	return false
}

var participantRE = regexp.MustCompile(`(?m)@participant\.\S+ (.*)$`)

var (
	freeUDPMu    sync.Mutex
	freeUDPTaken = map[string]bool{}
)

// freeUDPAddr returns a free loopback UDP address in 25000-29999: below the
// ephemeral range and rtpengine's 30000-30099, and off pkg/endpoint's
// 20000-24999, which runs in parallel. It never returns an address handed
// out earlier in this process, so parallel tests cannot both probe one free.
func freeUDPAddr(t *testing.T) string {
	t.Helper()
	freeUDPMu.Lock()
	defer freeUDPMu.Unlock()
	for range 256 {
		port := strconv.Itoa(25000 + rand.IntN(5000))
		addr := net.JoinHostPort("127.0.0.1", port)
		if freeUDPTaken[addr] {
			continue
		}
		// Probed on every address: a port held on another interface is free
		// on loopback but not to a wildcard bind.
		conn, err := net.ListenPacket("udp", net.JoinHostPort("0.0.0.0", port))
		if err != nil {
			continue
		}
		_ = conn.Close()
		freeUDPTaken[addr] = true
		return addr
	}
	t.Fatal("no free UDP port")
	return ""
}

func TestNeedsDUT(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, src string
		want      bool
	}{
		{"relay to a participant", "%% @participant.UAS bind=127.0.0.1:2\n%% @participant.R type=passthrough target=127.0.0.1:2\n", false},
		{"relay, attributes reordered", "%% @participant.UAS transport=udp bind=127.0.0.1:2\n%% @participant.R target=127.0.0.1:2 transport=udp type=passthrough\n", false},
		{"real DUT", "%% @participant.UAS bind=127.0.0.1:2\n%% @participant.DUT target=127.0.0.1:5060 type=passthrough\n", true},
		{"no passthrough", "%% @participant.UAS bind=127.0.0.1:2\n", false},
	} {
		if got := needsDUT([]byte(tc.src)); got != tc.want {
			t.Errorf("%s: needsDUT = %v, want %v", tc.name, got, tc.want)
		}
	}
}
