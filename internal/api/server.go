package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/souzavinny/pulse/internal/monitor"
)

// Service is the monitor behavior the handlers depend on. *monitor.Service
// satisfies it; defining it here keeps the API layer testable in isolation.
type Service interface {
	CreateTarget(t monitor.Target) (monitor.Target, error)
	GetTarget(id string) (monitor.Target, error)
	ListTargets() ([]monitor.Target, error)
	DeleteTarget(id string) error
	Results(id string) ([]monitor.CheckResult, error)
	Stats(id string) (monitor.Stats, error)
}

// maxRequestBody caps decoded request bodies; target payloads are tiny.
const maxRequestBody = 1 << 20

// Server routes HTTP requests to the monitor Service. Handlers stay thin: parse,
// delegate, encode.
type Server struct {
	svc Service
	log *slog.Logger
	mux *http.ServeMux
}

// NewServer wires the routes. A nil logger discards server-error logs.
func NewServer(svc Service, log *slog.Logger) *Server {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Server{svc: svc, log: log, mux: http.NewServeMux()}
	s.mux.HandleFunc("POST /targets", s.handleCreateTarget)
	s.mux.HandleFunc("GET /targets", s.handleListTargets)
	s.mux.HandleFunc("GET /targets/{id}", s.handleGetTarget)
	s.mux.HandleFunc("DELETE /targets/{id}", s.handleDeleteTarget)
	s.mux.HandleFunc("GET /targets/{id}/results", s.handleResults)
	s.mux.HandleFunc("GET /targets/{id}/stats", s.handleStats)
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func (s *Server) writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeServiceError maps domain errors to HTTP status codes.
func (s *Server) writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, monitor.ErrInvalid):
		s.writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, monitor.ErrNotFound):
		s.writeError(w, http.StatusNotFound, "target not found")
	case errors.Is(err, monitor.ErrLimitReached):
		s.writeError(w, http.StatusTooManyRequests, "target limit reached")
	default:
		s.log.Error("api: internal error", "err", err)
		s.writeError(w, http.StatusInternalServerError, "internal error")
	}
}
