package runner

import "testing"

func TestSelfRSSMB(t *testing.T) {
	t.Parallel()

	// The running test process has resident memory, so on Linux this reads
	// > 0; on platforms without /proc it returns 0, which is a valid "unknown".
	rss := selfRSSMB()
	if rss < 0 {
		t.Fatalf("selfRSSMB returned negative: %d", rss)
	}
	if rss == 0 {
		t.Skip("selfRSSMB is 0 (non-Linux or /proc/self/statm unavailable)")
	}
}
