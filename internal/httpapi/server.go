// Package httpapi exposes the platform over HTTP. Handlers only parse input,
// delegate to a service and render the result; all business rules live in the
// service and domain layers.
package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/idempotency"
	"github.com/vance1852/foodlab-assay-control/internal/logging"
	"github.com/vance1852/foodlab-assay-control/internal/middleware"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
	"github.com/vance1852/foodlab-assay-control/internal/service/analysissvc"
	"github.com/vance1852/foodlab-assay-control/internal/service/authsvc"
	"github.com/vance1852/foodlab-assay-control/internal/service/intakesvc"
	"github.com/vance1852/foodlab-assay-control/internal/service/reportsvc"
)

// readinessTimeout bounds the dependency check of the readiness probe so a stuck
// database cannot hold the probe connection open indefinitely.
const readinessTimeout = 3 * time.Second

// Dependencies collects everything the HTTP layer needs.
type Dependencies struct {
	Store         repository.Store
	Auth          *authsvc.Service
	Intake        *intakesvc.Service
	Analysis      *analysissvc.Service
	Reports       *reportsvc.Service
	Idempotency   *idempotency.Guard
	Logger        *logging.Logger
	Clock         clock.Clock
	SchemaVersion int
}

// Server owns the router and the handler dependencies.
type Server struct {
	deps   Dependencies
	logger *logging.Logger
	mux    *http.ServeMux
	chain  http.Handler
}

// New builds the HTTP server.
func New(deps Dependencies) *Server {
	server := &Server{deps: deps, logger: deps.Logger, mux: http.NewServeMux()}
	server.routes()
	server.chain = middleware.Chain(
		server.mux,
		middleware.Recover(deps.Logger),
		middleware.RequestID(),
		middleware.AccessLog(deps.Logger, deps.Clock),
	)
	return server
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.chain.ServeHTTP(w, r)
}

// routes registers every endpoint. Authenticated routes are wrapped individually
// so an unguarded route cannot slip in by forgetting a prefix.
func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleLive)
	s.mux.HandleFunc("GET /readyz", s.handleReady)

	s.mux.HandleFunc("POST /v1/auth/login", s.handleLogin)
	s.mux.Handle("POST /v1/auth/logout", s.authenticated(s.handleLogout))
	s.mux.Handle("GET /v1/auth/session", s.authenticated(s.handleSession))

	s.mux.Handle("POST /v1/assay-requests", s.authenticated(s.handleCreateRequest))
	s.mux.Handle("GET /v1/assay-requests", s.authenticated(s.handleListRequests))
	s.mux.Handle("GET /v1/assay-requests/{id}", s.authenticated(s.handleGetRequest))
	s.mux.Handle("POST /v1/assay-requests/{id}/samples", s.authenticated(s.handleRegisterSample))
	s.mux.Handle("POST /v1/assay-requests/{id}/accept", s.authenticated(s.handleAcceptRequest))
	s.mux.Handle("POST /v1/assay-requests/{id}/report", s.authenticated(s.handleIssueReport))
	s.mux.Handle("POST /v1/assay-requests/{id}/close", s.authenticated(s.handleCloseRequest))
	s.mux.Handle("POST /v1/assay-requests/{id}/retests/{retestID}/resolve", s.authenticated(s.handleResolveRetest))

	s.mux.Handle("POST /v1/test-assignments", s.authenticated(s.handleSchedule))
	s.mux.Handle("POST /v1/test-assignments/batch", s.authenticated(s.handleScheduleBatch))
	s.mux.Handle("POST /v1/test-assignments/{id}/result", s.authenticated(s.handleRecordResult))
	s.mux.Handle("POST /v1/test-assignments/{id}/review", s.authenticated(s.handleReviewResult))

	s.mux.Handle("GET /v1/instruments", s.authenticated(s.handleListInstruments))
	s.mux.Handle("GET /v1/retention-slots", s.authenticated(s.handleListSlots))
}

// authenticated wraps a handler with the bearer token guard.
func (s *Server) authenticated(handler http.HandlerFunc) http.Handler {
	return middleware.Authenticate(s.deps.Auth, s.writeError)(handler)
}

// handleLive answers the liveness probe without touching dependencies.
func (s *Server) handleLive(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, healthResponse{Status: "alive"})
}

// handleReady verifies the database before reporting readiness.
func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), readinessTimeout)
	defer cancel()
	if err := s.deps.Store.Ping(ctx); err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, healthResponse{Status: "ready", Version: s.deps.SchemaVersion})
}
