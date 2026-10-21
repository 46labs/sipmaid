package sdptest

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var update = flag.Bool("sdptest.update", false, "rewrite the SDP characterization tables under testdata/sdp")

// Prefixes select the bodies a copy is meant to handle, by name prefix.
var (
	// Rtpmap suits the codec and payload type readers.
	Rtpmap = []string{"audio-", "codecs-", "multi-", "tests-"}
	// Direction suits the direction readers and setters.
	Direction = []string{"audio-", "direction-", "multi-", "tests-"}
	// Crypto suits the a=crypto readers and rewriters.
	Crypto = []string{"crypto-", "tests-srtp", "audio-crlf", "audio-lf", "multi-"}
	// Origin suits the o= readers and rewriters.
	Origin = []string{"origin-", "audio-", "multi-", "tests-"}
	// LineEndings are the bodies that differ from diago's own in line endings
	// or blank lines, for the rewriters that rebuild a body.
	LineEndings = []string{"audio-lf", "audio-blank-lines", "audio-no-final-eol", "audio-mixed-eol", "tests-update-offer", "origin-extra-spaces"}
)

// Pin runs got on every body whose name starts with one of prefixes and
// compares the result with testdata/sdp/<file>.txt, which holds one
// "name<TAB>quoted result" line per body. A body the file does not list fails,
// so a new body has to be pinned on purpose. With -sdptest.update the file is
// rewritten from what got returns.
func Pin(t *testing.T, file string, prefixes []string, got func(body []byte) string) {
	t.Helper()
	path := filepath.Join("testdata", "sdp", file+".txt")
	var names []string
	for _, n := range Names() {
		for _, p := range prefixes {
			if strings.HasPrefix(n, p) {
				names = append(names, n)
				break
			}
		}
	}
	results := make(map[string]string, len(names))
	for _, n := range names {
		results[n] = got(Get(n))
	}

	if *update {
		var b strings.Builder
		for _, n := range names {
			fmt.Fprintf(&b, "%s\t%s\n", n, strconv.Quote(results[n]))
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	want := readPinned(t, path)
	for _, n := range names {
		t.Run(n, func(t *testing.T) {
			w, ok := want[n]
			if !ok {
				t.Fatalf("%s lists no result for body %s (run with -sdptest.update)", path, n)
			}
			if results[n] != w {
				t.Errorf("body %s:\n got  %s\n want %s", n, strconv.Quote(results[n]), strconv.Quote(w))
			}
		})
	}
	for n := range want {
		if _, ok := results[n]; !ok {
			t.Errorf("%s lists body %s, which these prefixes do not select", path, n)
		}
	}
}

func readPinned(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("%v (run with -sdptest.update to create it)", err)
	}
	defer func() { _ = f.Close() }()
	want := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		name, quoted, ok := strings.Cut(sc.Text(), "\t")
		if !ok {
			t.Fatalf("%s: malformed line %q", path, sc.Text())
		}
		v, err := strconv.Unquote(quoted)
		if err != nil {
			t.Fatalf("%s: %s: %v", path, name, err)
		}
		want[name] = v
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return want
}
