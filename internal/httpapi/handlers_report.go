package httpapi

import "net/http"

// handleIssueReport issues the disposition of a fully reviewed request.
func (s *Server) handleIssueReport(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out, err := s.deps.Reports.Issue(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	now := s.deps.Clock.Now()
	writeJSON(w, http.StatusCreated, reportResponse{
		Disposition: newDispositionResponse(out.Disposition),
		Request:     newRequestResponse(out.Request, now),
	})
}

// handleCloseRequest archives a reported request and frees its retention slots.
func (s *Server) handleCloseRequest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out, err := s.deps.Reports.Close(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, closeResponse{
		Request:      newRequestResponse(out.Request, s.deps.Clock.Now()),
		FreedSlots:   out.FreedSlots,
		DisposedUnit: out.DisposedUnit,
	})
}
