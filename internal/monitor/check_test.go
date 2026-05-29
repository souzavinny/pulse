package monitor

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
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
	c := NewChecker()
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
	c := NewChecker()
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

	c := NewChecker()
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

	c := NewChecker()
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
