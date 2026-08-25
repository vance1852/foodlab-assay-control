package httpapi

import (
	"net/http"

	"github.com/vance1852/foodlab-assay-control/internal/service/analysissvc"
)

// handleSchedule reserves an instrument for one sample unit and method.
func (s *Server) handleSchedule(w http.ResponseWriter, r *http.Request) {
	var payload schedulePayload
	if _, err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, r, err)
		return
	}
	out, err := s.deps.Analysis.Schedule(r.Context(), analysissvc.ScheduleInput{
		RequestID:      payload.RequestID,
		SampleUnitID:   payload.SampleUnitID,
		MethodCode:     payload.MethodCode,
		InstrumentCode: payload.InstrumentCode,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	now := s.deps.Clock.Now()
	writeJSON(w, http.StatusCreated, scheduleResponse{
		Assignment: newAssignmentResponse(out.Assignment, now),
		Instrument: newInstrumentResponse(out.Instrument, now),
		Request:    newRequestResponse(out.Request, now),
	})
}

// handleScheduleBatch schedules several assays and reports each outcome.
func (s *Server) handleScheduleBatch(w http.ResponseWriter, r *http.Request) {
	var payload batchSchedulePayload
	if _, err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, r, err)
		return
	}
	inputs := make([]analysissvc.ScheduleInput, 0, len(payload.Items))
	for _, item := range payload.Items {
		inputs = append(inputs, analysissvc.ScheduleInput{
			RequestID:      item.RequestID,
			SampleUnitID:   item.SampleUnitID,
			MethodCode:     item.MethodCode,
			InstrumentCode: item.InstrumentCode,
		})
	}
	out, err := s.deps.Analysis.ScheduleBatch(r.Context(), inputs)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	status := http.StatusOK
	if out.Failed > 0 && out.Succeeded > 0 {
		status = http.StatusMultiStatus
	}
	writeJSON(w, status, newBatchResponse(out))
}

// handleRecordResult stores a measurement and any retest it triggers.
func (s *Server) handleRecordResult(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	var payload recordResultPayload
	if _, err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, r, err)
		return
	}
	// A missing control flag is treated as a failed control: the analyst must state
	// explicitly that the quality control passed.
	controlPassed := false
	if payload.ControlPassed != nil {
		controlPassed = *payload.ControlPassed
	}
	out, err := s.deps.Analysis.Record(r.Context(), analysissvc.RecordInput{
		AssignmentID:  id,
		MeasuredValue: payload.MeasuredValue,
		Unit:          payload.Unit,
		ControlPassed: controlPassed,
		Remark:        payload.Remark,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	response := recordResponse{
		Assignment: newAssignmentResponse(out.Assignment, s.deps.Clock.Now()),
		Result:     newResultResponse(out.Result),
	}
	if out.Retest != nil {
		retest := newRetestResponse(*out.Retest)
		response.Retest = &retest
	}
	writeJSON(w, http.StatusCreated, response)
}

// handleReviewResult accepts or rejects a measurement.
func (s *Server) handleReviewResult(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	var payload reviewPayload
	if _, err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, r, err)
		return
	}
	out, err := s.deps.Analysis.Review(r.Context(), analysissvc.ReviewInput{
		AssignmentID: id,
		Accept:       payload.Accept,
		Note:         payload.Note,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	now := s.deps.Clock.Now()
	writeJSON(w, http.StatusOK, reviewResponse{
		Assignment: newAssignmentResponse(out.Assignment, now),
		Result:     newResultResponse(out.Result),
		Request:    newRequestResponse(out.Request, now),
	})
}

// handleResolveRetest adjudicates an open retest order.
func (s *Server) handleResolveRetest(w http.ResponseWriter, r *http.Request) {
	requestID, err := pathID(r, "id")
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	retestID, err := pathID(r, "retestID")
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	var payload resolveRetestPayload
	if _, err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, r, err)
		return
	}
	order, err := s.deps.Analysis.ResolveRetest(r.Context(), analysissvc.ResolveRetestInput{
		RequestID:     requestID,
		RetestOrderID: retestID,
		Resolved:      payload.Resolved,
		Resolution:    payload.Resolution,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newRetestResponse(order))
}

// handleListInstruments returns the instrument fleet.
func (s *Server) handleListInstruments(w http.ResponseWriter, r *http.Request) {
	instruments, err := s.deps.Analysis.ListInstruments(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	now := s.deps.Clock.Now()
	items := make([]instrumentResponse, 0, len(instruments))
	for _, instrument := range instruments {
		items = append(items, newInstrumentResponse(instrument, now))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
