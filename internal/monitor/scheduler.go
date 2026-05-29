package monitor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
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
	// Now is the clock used for CreatedAt and scheduling; nil defaults to
	// time.Now. Intended for tests — production callers should leave it nil.
	Now func() time.Time
	// Logger receives scheduler/store errors; nil discards them.
	Logger *slog.Logger
}

// Service owns target management and the concurrent checking loop: a single
// scheduler decides which targets are due and dispatches them to a fixed pool of
// workers, which run the checks and record results. It is the logic layer the
// HTTP handlers delegate to.
type Service struct {
	store           Store
	checker         checker
	workers         int
	tick            time.Duration
	defaultInterval time.Duration
	defaultTimeout  time.Duration
	now             func() time.Time
	logger          *slog.Logger

	jobs chan Target

	mu       sync.Mutex
	nextDue  map[string]time.Time
	inflight map[string]bool
	cancel   context.CancelFunc
	running  bool

	wg sync.WaitGroup
}

// NewService builds a Service. Start must be called to begin checking.
func NewService(store Store, chk checker, opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{
		store:           store,
		checker:         chk,
		workers:         opts.Workers,
		tick:            opts.Tick,
		defaultInterval: opts.DefaultInterval,
		defaultTimeout:  opts.DefaultTimeout,
		now:             now,
		logger:          logger,
		jobs:            make(chan Target, opts.Workers),
		nextDue:         make(map[string]time.Time),
		inflight:        make(map[string]bool),
	}
}

// CreateTarget validates input (filling interval/timeout defaults), assigns an
// ID and creation time, and persists it. A new target is due immediately.
func (s *Service) CreateTarget(in Target) (Target, error) {
	if in.IntervalSeconds == 0 {
		in.IntervalSeconds = int(s.defaultInterval / time.Second)
	}
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = int(s.defaultTimeout / time.Second)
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

// Start launches the scheduler and worker pool. It returns immediately and is a
// no-op if already running. The goroutines run until the context is canceled or
// Stop is called.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	ctx, s.cancel = context.WithCancel(ctx)
	s.running = true
	// Add under the lock: Stop reads cancel under the same lock, so this Add
	// happens-before any Wait it performs (sync.WaitGroup requires Add to
	// precede Wait when the counter starts at zero).
	s.wg.Add(1 + s.workers)
	s.mu.Unlock()

	go s.scheduleLoop(ctx)
	for i := 0; i < s.workers; i++ {
		go s.worker(ctx)
	}
}

// Stop signals the scheduler and workers to exit and blocks until they have. It
// is safe to call before Start and more than once.
func (s *Service) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	s.wg.Wait()
}

func (s *Service) scheduleLoop(ctx context.Context) {
	defer s.wg.Done()
	defer close(s.jobs)
	ticker := time.NewTicker(s.tick)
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
		s.logger.Error("scheduler: list targets failed", "err", err)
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

// worker processes jobs until the channel is closed and drained. During
// shutdown (context canceled) it releases queued targets without starting new
// checks, so the in-flight set never strands a deleted-but-queued target.
func (s *Service) worker(ctx context.Context) {
	defer s.wg.Done()
	for t := range s.jobs {
		if ctx.Err() != nil {
			s.mu.Lock()
			delete(s.inflight, t.ID)
			s.mu.Unlock()
			continue
		}
		s.runCheck(ctx, t)
	}
}

func (s *Service) runCheck(ctx context.Context, t Target) {
	res := s.checker.Check(ctx, t)
	err := s.store.AddResult(res)

	s.mu.Lock()
	delete(s.inflight, t.ID)
	// Reschedule only when the result was stored. If the target was deleted
	// mid-flight, AddResult returns ErrNotFound: it no longer appears in
	// ListTargets, so it is never redispatched and skipping nextDue is correct.
	switch {
	case err == nil:
		s.nextDue[t.ID] = s.now().Add(t.Interval())
	case !errors.Is(err, ErrNotFound):
		s.logger.Error("scheduler: store result failed", "target", t.ID, "err", err)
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
