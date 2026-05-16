package report

import (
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
