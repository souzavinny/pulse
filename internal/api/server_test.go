package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/souzavinny/pulse/internal/monitor"
	"github.com/souzavinny/pulse/internal/store"
)

var _ Service = (*monitor.Service)(nil)

func newTestServer(t *testing.T) (*Server, *store.Memory) {
	t.Helper()
	st := store.New(100, 0)
	svc := monitor.NewService(st, monitor.NewChecker(true, 1), monitor.Options{
		Workers: 1, Tick: time.Hour,
		DefaultInterval: 30 * time.Second, DefaultTimeout: 5 * time.Second,
	})
	return NewServer(svc, nil), st
}

func do(t *testing.T, srv *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, bytes.NewBufferString(body))
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	return w
}

func createTarget(t *testing.T, srv *Server, body string) targetResponse {
	t.Helper()
	w := do(t, srv, http.MethodPost, "/targets", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: code = %d, body = %s", w.Code, w.Body.String())
	}
	var tr targetResponse
	if err := json.Unmarshal(w.Body.Bytes(), &tr); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return tr
}

func TestCreateTargetDefaultsAndGet(t *testing.T) {
	srv, _ := newTestServer(t)
	tr := createTarget(t, srv, `{"name":"api","type":"http","address":"https://example.com"}`)
	if tr.ID == "" {
		t.Fatal("missing id")
	}
	if tr.IntervalSeconds != 30 || tr.TimeoutSeconds != 5 {
		t.Errorf("defaults not applied: interval=%d timeout=%d", tr.IntervalSeconds, tr.TimeoutSeconds)
	}
	if tr.LastUp != nil {
		t.Errorf("LastUp = %v, want nil for never-checked target", tr.LastUp)
	}

	w := do(t, srv, http.MethodGet, "/targets/"+tr.ID, "")
	if w.Code != http.StatusOK {
		t.Fatalf("get: code = %d", w.Code)
	}
}

func TestCreateTargetErrors(t *testing.T) {
	srv, _ := newTestServer(t)
	cases := []struct {
		name string
		body string
		code int
	}{
		{"invalid json", `{`, http.StatusBadRequest},
		{"unknown field", `{"name":"x","type":"http","address":"https://e.com","bogus":1}`, http.StatusBadRequest},
		{"bad type", `{"name":"x","type":"ping","address":"https://e.com"}`, http.StatusBadRequest},
		{"credentials in url", `{"name":"x","type":"http","address":"http://u:p@e.com"}`, http.StatusBadRequest},
		{"interval below floor", `{"name":"x","type":"http","address":"https://e.com","interval_seconds":1}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := do(t, srv, http.MethodPost, "/targets", tc.body)
			if w.Code != tc.code {
				t.Errorf("code = %d, want %d (body=%s)", w.Code, tc.code, w.Body.String())
			}
		})
	}
}

func TestGetUnknownIs404(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, path := range []string{"/targets/ghost", "/targets/ghost/results", "/targets/ghost/stats"} {
		if w := do(t, srv, http.MethodGet, path, ""); w.Code != http.StatusNotFound {
			t.Errorf("GET %s: code = %d, want 404", path, w.Code)
		}
	}
}

func TestListAndDelete(t *testing.T) {
	srv, _ := newTestServer(t)
	a := createTarget(t, srv, `{"name":"a","type":"http","address":"https://a.com"}`)
	createTarget(t, srv, `{"name":"b","type":"tcp","address":"b.com:443"}`)

	w := do(t, srv, http.MethodGet, "/targets", "")
	if w.Code != http.StatusOK {
		t.Fatalf("list: code = %d", w.Code)
	}
	var list []targetResponse
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("list len = %d, want 2", len(list))
	}

	if w := do(t, srv, http.MethodDelete, "/targets/"+a.ID, ""); w.Code != http.StatusNoContent {
		t.Errorf("delete: code = %d, want 204", w.Code)
	}
	if w := do(t, srv, http.MethodGet, "/targets/"+a.ID, ""); w.Code != http.StatusNotFound {
		t.Errorf("get after delete: code = %d, want 404", w.Code)
	}
	if w := do(t, srv, http.MethodDelete, "/targets/"+a.ID, ""); w.Code != http.StatusNotFound {
		t.Errorf("delete missing: code = %d, want 404", w.Code)
	}
}

func TestResultsAndStats(t *testing.T) {
	srv, st := newTestServer(t)
	tr := createTarget(t, srv, `{"name":"a","type":"http","address":"https://a.com"}`)

	now := time.Now()
	seed := []monitor.CheckResult{
		{TargetID: tr.ID, Timestamp: now, Up: true, Latency: 10 * time.Millisecond, StatusCode: 200},
		{TargetID: tr.ID, Timestamp: now.Add(time.Second), Up: false, Latency: 0, Error: "timeout"},
		{TargetID: tr.ID, Timestamp: now.Add(2 * time.Second), Up: true, Latency: 30 * time.Millisecond, StatusCode: 200},
	}
	for _, c := range seed {
		if err := st.AddResult(c); err != nil {
			t.Fatal(err)
		}
	}

	// Results: newest-first, latency in ms.
	w := do(t, srv, http.MethodGet, "/targets/"+tr.ID+"/results", "")
	var results []resultResponse
	if err := json.Unmarshal(w.Body.Bytes(), &results); err != nil {
		t.Fatal(err)
	}
	if len(results) != 3 {
		t.Fatalf("results len = %d, want 3", len(results))
	}
	if !results[0].Timestamp.Equal(now.Add(2 * time.Second)) {
		t.Errorf("results not newest-first: first ts = %v", results[0].Timestamp)
	}
	if results[0].LatencyMs != 30 {
		t.Errorf("LatencyMs = %v, want 30", results[0].LatencyMs)
	}

	// ?limit caps the count.
	w = do(t, srv, http.MethodGet, "/targets/"+tr.ID+"/results?limit=1", "")
	results = nil
	_ = json.Unmarshal(w.Body.Bytes(), &results)
	if len(results) != 1 {
		t.Errorf("limited results len = %d, want 1", len(results))
	}

	// Bad limit -> 400.
	if w := do(t, srv, http.MethodGet, "/targets/"+tr.ID+"/results?limit=0", ""); w.Code != http.StatusBadRequest {
		t.Errorf("limit=0: code = %d, want 400", w.Code)
	}

	// Stats: 2/3 up, latency over successful checks only.
	w = do(t, srv, http.MethodGet, "/targets/"+tr.ID+"/stats", "")
	var stats statsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil {
		t.Fatal(err)
	}
	if stats.Samples != 3 {
		t.Errorf("Samples = %d, want 3", stats.Samples)
	}
	if stats.UptimePercent < 66 || stats.UptimePercent > 67 {
		t.Errorf("UptimePercent = %v, want ~66.7", stats.UptimePercent)
	}
	if stats.LatencyMs.Max != 30 || stats.LatencyMs.Min != 10 {
		t.Errorf("latency min/max = %v/%v, want 10/30", stats.LatencyMs.Min, stats.LatencyMs.Max)
	}
}

func TestHealthz(t *testing.T) {
	srv, _ := newTestServer(t)
	w := do(t, srv, http.MethodGet, "/healthz", "")
	if w.Code != http.StatusOK {
		t.Fatalf("healthz: code = %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
}
