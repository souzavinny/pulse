package monitor

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

// ErrNotFound is returned by a Store when a target does not exist.
var ErrNotFound = errors.New("target not found")

// ErrInvalid wraps a target validation failure. Callers use errors.Is to map it
// to a client (4xx) error.
var ErrInvalid = errors.New("invalid target")

// ErrLimitReached is returned by a Store when the configured target cap is hit.
var ErrLimitReached = errors.New("target limit reached")

// Per-target scheduling bounds. The interval floor stops targets from hammering
// endpoints every tick; the timeout ceiling stops a single check from pinning a
// worker for an unbounded time.
const (
	MinIntervalSeconds = 5
	MaxTimeoutSeconds  = 300
)

// CheckType identifies the protocol used to probe a target.
type CheckType string

const (
	CheckHTTP CheckType = "http"
	CheckTCP  CheckType = "tcp"
)

// Target is a monitored endpoint. Address is an http(s) URL for CheckHTTP and a
// host:port pair for CheckTCP.
type Target struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Type            CheckType `json:"type"`
	Address         string    `json:"address"`
	IntervalSeconds int       `json:"interval_seconds"`
	TimeoutSeconds  int       `json:"timeout_seconds"`
	ExpectedStatus  int       `json:"expected_status,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

func (t Target) Interval() time.Duration { return time.Duration(t.IntervalSeconds) * time.Second }

func (t Target) Timeout() time.Duration { return time.Duration(t.TimeoutSeconds) * time.Second }

// Validate reports whether the target is well-formed. It is the single source of
// truth for boundary validation used by the API layer.
func (t Target) Validate() error {
	if strings.TrimSpace(t.Name) == "" {
		return errors.New("name is required")
	}
	switch t.Type {
	case CheckHTTP:
		u, err := url.Parse(t.Address)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("http target requires a valid http(s) URL in address")
		}
		if u.User != nil {
			return errors.New("http target address must not contain credentials")
		}
	case CheckTCP:
		host, port, err := net.SplitHostPort(t.Address)
		if err != nil || host == "" || port == "" {
			return errors.New("tcp target requires address in host:port form")
		}
	default:
		return fmt.Errorf("type must be %q or %q", CheckHTTP, CheckTCP)
	}
	if t.IntervalSeconds < MinIntervalSeconds {
		return fmt.Errorf("interval_seconds must be >= %d", MinIntervalSeconds)
	}
	if t.TimeoutSeconds <= 0 || t.TimeoutSeconds > MaxTimeoutSeconds {
		return fmt.Errorf("timeout_seconds must be in 1..%d", MaxTimeoutSeconds)
	}
	if t.ExpectedStatus != 0 && (t.ExpectedStatus < 100 || t.ExpectedStatus > 599) {
		return errors.New("expected_status must be a valid HTTP status code")
	}
	return nil
}

// CheckResult is the outcome of a single probe of a target.
type CheckResult struct {
	TargetID   string        `json:"target_id"`
	Timestamp  time.Time     `json:"timestamp"`
	Up         bool          `json:"up"`
	Latency    time.Duration `json:"latency"`
	StatusCode int           `json:"status_code,omitempty"`
	Error      string        `json:"error,omitempty"`
}

// Stats summarizes the recent check history for a target. It is computed on
// demand from a window of CheckResults and never persisted.
type Stats struct {
	TargetID      string        `json:"target_id"`
	Samples       int           `json:"samples"`
	UptimePercent float64       `json:"uptime_percent"`
	LastUp        bool          `json:"last_up"`
	LastChecked   time.Time     `json:"last_checked"`
	LatencyMin    time.Duration `json:"latency_min"`
	LatencyAvg    time.Duration `json:"latency_avg"`
	LatencyP50    time.Duration `json:"latency_p50"`
	LatencyP95    time.Duration `json:"latency_p95"`
	LatencyP99    time.Duration `json:"latency_p99"`
	LatencyMax    time.Duration `json:"latency_max"`
}

// Store persists targets and their bounded check history. The in-memory
// implementation lives in internal/store; the interface is defined here, in the
// package that consumes it, so a Postgres backend can drop in without changes to
// the monitor or API layers.
type Store interface {
	CreateTarget(t Target) (Target, error)
	GetTarget(id string) (Target, error)
	ListTargets() ([]Target, error)
	DeleteTarget(id string) error
	AddResult(r CheckResult) error
	Results(targetID string) ([]CheckResult, error)
}
