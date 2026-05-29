package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/souzavinny/pulse/internal/monitor"
)

var errInvalidLimit = errors.New("limit must be a positive integer")

type createRequest struct {
	Name            string `json:"name"`
	Type            string `json:"type"`
	Address         string `json:"address"`
	IntervalSeconds int    `json:"interval_seconds"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
	ExpectedStatus  int    `json:"expected_status"`
}

type targetResponse struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Type            string     `json:"type"`
	Address         string     `json:"address"`
	IntervalSeconds int        `json:"interval_seconds"`
	TimeoutSeconds  int        `json:"timeout_seconds"`
	ExpectedStatus  int        `json:"expected_status,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	LastUp          *bool      `json:"last_up,omitempty"`
	LastChecked     *time.Time `json:"last_checked,omitempty"`
}

type resultResponse struct {
	Timestamp  time.Time `json:"timestamp"`
	Up         bool      `json:"up"`
	LatencyMs  float64   `json:"latency_ms"`
	StatusCode int       `json:"status_code,omitempty"`
	Error      string    `json:"error,omitempty"`
}

type latencyMs struct {
	Min float64 `json:"min"`
	Avg float64 `json:"avg"`
	P50 float64 `json:"p50"`
	P95 float64 `json:"p95"`
	P99 float64 `json:"p99"`
	Max float64 `json:"max"`
}

type statsResponse struct {
	TargetID      string    `json:"target_id"`
	Samples       int       `json:"samples"`
	UptimePercent float64   `json:"uptime_percent"`
	LastUp        bool      `json:"last_up"`
	LastChecked   time.Time `json:"last_checked"`
	LatencyMs     latencyMs `json:"latency_ms"`
}

func msOf(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func toTargetResponse(t monitor.Target, st *monitor.Stats) targetResponse {
	r := targetResponse{
		ID:              t.ID,
		Name:            t.Name,
		Type:            string(t.Type),
		Address:         t.Address,
		IntervalSeconds: t.IntervalSeconds,
		TimeoutSeconds:  t.TimeoutSeconds,
		ExpectedStatus:  t.ExpectedStatus,
		CreatedAt:       t.CreatedAt,
	}
	if st != nil && st.Samples > 0 {
		up := st.LastUp
		checked := st.LastChecked
		r.LastUp = &up
		r.LastChecked = &checked
	}
	return r
}

func toStatsResponse(s monitor.Stats) statsResponse {
	return statsResponse{
		TargetID:      s.TargetID,
		Samples:       s.Samples,
		UptimePercent: s.UptimePercent,
		LastUp:        s.LastUp,
		LastChecked:   s.LastChecked,
		LatencyMs: latencyMs{
			Min: msOf(s.LatencyMin),
			Avg: msOf(s.LatencyAvg),
			P50: msOf(s.LatencyP50),
			P95: msOf(s.LatencyP95),
			P99: msOf(s.LatencyP99),
			Max: msOf(s.LatencyMax),
		},
	}
}

func (s *Server) handleCreateTarget(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
	dec.DisallowUnknownFields()
	var req createRequest
	if err := dec.Decode(&req); err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}

	created, err := s.svc.CreateTarget(monitor.Target{
		Name:            req.Name,
		Type:            monitor.CheckType(req.Type),
		Address:         req.Address,
		IntervalSeconds: req.IntervalSeconds,
		TimeoutSeconds:  req.TimeoutSeconds,
		ExpectedStatus:  req.ExpectedStatus,
	})
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toTargetResponse(created, nil))
}

func (s *Server) handleListTargets(w http.ResponseWriter, _ *http.Request) {
	targets, err := s.svc.ListTargets()
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].CreatedAt.Equal(targets[j].CreatedAt) {
			return targets[i].ID < targets[j].ID
		}
		return targets[i].CreatedAt.Before(targets[j].CreatedAt)
	})

	out := make([]targetResponse, 0, len(targets))
	for _, t := range targets {
		st, err := s.svc.Stats(t.ID)
		if err != nil {
			s.writeServiceError(w, err)
			return
		}
		out = append(out, toTargetResponse(t, &st))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetTarget(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.svc.GetTarget(id)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	st, err := s.svc.Stats(id)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toTargetResponse(t, &st))
}

func (s *Server) handleDeleteTarget(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteTarget(r.PathValue("id")); err != nil {
		s.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleResults(w http.ResponseWriter, r *http.Request) {
	limit, err := parseLimit(r)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	results, err := s.svc.Results(r.PathValue("id"))
	if err != nil {
		s.writeServiceError(w, err)
		return
	}

	// Newest-first, capped to limit (0 means all).
	out := make([]resultResponse, 0, len(results))
	for i := len(results) - 1; i >= 0; i-- {
		if limit > 0 && len(out) >= limit {
			break
		}
		c := results[i]
		out = append(out, resultResponse{
			Timestamp:  c.Timestamp,
			Up:         c.Up,
			LatencyMs:  msOf(c.Latency),
			StatusCode: c.StatusCode,
			Error:      c.Error,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.svc.Stats(r.PathValue("id"))
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toStatsResponse(st))
}

func parseLimit(r *http.Request) (int, error) {
	q := r.URL.Query().Get("limit")
	if q == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(q)
	if err != nil || n < 1 {
		return 0, errInvalidLimit
	}
	return n, nil
}
