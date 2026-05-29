package store

import (
	"errors"
	"sort"
	"sync"

	"github.com/souzavinny/pulse/internal/monitor"
)

// ring is a fixed-size circular buffer of check results. The oldest result is
// overwritten once the buffer is full.
type ring struct {
	buf  []monitor.CheckResult
	size int
	next int
	full bool
}

func newRing(size int) *ring {
	return &ring{buf: make([]monitor.CheckResult, size), size: size}
}

func (r *ring) add(v monitor.CheckResult) {
	r.buf[r.next] = v
	r.next = (r.next + 1) % r.size
	if r.next == 0 {
		r.full = true
	}
}

// snapshot returns the buffered results oldest-first.
func (r *ring) snapshot() []monitor.CheckResult {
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
	results     map[string]*ring
	historySize int
}

// New returns an empty in-memory store. historySize is the number of recent
// check results retained per target.
func New(historySize int) *Memory {
	return &Memory{
		targets:     make(map[string]monitor.Target),
		results:     make(map[string]*ring),
		historySize: historySize,
	}
}

func (m *Memory) CreateTarget(t monitor.Target) (monitor.Target, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.targets[t.ID]; ok {
		return monitor.Target{}, errors.New("target id already exists")
	}
	m.targets[t.ID] = t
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

func (m *Memory) ListTargets() ([]monitor.Target, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]monitor.Target, 0, len(m.targets))
	for _, t := range m.targets {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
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
	return nil
}

func (m *Memory) AddResult(r monitor.CheckResult) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rb, ok := m.results[r.TargetID]
	if !ok {
		return monitor.ErrNotFound
	}
	rb.add(r)
	return nil
}

func (m *Memory) Results(targetID string) ([]monitor.CheckResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rb, ok := m.results[targetID]
	if !ok {
		return nil, monitor.ErrNotFound
	}
	return rb.snapshot(), nil
}
