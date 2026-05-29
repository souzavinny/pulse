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
	m := New(10, 0)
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

func TestListTargetsInsertionOrder(t *testing.T) {
	m := New(10, 0)
	now := time.Now()
	insert := []string{"c", "a", "b"}
	for _, id := range insert {
		if _, err := m.CreateTarget(target(id, now)); err != nil {
			t.Fatal(err)
		}
	}

	list, err := m.ListTargets()
	if err != nil {
		t.Fatalf("ListTargets: %v", err)
	}
	if len(list) != len(insert) {
		t.Fatalf("len = %d, want %d", len(list), len(insert))
	}
	for i, id := range insert {
		if list[i].ID != id {
			t.Errorf("list[%d] = %q, want %q (insertion order)", i, list[i].ID, id)
		}
	}

	if err := m.DeleteTarget("a"); err != nil {
		t.Fatal(err)
	}
	list, _ = m.ListTargets()
	want := []string{"c", "b"}
	for i, id := range want {
		if list[i].ID != id {
			t.Errorf("after delete list[%d] = %q, want %q", i, list[i].ID, id)
		}
	}
}

func TestCreateTargetLimit(t *testing.T) {
	m := New(10, 2)
	now := time.Now()
	if _, err := m.CreateTarget(target("a", now)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateTarget(target("b", now)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateTarget(target("c", now)); !errors.Is(err, monitor.ErrLimitReached) {
		t.Errorf("3rd CreateTarget err = %v, want ErrLimitReached", err)
	}
	// Deleting frees a slot.
	if err := m.DeleteTarget("a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateTarget(target("c", now)); err != nil {
		t.Errorf("CreateTarget after delete: %v", err)
	}
}

func TestNewPanicsOnZeroHistory(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("New(0, ...) did not panic")
		}
	}()
	New(0, 10)
}

func TestResultsRingEviction(t *testing.T) {
	const size = 5
	m := New(size, 0)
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
	m := New(5, 0)
	if err := m.AddResult(monitor.CheckResult{TargetID: "ghost"}); !errors.Is(err, monitor.ErrNotFound) {
		t.Errorf("AddResult: err = %v, want ErrNotFound", err)
	}
	if _, err := m.Results("ghost"); !errors.Is(err, monitor.ErrNotFound) {
		t.Errorf("Results: err = %v, want ErrNotFound", err)
	}
}

// BenchmarkConcurrentAddResult exercises the per-ring locking (S8): writes to
// different targets proceed without serializing on a single store-wide lock.
func BenchmarkConcurrentAddResult(b *testing.B) {
	const targets = 16
	m := New(128, 0)
	now := time.Now()
	ids := make([]string, targets)
	for i := range ids {
		ids[i] = fmt.Sprintf("t%d", i)
		if _, err := m.CreateTarget(target(ids[i], now)); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			_ = m.AddResult(monitor.CheckResult{TargetID: ids[i%targets], Up: true})
			i++
		}
	})
}

func TestConcurrentAccess(t *testing.T) {
	m := New(50, 0)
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
