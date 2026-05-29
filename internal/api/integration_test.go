package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/souzavinny/pulse/internal/monitor"
	"github.com/souzavinny/pulse/internal/store"
)

// TestIntegrationCheckFlow wires the real Service (scheduler + worker pool +
// checker) behind the API and verifies a registered target is actually probed
// and its result surfaces through the stats endpoint.
func TestIntegrationCheckFlow(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	st := store.New(100, 0)
	svc := monitor.NewService(st, monitor.NewChecker(true, 2), monitor.Options{
		Workers: 2, Tick: 5 * time.Millisecond,
		DefaultInterval: 5 * time.Second, DefaultTimeout: 2 * time.Second,
	})
	svc.Start(context.Background())
	defer svc.Stop()

	srv := NewServer(svc, nil)
	tr := createTarget(t, srv, fmt.Sprintf(
		`{"name":"x","type":"http","address":%q,"interval_seconds":5,"timeout_seconds":2}`, upstream.URL))

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		w := do(t, srv, http.MethodGet, "/targets/"+tr.ID+"/stats", "")
		var stats statsResponse
		if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil {
			t.Fatal(err)
		}
		if stats.Samples > 0 {
			if !stats.LastUp {
				t.Fatalf("target reported down: %+v", stats)
			}
			if stats.UptimePercent != 100 {
				t.Errorf("UptimePercent = %v, want 100", stats.UptimePercent)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no check result recorded within deadline")
}
