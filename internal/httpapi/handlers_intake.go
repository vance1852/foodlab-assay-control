package httpapi

import (
	"net/http"

	"github.com/vance1852/foodlab-assay-control/internal/idempotency"
	"github.com/vance1852/foodlab-assay-control/internal/reqctx"
	"github.com/vance1852/foodlab-assay-control/internal/service/intakesvc"
)

// handleCreateRequest registers an inspection request. When the client supplies an
// idempotency key, a retry of the same payload replays the first response instead
// of creating a second request.
func (s *Server) handleCreateRequest(w http.ResponseWriter, r *http.Request) {
	var payload createRequestPayload
	body, err := decodeJSON(r, &payload)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	principal, err := reqctx.Principal(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}

	key := r.Header.Get(idempotency.HeaderName)
	now := s.deps.Clock.Now()
	reservation := idempotency.Reservation{}
	if key != "" {
		reservation, err = s.deps.Idempotency.Reserve(
			r.Context(), principal.LaboratoryID(), r.Method, r.URL.Path, key, body, now)
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		if reservation.Replayed {
			writeRaw(w, http.StatusOK, []byte(reservation.Record.ResponseBody))
			return
		}
	}

	request, err := s.deps.Intake.CreateRequest(r.Context(), intakesvc.CreateRequestInput{
		ClientCode:    payload.ClientCode,
		ClientName:    payload.ClientName,
		ContactName:   payload.ContactName,
		ContactPhone:  payload.ContactPhone,
		ProductName:   payload.ProductName,
		FoodCategory:  payload.FoodCategory,
		BatchNo:       payload.BatchNo,
		Priority:      payload.Priority,
		IntakeChannel: payload.IntakeChannel,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}

	response := newRequestResponse(request, now)
	encoded, err := marshalJSON(response)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if reservation.Owned {
		if err := s.deps.Idempotency.Complete(r.Context(), reservation, encoded, s.deps.Clock.Now()); err != nil {
			s.writeError(w, r, err)
			return
		}
	}
	writeRaw(w, http.StatusCreated, encoded)
}

// handleListRequests returns a filtered, sorted and paged listing.
func (s *Server) handleListRequests(w http.ResponseWriter, r *http.Request) {
	query, err := parseRequestQuery(r)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	page, err := s.deps.Intake.ListRequests(r.Context(), query)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newRequestPageResponse(page, s.deps.Clock.Now()))
}

// handleGetRequest returns the aggregated request view.
func (s *Server) handleGetRequest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	detail, err := s.deps.Intake.GetRequest(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newRequestDetailResponse(detail, s.deps.Clock.Now()))
}

// handleRegisterSample stores one sample unit in a retention slot.
func (s *Server) handleRegisterSample(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	var payload registerSamplePayload
	if _, err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, r, err)
		return
	}
	out, err := s.deps.Intake.RegisterSample(r.Context(), intakesvc.RegisterSampleInput{
		RequestID:   id,
		Description: payload.Description,
		MassGrams:   payload.MassGrams,
		SlotCode:    payload.SlotCode,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, newSampleRegistrationResponse(out))
}

// handleAcceptRequest closes intake and opens the request for scheduling.
func (s *Server) handleAcceptRequest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	request, err := s.deps.Intake.AcceptRequest(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newRequestResponse(request, s.deps.Clock.Now()))
}

// handleListSlots returns the retention cabinet state.
func (s *Server) handleListSlots(w http.ResponseWriter, r *http.Request) {
	slots, err := s.deps.Intake.ListRetentionSlots(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	items := make([]slotResponse, 0, len(slots))
	for _, slot := range slots {
		items = append(items, newSlotResponse(slot))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
