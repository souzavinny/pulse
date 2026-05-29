package monitor

import (
	"testing"
	"time"
)

func TestComputeStatsEmpty(t *testing.T) {
	s := ComputeStats("t", nil)
	if s.Samples != 0 || s.UptimePercent != 0 || s.LastUp || !s.LastChecked.IsZero() {
		t.Errorf("empty stats = %+v, want zero value", s)
	}
	if s.LatencyP50 != 0 || s.LatencyMax != 0 {
		t.Errorf("empty latency = %+v, want zero", s)
	}
}

func TestComputeStatsMixed(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	mk := func(up bool, latMs, tsSec int) CheckResult {
		return CheckResult{TargetID: "t", Up: up, Latency: ms(latMs), Timestamp: base.Add(time.Duration(tsSec) * time.Second)}
	}

	// 4 up (10/20/30/40ms) + 1 down (with a nonzero latency that must be
	// excluded from latency stats). Last sample is up.
	results := []CheckResult{
		mk(true, 10, 1),
		mk(true, 20, 2),
		mk(false, 999, 3),
		mk(true, 30, 4),
		mk(true, 40, 5),
	}

	s := ComputeStats("t", results)
	if s.Samples != 5 {
		t.Errorf("Samples = %d, want 5", s.Samples)
	}
	if s.UptimePercent != 80 {
		t.Errorf("UptimePercent = %v, want 80", s.UptimePercent)
	}
	if !s.LastUp {
		t.Errorf("LastUp = false, want true")
	}
	if !s.LastChecked.Equal(base.Add(5 * time.Second)) {
		t.Errorf("LastChecked = %v, want %v", s.LastChecked, base.Add(5*time.Second))
	}
	if s.LatencyMin != ms(10) {
		t.Errorf("LatencyMin = %s, want 10ms", s.LatencyMin)
	}
	if s.LatencyMax != ms(40) {
		t.Errorf("LatencyMax = %s, want 40ms (999ms down sample must be excluded)", s.LatencyMax)
	}
	if s.LatencyAvg != ms(25) {
		t.Errorf("LatencyAvg = %s, want 25ms", s.LatencyAvg)
	}
	if s.LatencyP50 != ms(20) {
		t.Errorf("LatencyP50 = %s, want 20ms", s.LatencyP50)
	}
	if s.LatencyP95 != ms(40) {
		t.Errorf("LatencyP95 = %s, want 40ms", s.LatencyP95)
	}
	if s.LatencyP99 != ms(40) {
		t.Errorf("LatencyP99 = %s, want 40ms", s.LatencyP99)
	}
}

func TestComputeStatsSingleSample(t *testing.T) {
	results := []CheckResult{{TargetID: "t", Up: true, Latency: 7 * time.Millisecond, Timestamp: time.Now()}}
	s := ComputeStats("t", results)
	if s.UptimePercent != 100 {
		t.Errorf("UptimePercent = %v, want 100", s.UptimePercent)
	}
	want := 7 * time.Millisecond
	for name, got := range map[string]time.Duration{
		"min": s.LatencyMin, "avg": s.LatencyAvg, "p50": s.LatencyP50,
		"p95": s.LatencyP95, "p99": s.LatencyP99, "max": s.LatencyMax,
	} {
		if got != want {
			t.Errorf("Latency%s = %s, want %s (single sample collapses)", name, got, want)
		}
	}
}

func TestComputeStatsAllDown(t *testing.T) {
	results := []CheckResult{
		{TargetID: "t", Up: false, Timestamp: time.Now()},
		{TargetID: "t", Up: false, Timestamp: time.Now()},
	}
	s := ComputeStats("t", results)
	if s.UptimePercent != 0 {
		t.Errorf("UptimePercent = %v, want 0", s.UptimePercent)
	}
	if s.LastUp {
		t.Errorf("LastUp = true, want false")
	}
	if s.LatencyP50 != 0 || s.LatencyMax != 0 || s.LatencyAvg != 0 {
		t.Errorf("latency stats should be zero when no successful checks: %+v", s)
	}
}
