package report

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestRenderBenchmark(t *testing.T) {
	r := BenchmarkResult{
		Name:        "Load Test",
		Passed:      true,
		Duration:    5 * time.Minute,
		TotalCalls:  1500,
		Successful:  1485,
		Failed:      15,
		PassPercent: 99.0,
		Threshold:   95.0,
		CPSTarget:   5,
		CPSAchieved: 4.98,
		Concurrency: 10,
		PeakConc:    8,
		Latency: LatencyStats{
			P50: 120 * time.Millisecond,
			P95: 350 * time.Millisecond,
			P99: 800 * time.Millisecond,
			Max: 2 * time.Second,
		},
		Failures: map[FailCategory]int{
			FailCategorySIP:       10,
			FailCategoryTransport: 5,
		},
	}
	md := RenderBenchmark(r)
	assert.Contains(t, md, "# Load Test")
	assert.Contains(t, md, "PASS")
	assert.Contains(t, md, "99.0%")
	assert.Contains(t, md, "1500")
	assert.Contains(t, md, "P50")
	assert.Contains(t, md, "sip")
	assert.Contains(t, md, "transport")
}

func TestRenderBenchmark_NoFailures(t *testing.T) {
	r := BenchmarkResult{
		Name:       "Clean",
		Passed:     true,
		TotalCalls: 100,
		Successful: 100,
		Failures:   map[FailCategory]int{},
	}
	md := RenderBenchmark(r)
	assert.NotContains(t, md, "## Failures")
}

// TestRenderBenchmark_FailureDetails covers the detail column: the message
// behind a category count, the multi-message grouping, the overflow summary,
// and the fallback when a result carries no details at all.
func TestRenderBenchmark_FailureDetails(t *testing.T) {
	tests := []struct {
		name        string
		details     []FailDetail
		count       int
		wantContain []string
		wantAbsent  []string
	}{
		{
			name:        "single message renders inline with the category",
			count:       179,
			details:     []FailDetail{{Detail: "write err=use of closed network connection", Count: 179}},
			wantContain: []string{"| sip | 179 | 179 × write err=use of closed network connection |"},
		},
		{
			name:  "extra messages continue on blank-category rows",
			count: 5,
			details: []FailDetail{
				{Detail: "first", Count: 3},
				{Detail: "second", Count: 2},
			},
			wantContain: []string{"| sip | 5 | 3 × first |", "|  |  | 2 × second |"},
		},
		{
			name:  "tail beyond the render cap is summarized, not dropped silently",
			count: 4,
			details: []FailDetail{
				{Detail: "a", Count: 1}, {Detail: "b", Count: 1},
				{Detail: "c", Count: 1}, {Detail: "d", Count: 1},
			},
			wantContain: []string{"…and 1 more distinct"},
			wantAbsent:  []string{"× d"},
		},
		{
			name:        "no details falls back to a placeholder cell",
			count:       7,
			details:     nil,
			wantContain: []string{"| sip | 7 | — |"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := BenchmarkResult{
				Name:     "b",
				Failures: map[FailCategory]int{FailCategorySIP: tt.count},
			}
			if tt.details != nil {
				r.FailureDetails = map[FailCategory][]FailDetail{FailCategorySIP: tt.details}
			}
			md := RenderBenchmark(r)
			for _, want := range tt.wantContain {
				assert.Contains(t, md, want)
			}
			for _, absent := range tt.wantAbsent {
				assert.NotContains(t, md, absent)
			}
		})
	}
}

// TestEscapeCell guards the table against arbitrary error strings: an
// unescaped pipe splits the row and a newline ends it, so a single malformed
// detail would corrupt every row beneath it.
func TestEscapeCell(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "pipe is escaped", in: "a|b", want: "a\\|b"},
		{name: "newline becomes a space", in: "a\nb", want: "a b"},
		{name: "carriage return becomes a space", in: "a\r\nb", want: "a  b"},
		{name: "short string is untouched", in: "plain error", want: "plain error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, escapeCell(tt.in))
		})
	}

	t.Run("long string truncates on a rune boundary", func(t *testing.T) {
		// Multi-byte runes: a byte-wise cut would emit a replacement char.
		got := escapeCell(strings.Repeat("é", maxDetailLen+50))
		assert.Equal(t, maxDetailLen+1, len([]rune(got)), "want the cap plus the ellipsis")
		assert.True(t, strings.HasSuffix(got, "…"))
		assert.NotContains(t, got, "�", "truncation split a rune")
	})
}
