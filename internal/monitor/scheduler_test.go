package monitor

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeStore is a minimal Store for scheduler tests; it records results in an
// unbounded slice per target.
type fakeStore struct {
	mu      sync.Mutex
	targets map[string]Target
	results map[string][]CheckResult
}

func newFakeStore() *fakeStore {
	return &fakeStore{targets: map[string]Target{}, results: map[string][]CheckResult{}}
}

func (f *fakeStore) CreateTarget(t Target) (Target, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.targets[t.ID] = t
	f.results[t.ID] = nil
	return t, nil
}

func (f *fakeStore) GetTarget(id string) (Target, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.targets[id]
	if !ok {
		return Target{}, ErrNotFound
	}
	return t, nil
}

func (f *fakeStore) ListTargets() ([]Target, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Target, 0, len(f.targets))
	for _, t := range f.targets {
		out = append(out, t)
	}
	return out, nil
}

func (f *fakeStore) DeleteTarget(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.targets[id]; !ok {
		return ErrNotFound
	}
	delete(f.targets, id)
	delete(f.results, id)
	return nil
}

func (f *fakeStore) AddResult(r CheckResult) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.targets[r.TargetID]; !ok {
		return ErrNotFound
	}
	f.results[r.TargetID] = append(f.results[r.TargetID], r)
	return nil
}

func (f *fakeStore) Results(id string) ([]CheckResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.targets[id]; !ok {
		return nil, ErrNotFound
	}
	out := make([]CheckResult, len(f.results[id]))
	copy(out, f.results[id])
	return out, nil
}

func (f *fakeStore) count(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.results[id])
}

type fakeChecker struct {
	calls atomic.Int64
	gate  chan struct{} // when non-nil, Check blocks until it is closed
}

func (c *fakeChecker) Check(ctx context.Context, t Target) CheckResult {
	c.calls.Add(1)
	if c.gate != nil {
		select {
		case <-c.gate:
		case <-ctx.Done():
		}
	}
	return CheckResult{TargetID: t.ID, Timestamp: t.CreatedAt, Up: true, Latency: time.Millisecond}
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func eventually(t *testing.T, deadline time.Duration, cond func() bool) {
	t.Helper()
	stop := time.Now().Add(deadline)
	for time.Now().Before(stop) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", deadline)
}

func newTestService(store Store, chk checker, clk *fakeClock) *Service {
	return NewService(store, chk, Options{
		Workers:         2,
		Tick:            2 * time.Millisecond,
		DefaultInterval: 30 * time.Second,
		DefaultTimeout:  5 * time.Second,
		Now:             clk.now,
	})
}

func TestServiceDispatchesAndReschedules(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	store := newFakeStore()
	chk := &fakeChecker{}
	svc := newTestService(store, chk, clk)

	tgt, err := svc.CreateTarget(Target{Name: "x", Type: CheckHTTP, Address: "http://x.test"})
	if err != nil {
		t.Fatalf("CreateTarget: %v", err)
	}
	if tgt.ID == "" || tgt.IntervalSeconds != 30 || tgt.TimeoutSeconds != 5 {
		t.Fatalf("defaults not applied: %+v", tgt)
	}

	svc.Start(context.Background())
	defer svc.Stop()

	eventually(t, time.Second, func() bool { return store.count(tgt.ID) >= 1 })

	// Not yet due again until interval elapses on the fake clock.
	clk.advance(31 * time.Second)
	eventually(t, time.Second, func() bool { return store.count(tgt.ID) >= 2 })
}

func TestServiceInFlightDedup(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	store := newFakeStore()
	chk := &fakeChecker{gate: make(chan struct{})}
	svc := newTestService(store, chk, clk)

	if _, err := svc.CreateTarget(Target{Name: "x", Type: CheckTCP, Address: "x.test:80"}); err != nil {
		t.Fatal(err)
	}

	svc.Start(context.Background())
	defer svc.Stop()

	// First check starts and blocks on the gate.
	eventually(t, time.Second, func() bool { return chk.calls.Load() >= 1 })

	// Even after the interval elapses and many ticks pass, the in-flight target
	// must not be dispatched again.
	clk.advance(time.Minute)
	time.Sleep(40 * time.Millisecond)
	if got := chk.calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1 while check in flight", got)
	}

	close(chk.gate) // release the blocked check
}

func TestServiceStopIsClean(t *testing.T) {
	clk := &fakeClock{t: time.Now()}
	store := newFakeStore()
	chk := &fakeChecker{}
	svc := newTestService(store, chk, clk)

	if _, err := svc.CreateTarget(Target{Name: "x", Type: CheckHTTP, Address: "http://x.test"}); err != nil {
		t.Fatal(err)
	}
	svc.Start(context.Background())

	done := make(chan struct{})
	go func() { svc.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not return; goroutines leaked")
	}

	// No checks should run after Stop.
	settled := chk.calls.Load()
	time.Sleep(20 * time.Millisecond)
	if got := chk.calls.Load(); got != settled {
		t.Errorf("checks ran after Stop: %d -> %d", settled, got)
	}
}

func TestServiceCreateValidation(t *testing.T) {
	svc := NewService(newFakeStore(), &fakeChecker{}, Options{
		Workers: 1, Tick: time.Second, DefaultInterval: 30 * time.Second, DefaultTimeout: 5 * time.Second,
	})
	_, err := svc.CreateTarget(Target{Name: "", Type: CheckHTTP, Address: "http://x.test"})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
}

func TestServiceStatsAndNotFound(t *testing.T) {
	clk := &fakeClock{t: time.Now()}
	svc := newTestService(newFakeStore(), &fakeChecker{}, clk)

	if _, err := svc.Stats("ghost"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stats(ghost) err = %v, want ErrNotFound", err)
	}
	tgt, err := svc.CreateTarget(Target{Name: "x", Type: CheckHTTP, Address: "http://x.test"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := svc.Stats(tgt.ID)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if s.TargetID != tgt.ID || s.Samples != 0 {
		t.Errorf("stats = %+v, want empty for new target", s)
	}
}
