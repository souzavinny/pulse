package monitor

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func httpTarget(addr string, expected int) Target {
	return Target{
		ID:              "t",
		Type:            CheckHTTP,
		Address:         addr,
		IntervalSeconds: 30,
		TimeoutSeconds:  5,
		ExpectedStatus:  expected,
	}
}

func TestCheckHTTPStatus(t *testing.T) {
	tests := []struct {
		name       string
		code       int
		expected   int
		wantUp     bool
		wantStatus int
	}{
		{"200 default up", http.StatusOK, 0, true, 200},
		{"204 default up", http.StatusNoContent, 0, true, 204},
		{"404 default down", http.StatusNotFound, 0, false, 404},
		{"500 default down", http.StatusInternalServerError, 0, false, 500},
		{"expected match", http.StatusAccepted, 202, true, 202},
		{"expected mismatch", http.StatusOK, 202, false, 200},
	}
	c := NewChecker(true, 10)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.code)
			}))
			defer srv.Close()

			res := c.Check(context.Background(), httpTarget(srv.URL, tc.expected))
			if res.Up != tc.wantUp {
				t.Errorf("Up = %v, want %v (err=%q)", res.Up, tc.wantUp, res.Error)
			}
			if res.StatusCode != tc.wantStatus {
				t.Errorf("StatusCode = %d, want %d", res.StatusCode, tc.wantStatus)
			}
			if res.Error != "" {
				t.Errorf("Error = %q, want empty", res.Error)
			}
			if res.Latency <= 0 {
				t.Errorf("Latency = %s, want > 0", res.Latency)
			}
		})
	}
}

func TestCheckHTTPConnectionRefused(t *testing.T) {
	addr := closedAddr(t)
	c := NewChecker(true, 10)
	res := c.Check(context.Background(), httpTarget("http://"+addr, 0))
	if res.Up {
		t.Errorf("Up = true, want false for refused connection")
	}
	if res.Error == "" {
		t.Errorf("Error empty, want connection error")
	}
}

func TestCheckHTTPTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	// A short context deadline fires before the per-target timeout, keeping the
	// test fast while still exercising the deadline path.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	c := NewChecker(true, 10)
	res := c.Check(ctx, httpTarget(srv.URL, 0))
	if res.Up {
		t.Errorf("Up = true, want false on timeout")
	}
	if res.Error == "" {
		t.Errorf("Error empty, want deadline error")
	}
}

func TestCheckTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	c := NewChecker(true, 10)
	up := Target{ID: "t", Type: CheckTCP, Address: ln.Addr().String(), IntervalSeconds: 30, TimeoutSeconds: 5}
	res := c.Check(context.Background(), up)
	if !res.Up {
		t.Errorf("Up = false, want true for reachable port (err=%q)", res.Error)
	}
	if res.Latency <= 0 {
		t.Errorf("Latency = %s, want > 0", res.Latency)
	}

	down := up
	down.Address = closedAddr(t)
	res = c.Check(context.Background(), down)
	if res.Up {
		t.Errorf("Up = true, want false for closed port")
	}
	if res.Error == "" {
		t.Errorf("Error empty, want dial error")
	}
}

func TestCheckBlocksInternalBydefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	blocking := NewChecker(false, 10)
	res := blocking.Check(context.Background(), httpTarget(srv.URL, 0))
	if res.Up {
		t.Errorf("HTTP loopback Up = true, want blocked")
	}
	if res.Error != "blocked" {
		t.Errorf("HTTP loopback Error = %q, want \"blocked\"", res.Error)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	tcp := Target{ID: "t", Type: CheckTCP, Address: ln.Addr().String(), IntervalSeconds: 30, TimeoutSeconds: 5}
	res = blocking.Check(context.Background(), tcp)
	if res.Up || res.Error != "blocked" {
		t.Errorf("TCP loopback Up=%v Error=%q, want blocked", res.Up, res.Error)
	}

	// With allowInternal the same loopback target succeeds.
	allowing := NewChecker(true, 10)
	if res = allowing.Check(context.Background(), tcp); !res.Up {
		t.Errorf("TCP loopback with allowInternal Up = false (err=%q), want true", res.Error)
	}
}

func TestIsBlockedIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "::1", "10.1.2.3", "192.168.0.1", "172.16.5.5",
		"169.254.169.254", "0.0.0.0", "fc00::1", "fe80::1", "224.0.0.1",
	}
	for _, s := range blocked {
		if !isBlockedIP(net.ParseIP(s)) {
			t.Errorf("isBlockedIP(%s) = false, want true", s)
		}
	}
	allowed := []string{"8.8.8.8", "1.1.1.1", "93.184.216.34", "2606:2800:220:1::"}
	for _, s := range allowed {
		if isBlockedIP(net.ParseIP(s)) {
			t.Errorf("isBlockedIP(%s) = true, want false", s)
		}
	}
}

func TestCheckErrorIsClassifiedNotLeaked(t *testing.T) {
	addr := closedAddr(t)
	host, _, _ := net.SplitHostPort(addr)
	c := NewChecker(true, 10)

	res := c.Check(context.Background(), Target{ID: "t", Type: CheckTCP, Address: addr, IntervalSeconds: 30, TimeoutSeconds: 5})
	if res.Error != "connection_refused" {
		t.Errorf("Error = %q, want \"connection_refused\"", res.Error)
	}
	if strings.Contains(res.Error, host) {
		t.Errorf("Error %q leaks host %q", res.Error, host)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	res = c.Check(ctx, httpTarget(srv.URL, 0))
	if res.Error != "timeout" {
		t.Errorf("Error = %q, want \"timeout\"", res.Error)
	}
}

func TestNewCheckerTransportTuning(t *testing.T) {
	c := NewChecker(false, 7)
	tr, ok := c.client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T, want *http.Transport", c.client.Transport)
	}
	if tr.MaxIdleConnsPerHost != 7 {
		t.Errorf("MaxIdleConnsPerHost = %d, want 7", tr.MaxIdleConnsPerHost)
	}

	// A non-positive arg leaves the transport default untouched.
	def := NewChecker(false, 0)
	if got := def.client.Transport.(*http.Transport).MaxIdleConnsPerHost; got != 0 {
		t.Errorf("MaxIdleConnsPerHost = %d, want 0 (default) for non-positive arg", got)
	}
}

// closedAddr returns a host:port that is guaranteed to refuse connections by
// opening a listener and immediately closing it.
func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return addr
}
