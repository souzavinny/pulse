package monitor

import (
	"context"
	"io"
	"net"
	"net/http"
	"time"
)

// Checker probes targets over HTTP(S) or TCP. It is safe for concurrent use; a
// single Checker is shared across all workers so the HTTP transport can pool
// connections.
type Checker struct {
	client *http.Client
	dialer *net.Dialer
}

// NewChecker returns a Checker. Per-check deadlines come from the context, so
// the HTTP client carries no client-level timeout.
func NewChecker() *Checker {
	return &Checker{
		client: &http.Client{},
		dialer: &net.Dialer{},
	}
}

// Check probes the target and returns the result. It never returns an error;
// failures are recorded in the result's Up/Error fields.
func (c *Checker) Check(ctx context.Context, t Target) CheckResult {
	if t.Type == CheckTCP {
		return c.checkTCP(ctx, t)
	}
	return c.checkHTTP(ctx, t)
}

func (c *Checker) checkHTTP(ctx context.Context, t Target) CheckResult {
	ctx, cancel := context.WithTimeout(ctx, t.Timeout())
	defer cancel()

	start := time.Now()
	res := CheckResult{TargetID: t.ID, Timestamp: start}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.Address, nil)
	if err != nil {
		res.Error = err.Error()
		res.Latency = time.Since(start)
		return res
	}

	resp, err := c.client.Do(req)
	res.Latency = time.Since(start)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))

	res.StatusCode = resp.StatusCode
	res.Up = statusUp(resp.StatusCode, t.ExpectedStatus)
	return res
}

func (c *Checker) checkTCP(ctx context.Context, t Target) CheckResult {
	ctx, cancel := context.WithTimeout(ctx, t.Timeout())
	defer cancel()

	start := time.Now()
	res := CheckResult{TargetID: t.ID, Timestamp: start}

	conn, err := c.dialer.DialContext(ctx, "tcp", t.Address)
	res.Latency = time.Since(start)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	_ = conn.Close()
	res.Up = true
	return res
}

// statusUp reports whether an HTTP status counts as up. When expected is 0, any
// 2xx is considered up; otherwise the status must match exactly.
func statusUp(got, expected int) bool {
	if expected != 0 {
		return got == expected
	}
	return got >= 200 && got < 300
}
