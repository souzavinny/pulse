package store

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/souzavinny/pulse/internal/monitor"
)

var _ monitor.Store = (*Memory)(nil)

func target(id string, created time.Time) monitor.Target {
	return monitor.Target{
		ID:              id,
		Name:            id,
		Type:            monitor.CheckHTTP,
		Address:         "https://example.com",
		IntervalSeconds: 30,
		TimeoutSeconds:  5,
		CreatedAt:       created,
	}
}

func TestCreateGetDelete(t *testing.T) {
	m := New(10)
	now := time.Now()
	if _, err := m.CreateTarget(target("a", now)); err != nil {
		t.Fatalf("CreateTarget: %v", err)
	}

	got, err := m.GetTarget("a")
	if err != nil {
		t.Fatalf("GetTarget: %v", err)
	}
	if got.ID != "a" {
		t.Errorf("GetTarget id = %q, want a", got.ID)
	}

	if _, err := m.CreateTarget(target("a", now)); err == nil {
		t.Errorf("CreateTarget duplicate: expected error, got nil")
	}

	if err := m.DeleteTarget("a"); err != nil {
		t.Fatalf("DeleteTarget: %v", err)
	}
	if _, err := m.GetTarget("a"); !errors.Is(err, monitor.ErrNotFound) {
		t.Errorf("GetTarget after delete: err = %v, want ErrNotFound", err)
	}
	if err := m.DeleteTarget("a"); !errors.Is(err, monitor.ErrNotFound) {
		t.Errorf("DeleteTarget missing: err = %v, want ErrNotFound", err)
	}
}

func TestListTargetsOrderedByCreatedAt(t *testing.T) {
	m := New(10)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := m.CreateTarget(target("c", t0.Add(2*time.Hour))); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateTarget(target("a", t0)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateTarget(target("b", t0.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}

	list, err := m.ListTargets()
	if err != nil {
		t.Fatalf("ListTargets: %v", err)
	}
	want := []string{"a", "b", "c"}
	if len(list) != len(want) {
		t.Fatalf("len = %d, want %d", len(list), len(want))
	}
	for i, id := range want {
		if list[i].ID != id {
			t.Errorf("list[%d] = %q, want %q", i, list[i].ID, id)
		}
	}
}

func TestResultsRingEviction(t *testing.T) {
	const size = 5
	m := New(size)
	now := time.Now()
	if _, err := m.CreateTarget(target("a", now)); err != nil {
		t.Fatal(err)
	}

	const total = size + 3
	for i := 0; i < total; i++ {
		err := m.AddResult(monitor.CheckResult{
			TargetID:   "a",
			Timestamp:  now.Add(time.Duration(i) * time.Second),
			Up:         true,
			StatusCode: 200 + i,
		})
		if err != nil {
			t.Fatalf("AddResult: %v", err)
		}
	}

	results, err := m.Results("a")
	if err != nil {
		t.Fatalf("Results: %v", err)
	}
	if len(results) != size {
		t.Fatalf("len = %d, want %d", len(results), size)
	}
	// Oldest (total-size) entries evicted; remaining are chronological.
	for i, r := range results {
		wantStatus := 200 + (total - size) + i
		if r.StatusCode != wantStatus {
			t.Errorf("results[%d].StatusCode = %d, want %d", i, r.StatusCode, wantStatus)
		}
	}
}

func TestResultsUnknownTarget(t *testing.T) {
	m := New(5)
	if err := m.AddResult(monitor.CheckResult{TargetID: "ghost"}); !errors.Is(err, monitor.ErrNotFound) {
		t.Errorf("AddResult: err = %v, want ErrNotFound", err)
	}
	if _, err := m.Results("ghost"); !errors.Is(err, monitor.ErrNotFound) {
		t.Errorf("Results: err = %v, want ErrNotFound", err)
	}
}

func TestConcurrentAccess(t *testing.T) {
	m := New(50)
	const targets = 8
	now := time.Now()
	for i := 0; i < targets; i++ {
		if _, err := m.CreateTarget(target(fmt.Sprintf("t%d", i), now)); err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	for i := 0; i < targets; i++ {
		id := fmt.Sprintf("t%d", i)
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_ = m.AddResult(monitor.CheckResult{TargetID: id, Up: true})
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_, _ = m.Results(id)
				_, _ = m.ListTargets()
			}
		}()
	}
	wg.Wait()
}
