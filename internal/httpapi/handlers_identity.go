package httpapi

import (
	"net/http"

	"github.com/vance1852/foodlab-assay-control/internal/service/authsvc"
)

// handleLogin issues a session for valid credentials.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var payload loginRequest
	if _, err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, r, err)
		return
	}
	out, err := s.deps.Auth.Login(r.Context(), authsvc.LoginInput{
		LaboratoryCode: payload.LaboratoryCode,
		Username:       payload.Username,
		Password:       payload.Password,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newLoginResponse(out))
}

// handleLogout revokes the current session.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Auth.Logout(r.Context()); err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

// handleSession describes the caller session and its capabilities.
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	info, err := s.deps.Auth.Describe(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newSessionResponse(info))
}
