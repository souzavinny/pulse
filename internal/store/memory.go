package store

import (
	"errors"
	"sync"

	"github.com/souzavinny/pulse/internal/monitor"
)

// ring is a fixed-size circular buffer of check results. The oldest result is
// overwritten once the buffer is full. It carries its own mutex so writes to
// different targets' rings do not contend on a single store-wide lock.
type ring struct {
	mu   sync.Mutex
	buf  []monitor.CheckResult
	size int
	next int
	full bool
}

func newRing(size int) *ring {
	return &ring{buf: make([]monitor.CheckResult, size), size: size}
}

func (r *ring) add(v monitor.CheckResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf[r.next] = v
	r.next = (r.next + 1) % r.size
	if r.next == 0 {
		r.full = true
	}
}

// snapshot returns the buffered results oldest-first.
func (r *ring) snapshot() []monitor.CheckResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.full {
		out := make([]monitor.CheckResult, r.next)
		copy(out, r.buf[:r.next])
		return out
	}
	out := make([]monitor.CheckResult, 0, r.size)
	out = append(out, r.buf[r.next:]...)
	out = append(out, r.buf[:r.next]...)
	return out
}

// Memory is an in-memory monitor.Store backed by a map of targets and a
// per-target ring buffer of check results. It is safe for concurrent use.
type Memory struct {
	mu          sync.RWMutex
	targets     map[string]monitor.Target
	order       []string
	results     map[string]*ring
	historySize int
	maxTargets  int
}

// New returns an empty in-memory store. historySize is the number of recent
// check results retained per target and must be > 0. maxTargets caps the number
// of stored targets; a value <= 0 means unbounded.
func New(historySize, maxTargets int) *Memory {
	if historySize <= 0 {
		panic("store: historySize must be > 0")
	}
	return &Memory{
		targets:     make(map[string]monitor.Target),
		results:     make(map[string]*ring),
		historySize: historySize,
		maxTargets:  maxTargets,
	}
}

func (m *Memory) CreateTarget(t monitor.Target) (monitor.Target, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.targets[t.ID]; ok {
		return monitor.Target{}, errors.New("target id already exists")
	}
	if m.maxTargets > 0 && len(m.targets) >= m.maxTargets {
		return monitor.Target{}, monitor.ErrLimitReached
	}
	m.targets[t.ID] = t
	m.order = append(m.order, t.ID)
	m.results[t.ID] = newRing(m.historySize)
	return t, nil
}

func (m *Memory) GetTarget(id string) (monitor.Target, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.targets[id]
	if !ok {
		return monitor.Target{}, monitor.ErrNotFound
	}
	return t, nil
}

// ListTargets returns targets in insertion order. Display ordering (e.g. by
// creation time) is a presentation concern left to the caller, keeping this off
// the scheduler's hot path cheap.
func (m *Memory) ListTargets() ([]monitor.Target, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]monitor.Target, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.targets[id])
	}
	return out, nil
}

func (m *Memory) DeleteTarget(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.targets[id]; !ok {
		return monitor.ErrNotFound
	}
	delete(m.targets, id)
	delete(m.results, id)
	for i, oid := range m.order {
		if oid == id {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
	return nil
}

func (m *Memory) AddResult(r monitor.CheckResult) error {
	m.mu.RLock()
	rb, ok := m.results[r.TargetID]
	m.mu.RUnlock()
	if !ok {
		return monitor.ErrNotFound
	}
	rb.add(r)
	return nil
}

func (m *Memory) Results(targetID string) ([]monitor.CheckResult, error) {
	m.mu.RLock()
	rb, ok := m.results[targetID]
	m.mu.RUnlock()
	if !ok {
		return nil, monitor.ErrNotFound
	}
	return rb.snapshot(), nil
}
