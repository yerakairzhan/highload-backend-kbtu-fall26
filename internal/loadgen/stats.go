// Package loadgen is the load test. Load is open-loop:
// requests start on a fixed schedule whether or not earlier ones have
// finished, so a slow server cannot slow the load down and hide its own
// latency (coordinated omission).
package loadgen

import (
	"math"
	"slices"
	"time"
)

// Latency summarizes successful-call latencies in milliseconds.
type Latency struct {
	P50, P95, P99, Max float64
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p/100*float64(len(sorted)))) - 1
	return sorted[max(0, min(idx, len(sorted)-1))]
}

func summarize(samples []time.Duration) Latency {
	if len(samples) == 0 {
		return Latency{}
	}
	ms := make([]float64, len(samples))
	for i, d := range samples {
		ms[i] = math.Round(float64(d)/float64(time.Millisecond)*100) / 100
	}
	slices.Sort(ms)
	return Latency{P50: percentile(ms, 50), P95: percentile(ms, 95), P99: percentile(ms, 99), Max: ms[len(ms)-1]}
}
