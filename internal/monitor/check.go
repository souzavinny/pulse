package monitor

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"syscall"
	"time"
)

// bodyDrainLimit caps how much of an HTTP response body is read and discarded.
// The body content is unused; draining a small amount lets the transport reuse
// the connection without reading large payloads.
const bodyDrainLimit = 32 << 10

// errBlockedAddress marks a connection rejected by the SSRF guard. It travels up
// the net/http error chain so classifyError can recognize it via errors.Is.
var errBlockedAddress = errors.New("address not allowed")

// Checker probes targets over HTTP(S) or TCP. It is safe for concurrent use; a
// single Checker is shared across all workers so the HTTP transport can pool
// connections. Unless allowInternal is set, connections to loopback, private,
// and link-local addresses are refused to prevent SSRF.
type Checker struct {
	client *http.Client
	dialer *net.Dialer
}

// NewChecker returns a Checker. allowInternal permits probing internal network
// ranges; maxIdleConnsPerHost tunes connection reuse (use the worker count).
func NewChecker(allowInternal bool, maxIdleConnsPerHost int) *Checker {
	dialer := &net.Dialer{Control: guardControl(allowInternal)}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = dialer.DialContext
	if maxIdleConnsPerHost > 0 {
		transport.MaxIdleConnsPerHost = maxIdleConnsPerHost
	}

	return &Checker{
		client: &http.Client{Transport: transport},
		dialer: dialer,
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
		res.Error = classifyError(err)
		res.Latency = time.Since(start)
		return res
	}

	resp, err := c.client.Do(req)
	res.Latency = time.Since(start)
	if err != nil {
		res.Error = classifyError(err)
		return res
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, bodyDrainLimit))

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
		res.Error = classifyError(err)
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

// guardControl returns a net.Dialer Control hook that refuses connections to
// internal address ranges. Returning nil (when allowInternal is set) disables
// the guard. The hook runs after DNS resolution against the resolved IP, so it
// also defends against DNS-rebinding and redirect-based SSRF.
func guardControl(allowInternal bool) func(network, address string, c syscall.RawConn) error {
	if allowInternal {
		return nil
	}
	return func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return fmt.Errorf("%w: unresolved %q", errBlockedAddress, address)
		}
		if isBlockedIP(ip) {
			return fmt.Errorf("%w: %s", errBlockedAddress, ip)
		}
		return nil
	}
}

// isBlockedIP reports whether an IP is in a range that must not be reached from
// a user-supplied target: loopback, link-local (incl. cloud metadata at
// 169.254.169.254), private (RFC1918 / RFC4193), unspecified, and multicast.
func isBlockedIP(ip net.IP) bool {
	return ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsPrivate() ||
		ip.IsUnspecified()
}

// classifyError maps a probe failure to a stable, non-sensitive category so the
// raw error (which contains resolved IPs, ports, and OS detail) is never stored
// on the result or exposed via the API.
func classifyError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errBlockedAddress):
		return "blocked"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "timeout"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection_refused"
	}

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "dns_failed"
	}
	var tlsErr *tls.CertificateVerificationError
	if errors.As(err, &tlsErr) {
		return "tls_error"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	return "request_failed"
}
