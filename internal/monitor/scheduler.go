package monitor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

// checker is the probe dependency the scheduler consumes. *Checker satisfies it;
// tests inject a fake.
type checker interface {
	Check(ctx context.Context, t Target) CheckResult
}

var _ checker = (*Checker)(nil)

// Options configures a Service.
type Options struct {
	Workers         int
	Tick            time.Duration
	DefaultInterval time.Duration
	DefaultTimeout  time.Duration
	// Now is the clock used for CreatedAt and scheduling. Defaults to time.Now;
	// tests inject a fake for deterministic timing.
	Now func() time.Time
}

// Service owns target management and the concurrent checking loop: a single
// scheduler decides which targets are due and dispatches them to a fixed pool of
// workers, which run the checks and record results. It is the logic layer the
// HTTP handlers delegate to.
type Service struct {
	store   Store
	checker checker
	opts    Options
	now     func() time.Time

	jobs chan Target

	mu       sync.Mutex
	nextDue  map[string]time.Time
	inflight map[string]bool

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewService builds a Service. Start must be called to begin checking.
func NewService(store Store, chk checker, opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		store:    store,
		checker:  chk,
		opts:     opts,
		now:      now,
		jobs:     make(chan Target, opts.Workers),
		nextDue:  make(map[string]time.Time),
		inflight: make(map[string]bool),
	}
}

// CreateTarget validates input (filling interval/timeout defaults), assigns an
// ID and creation time, and persists it. A new target is due immediately.
func (s *Service) CreateTarget(in Target) (Target, error) {
	if in.IntervalSeconds == 0 {
		in.IntervalSeconds = int(s.opts.DefaultInterval / time.Second)
	}
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = int(s.opts.DefaultTimeout / time.Second)
	}
	if err := in.Validate(); err != nil {
		return Target{}, fmt.Errorf("%w: %s", ErrInvalid, err)
	}
	id, err := newID()
	if err != nil {
		return Target{}, err
	}
	in.ID = id
	in.CreatedAt = s.now()
	return s.store.CreateTarget(in)
}

func (s *Service) GetTarget(id string) (Target, error) { return s.store.GetTarget(id) }

func (s *Service) ListTargets() ([]Target, error) { return s.store.ListTargets() }

// DeleteTarget removes the target and clears its scheduling state.
func (s *Service) DeleteTarget(id string) error {
	if err := s.store.DeleteTarget(id); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.nextDue, id)
	delete(s.inflight, id)
	s.mu.Unlock()
	return nil
}

// Results returns the retained check history (oldest-first) for a target.
func (s *Service) Results(id string) ([]CheckResult, error) { return s.store.Results(id) }

// Stats returns computed uptime and latency statistics for a target.
func (s *Service) Stats(id string) (Stats, error) {
	results, err := s.store.Results(id)
	if err != nil {
		return Stats{}, err
	}
	return ComputeStats(id, results), nil
}

// Start launches the scheduler and worker pool. It returns immediately; the
// goroutines run until the context is canceled or Stop is called.
func (s *Service) Start(ctx context.Context) {
	ctx, s.cancel = context.WithCancel(ctx)
	s.wg.Add(1)
	go s.scheduleLoop(ctx)
	for i := 0; i < s.opts.Workers; i++ {
		s.wg.Add(1)
		go s.worker(ctx)
	}
}

// Stop signals the scheduler and workers to exit and blocks until they have.
func (s *Service) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}

func (s *Service) scheduleLoop(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(s.opts.Tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.dispatchDue(ctx)
		}
	}
}

// dispatchDue marks every due, not-in-flight target and sends it to the workers.
// Marking happens under the lock; the channel sends happen outside it so a full
// pipe applies backpressure without blocking the lock.
func (s *Service) dispatchDue(ctx context.Context) {
	targets, err := s.store.ListTargets()
	if err != nil {
		return
	}
	now := s.now()

	s.mu.Lock()
	var due []Target
	for _, t := range targets {
		if s.inflight[t.ID] {
			continue
		}
		if nd, ok := s.nextDue[t.ID]; !ok || !nd.After(now) {
			s.inflight[t.ID] = true
			due = append(due, t)
		}
	}
	s.mu.Unlock()

	for _, t := range due {
		select {
		case <-ctx.Done():
			return
		case s.jobs <- t:
		}
	}
}

func (s *Service) worker(ctx context.Context) {
	defer s.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-s.jobs:
			s.runCheck(ctx, t)
		}
	}
}

func (s *Service) runCheck(ctx context.Context, t Target) {
	res := s.checker.Check(ctx, t)
	err := s.store.AddResult(res)

	s.mu.Lock()
	delete(s.inflight, t.ID)
	if err == nil {
		s.nextDue[t.ID] = s.now().Add(t.Interval())
	}
	s.mu.Unlock()
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}
