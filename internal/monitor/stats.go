package monitor

import (
	"math"
	"sort"
	"time"
)

// ComputeStats summarizes a window of check results (oldest-first). Uptime is
// measured over all results; latency metrics are measured over successful
// checks only, since a failed check's latency reflects time-to-failure rather
// than service latency.
func ComputeStats(targetID string, results []CheckResult) Stats {
	s := Stats{TargetID: targetID, Samples: len(results)}
	if len(results) == 0 {
		return s
	}

	last := results[len(results)-1]
	s.LastUp = last.Up
	s.LastChecked = last.Timestamp

	ups := 0
	latencies := make([]time.Duration, 0, len(results))
	var sum time.Duration
	for _, r := range results {
		if r.Up {
			ups++
			latencies = append(latencies, r.Latency)
			sum += r.Latency
		}
	}
	s.UptimePercent = float64(ups) / float64(len(results)) * 100

	if len(latencies) == 0 {
		return s
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	s.LatencyMin = latencies[0]
	s.LatencyMax = latencies[len(latencies)-1]
	s.LatencyAvg = sum / time.Duration(len(latencies))
	s.LatencyP50 = percentile(latencies, 50)
	s.LatencyP95 = percentile(latencies, 95)
	s.LatencyP99 = percentile(latencies, 99)
	return s
}

// percentile returns the p-th percentile of a sorted slice using the
// nearest-rank method.
func percentile(sorted []time.Duration, p float64) time.Duration {
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}
