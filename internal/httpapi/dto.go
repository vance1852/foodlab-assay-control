package httpapi

import (
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
	"github.com/vance1852/foodlab-assay-control/internal/domain/report"
	"github.com/vance1852/foodlab-assay-control/internal/domain/retention"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
	"github.com/vance1852/foodlab-assay-control/internal/service/analysissvc"
	"github.com/vance1852/foodlab-assay-control/internal/service/authsvc"
	"github.com/vance1852/foodlab-assay-control/internal/service/intakesvc"
)

// loginRequest is the sign-in payload.
type loginRequest struct {
	LaboratoryCode string `json:"laboratory_code"`
	Username       string `json:"username"`
	Password       string `json:"password"`
}

// loginResponse carries the bearer token.
type loginResponse struct {
	Token       string `json:"token"`
	ExpiresAt   string `json:"expires_at"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

func newLoginResponse(out authsvc.LoginOutput) loginResponse {
	return loginResponse{
		Token:       out.Token,
		ExpiresAt:   clock.Format(out.ExpiresAt),
		Username:    out.User.Username,
		DisplayName: out.User.DisplayName,
		Role:        string(out.User.Role),
	}
}

// sessionResponse describes the caller session.
type sessionResponse struct {
	Username     string   `json:"username"`
	DisplayName  string   `json:"display_name"`
	Role         string   `json:"role"`
	Capabilities []string `json:"capabilities"`
	ExpiresAt    string   `json:"expires_at"`
}

func newSessionResponse(info authsvc.SessionInfo) sessionResponse {
	capabilities := make([]string, 0, len(info.Capabilities))
	for _, capability := range info.Capabilities {
		capabilities = append(capabilities, string(capability))
	}
	return sessionResponse{
		Username:     info.Username,
		DisplayName:  info.DisplayName,
		Role:         string(info.Role),
		Capabilities: capabilities,
		ExpiresAt:    clock.Format(info.ExpiresAt),
	}
}

// createRequestPayload is the intake payload.
type createRequestPayload struct {
	ClientCode    string `json:"client_code"`
	ClientName    string `json:"client_name"`
	ContactName   string `json:"contact_name"`
	ContactPhone  string `json:"contact_phone"`
	ProductName   string `json:"product_name"`
	FoodCategory  string `json:"food_category"`
	BatchNo       string `json:"batch_no"`
	Priority      string `json:"priority"`
	IntakeChannel string `json:"intake_channel"`
}

// requestResponse is the wire representation of an inspection request.
type requestResponse struct {
	ID            int64  `json:"id"`
	Code          string `json:"code"`
	ClientID      int64  `json:"client_id"`
	ProductName   string `json:"product_name"`
	FoodCategory  string `json:"food_category"`
	BatchNo       string `json:"batch_no"`
	IntakeChannel string `json:"intake_channel"`
	Priority      string `json:"priority"`
	Status        string `json:"status"`
	Version       int64  `json:"version"`
	ReceivedAt    string `json:"received_at"`
	DueAt         string `json:"due_at"`
	ReportNo      string `json:"report_no,omitempty"`
	ClosedAt      string `json:"closed_at,omitempty"`
	Overdue       bool   `json:"overdue"`
}

func newRequestResponse(request assay.Request, now time.Time) requestResponse {
	out := requestResponse{
		ID:            request.ID,
		Code:          request.Code,
		ClientID:      request.ClientID,
		ProductName:   request.ProductName,
		FoodCategory:  request.FoodCategory,
		BatchNo:       request.BatchNo,
		IntakeChannel: string(request.IntakeChannel),
		Priority:      string(request.Priority),
		Status:        string(request.Status),
		Version:       request.Version,
		ReceivedAt:    clock.Format(request.ReceivedAt),
		DueAt:         clock.Format(request.DueAt),
		ReportNo:      request.ReportNo,
		Overdue:       request.Overdue(now),
	}
	if request.ClosedAt != nil {
		out.ClosedAt = clock.Format(*request.ClosedAt)
	}
	return out
}

// requestPageResponse is a paged listing.
type requestPageResponse struct {
	Items    []requestResponse `json:"items"`
	Total    int               `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"page_size"`
}

func newRequestPageResponse(page repository.RequestPage, now time.Time) requestPageResponse {
	items := make([]requestResponse, 0, len(page.Items))
	for _, request := range page.Items {
		items = append(items, newRequestResponse(request, now))
	}
	return requestPageResponse{Items: items, Total: page.Total, Page: page.Page, PageSize: page.PageSize}
}

// registerSamplePayload is the sample registration payload.
type registerSamplePayload struct {
	Description string `json:"description"`
	MassGrams   int    `json:"mass_grams"`
	SlotCode    string `json:"slot_code"`
}

// sampleResponse is the wire representation of a sample unit.
type sampleResponse struct {
	ID          int64  `json:"id"`
	Code        string `json:"code"`
	Description string `json:"description"`
	MassGrams   int    `json:"mass_grams"`
	Status      string `json:"status"`
	SlotID      int64  `json:"slot_id,omitempty"`
	StoredAt    string `json:"stored_at,omitempty"`
}

func newSampleResponse(unit assay.SampleUnit) sampleResponse {
	out := sampleResponse{
		ID:          unit.ID,
		Code:        unit.Code,
		Description: unit.Description,
		MassGrams:   unit.MassGrams,
		Status:      string(unit.Status),
	}
	if unit.SlotID != nil {
		out.SlotID = *unit.SlotID
	}
	if unit.StoredAt != nil {
		out.StoredAt = clock.Format(*unit.StoredAt)
	}
	return out
}

// sampleRegistrationResponse reports the stored unit and the affected slot.
type sampleRegistrationResponse struct {
	Sample sampleResponse `json:"sample"`
	Slot   slotResponse   `json:"slot"`
}

func newSampleRegistrationResponse(out intakesvc.SampleRegistration) sampleRegistrationResponse {
	return sampleRegistrationResponse{
		Sample: newSampleResponse(out.Unit),
		Slot:   newSlotResponse(out.Slot),
	}
}

// slotResponse is the wire representation of a retention slot.
type slotResponse struct {
	ID           int64  `json:"id"`
	Code         string `json:"code"`
	Zone         string `json:"zone"`
	TemperatureC int    `json:"temperature_c"`
	Capacity     int    `json:"capacity"`
	UsedCount    int    `json:"used_count"`
	Free         int    `json:"free"`
	Status       string `json:"status"`
	Version      int64  `json:"version"`
}

func newSlotResponse(slot retention.Slot) slotResponse {
	return slotResponse{
		ID:           slot.ID,
		Code:         slot.Code,
		Zone:         slot.Zone,
		TemperatureC: slot.TemperatureC,
		Capacity:     slot.Capacity,
		UsedCount:    slot.UsedCount,
		Free:         slot.Free(),
		Status:       string(slot.Status),
		Version:      slot.Version,
	}
}

// schedulePayload is the single assay scheduling payload.
type schedulePayload struct {
	RequestID      int64  `json:"request_id"`
	SampleUnitID   int64  `json:"sample_unit_id"`
	MethodCode     string `json:"method_code"`
	InstrumentCode string `json:"instrument_code"`
}

// batchSchedulePayload is the batch scheduling payload.
type batchSchedulePayload struct {
	Items []schedulePayload `json:"items"`
}

// assignmentResponse is the wire representation of a scheduled assay.
type assignmentResponse struct {
	ID           int64  `json:"id"`
	RequestID    int64  `json:"request_id"`
	SampleUnitID int64  `json:"sample_unit_id"`
	MethodID     int64  `json:"method_id"`
	AnalystID    int64  `json:"analyst_id"`
	InstrumentID int64  `json:"instrument_id"`
	Status       string `json:"status"`
	Attempt      int    `json:"attempt"`
	Version      int64  `json:"version"`
	ScheduledAt  string `json:"scheduled_at"`
	DueAt        string `json:"due_at"`
	Overdue      bool   `json:"overdue"`
}

func newAssignmentResponse(assignment analysis.Assignment, now time.Time) assignmentResponse {
	return assignmentResponse{
		ID:           assignment.ID,
		RequestID:    assignment.RequestID,
		SampleUnitID: assignment.SampleUnitID,
		MethodID:     assignment.MethodID,
		AnalystID:    assignment.AnalystID,
		InstrumentID: assignment.InstrumentID,
		Status:       string(assignment.Status),
		Attempt:      assignment.Attempt,
		Version:      assignment.Version,
		ScheduledAt:  clock.Format(assignment.ScheduledAt),
		DueAt:        clock.Format(assignment.DueAt),
		Overdue:      assignment.Overdue(now),
	}
}

// scheduleResponse reports a scheduled assay and the instrument it holds.
type scheduleResponse struct {
	Assignment assignmentResponse `json:"assignment"`
	Instrument instrumentResponse `json:"instrument"`
	Request    requestResponse    `json:"request"`
}

// batchItemResponse is one entry of a batch outcome.
type batchItemResponse struct {
	Index        int    `json:"index"`
	Scheduled    bool   `json:"scheduled"`
	AssignmentID int64  `json:"assignment_id,omitempty"`
	Instrument   string `json:"instrument,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

// batchResponse aggregates a batch outcome.
type batchResponse struct {
	Items     []batchItemResponse `json:"items"`
	Succeeded int                 `json:"succeeded"`
	Failed    int                 `json:"failed"`
}

func newBatchResponse(out analysissvc.BatchOutput) batchResponse {
	items := make([]batchItemResponse, 0, len(out.Items))
	for _, item := range out.Items {
		items = append(items, batchItemResponse{
			Index:        item.Index,
			Scheduled:    item.Scheduled,
			AssignmentID: item.AssignmentID,
			Instrument:   item.Instrument,
			ErrorCode:    string(item.ErrorCode),
			ErrorMessage: item.ErrorMessage,
		})
	}
	return batchResponse{Items: items, Succeeded: out.Succeeded, Failed: out.Failed}
}

// instrumentResponse is the wire representation of an instrument.
type instrumentResponse struct {
	ID                 int64  `json:"id"`
	Code               string `json:"code"`
	Model              string `json:"model"`
	Status             string `json:"status"`
	CalibrationDueAt   string `json:"calibration_due_at"`
	CalibrationValid   bool   `json:"calibration_valid"`
	ActiveAssignmentID int64  `json:"active_assignment_id,omitempty"`
	Version            int64  `json:"version"`
}

func newInstrumentResponse(instrument analysis.Instrument, now time.Time) instrumentResponse {
	out := instrumentResponse{
		ID:               instrument.ID,
		Code:             instrument.Code,
		Model:            instrument.Model,
		Status:           string(instrument.Status),
		CalibrationDueAt: clock.Format(instrument.CalibrationDueAt),
		CalibrationValid: instrument.CalibrationValid(now),
		Version:          instrument.Version,
	}
	if instrument.ActiveAssignmentID != nil {
		out.ActiveAssignmentID = *instrument.ActiveAssignmentID
	}
	return out
}

// recordResultPayload is the measurement payload.
type recordResultPayload struct {
	MeasuredValue float64 `json:"measured_value"`
	Unit          string  `json:"unit"`
	ControlPassed *bool   `json:"control_passed"`
	Remark        string  `json:"remark"`
}

// resultResponse is the wire representation of a measurement.
type resultResponse struct {
	ID            int64   `json:"id"`
	AssignmentID  int64   `json:"assignment_id"`
	Attempt       int     `json:"attempt"`
	MeasuredValue float64 `json:"measured_value"`
	Unit          string  `json:"unit"`
	Verdict       string  `json:"verdict"`
	ControlPassed bool    `json:"control_passed"`
	Remark        string  `json:"remark,omitempty"`
	RecordedAt    string  `json:"recorded_at"`
	ReviewedAt    string  `json:"reviewed_at,omitempty"`
	ReviewNote    string  `json:"review_note,omitempty"`
}

func newResultResponse(result analysis.Result) resultResponse {
	out := resultResponse{
		ID:            result.ID,
		AssignmentID:  result.AssignmentID,
		Attempt:       result.Attempt,
		MeasuredValue: result.MeasuredValue,
		Unit:          result.Unit,
		Verdict:       string(result.Verdict),
		ControlPassed: result.ControlPassed,
		Remark:        result.Remark,
		RecordedAt:    clock.Format(result.RecordedAt),
		ReviewNote:    result.ReviewNote,
	}
	if result.ReviewedAt != nil {
		out.ReviewedAt = clock.Format(*result.ReviewedAt)
	}
	return out
}

// recordResponse reports a measurement and any retest it opened.
type recordResponse struct {
	Assignment assignmentResponse `json:"assignment"`
	Result     resultResponse     `json:"result"`
	Retest     *retestResponse    `json:"retest,omitempty"`
}

// reviewPayload is the quality review payload.
type reviewPayload struct {
	Accept bool   `json:"accept"`
	Note   string `json:"note"`
}

// reviewResponse reports the reviewed assay and request state.
type reviewResponse struct {
	Assignment assignmentResponse `json:"assignment"`
	Result     resultResponse     `json:"result"`
	Request    requestResponse    `json:"request"`
}

// retestResponse is the wire representation of a retest order.
type retestResponse struct {
	ID           int64  `json:"id"`
	RequestID    int64  `json:"request_id"`
	AssignmentID int64  `json:"assignment_id"`
	Reason       string `json:"reason"`
	Status       string `json:"status"`
	OpenedAt     string `json:"opened_at"`
	ResolvedAt   string `json:"resolved_at,omitempty"`
	Resolution   string `json:"resolution,omitempty"`
}

func newRetestResponse(order analysis.RetestOrder) retestResponse {
	out := retestResponse{
		ID:           order.ID,
		RequestID:    order.RequestID,
		AssignmentID: order.AssignmentID,
		Reason:       order.Reason,
		Status:       string(order.Status),
		OpenedAt:     clock.Format(order.OpenedAt),
		Resolution:   order.Resolution,
	}
	if order.ResolvedAt != nil {
		out.ResolvedAt = clock.Format(*order.ResolvedAt)
	}
	return out
}

// resolveRetestPayload is the retest adjudication payload.
type resolveRetestPayload struct {
	Resolved   bool   `json:"resolved"`
	Resolution string `json:"resolution"`
}

// dispositionResponse is the wire representation of an issued report.
type dispositionResponse struct {
	ID           int64  `json:"id"`
	RequestID    int64  `json:"request_id"`
	ReportNo     string `json:"report_no"`
	Decision     string `json:"decision"`
	Summary      string `json:"summary"`
	TotalAssays  int    `json:"total_assays"`
	FailedAssays int    `json:"failed_assays"`
	IssuedAt     string `json:"issued_at"`
}

func newDispositionResponse(disposition report.Disposition) dispositionResponse {
	return dispositionResponse{
		ID:           disposition.ID,
		RequestID:    disposition.RequestID,
		ReportNo:     disposition.ReportNo,
		Decision:     string(disposition.Decision),
		Summary:      disposition.Summary,
		TotalAssays:  disposition.TotalAssays,
		FailedAssays: disposition.FailedAssays,
		IssuedAt:     clock.Format(disposition.IssuedAt),
	}
}

// reportResponse reports the issued disposition and the advanced request.
type reportResponse struct {
	Disposition dispositionResponse `json:"disposition"`
	Request     requestResponse     `json:"request"`
}

// closeResponse reports the archived request and released positions.
type closeResponse struct {
	Request      requestResponse `json:"request"`
	FreedSlots   []string        `json:"freed_slots"`
	DisposedUnit int             `json:"disposed_units"`
}

// requestDetailResponse is the aggregated request view.
type requestDetailResponse struct {
	Request     requestResponse      `json:"request"`
	Samples     []sampleResponse     `json:"samples"`
	Assignments []assignmentResponse `json:"assignments"`
	Results     []resultResponse     `json:"results"`
	Retests     []retestResponse     `json:"retests"`
	Disposition *dispositionResponse `json:"disposition,omitempty"`
}

func newRequestDetailResponse(detail intakesvc.RequestDetail, now time.Time) requestDetailResponse {
	out := requestDetailResponse{
		Request:     newRequestResponse(detail.Request, now),
		Samples:     make([]sampleResponse, 0, len(detail.Samples)),
		Assignments: make([]assignmentResponse, 0, len(detail.Assignments)),
		Results:     make([]resultResponse, 0, len(detail.Results)),
		Retests:     make([]retestResponse, 0, len(detail.Retests)),
	}
	for _, unit := range detail.Samples {
		out.Samples = append(out.Samples, newSampleResponse(unit))
	}
	for _, assignment := range detail.Assignments {
		out.Assignments = append(out.Assignments, newAssignmentResponse(assignment, now))
	}
	for _, result := range detail.Results {
		out.Results = append(out.Results, newResultResponse(result))
	}
	for _, order := range detail.Retests {
		out.Retests = append(out.Retests, newRetestResponse(order))
	}
	if detail.Disposition != nil {
		disposition := newDispositionResponse(*detail.Disposition)
		out.Disposition = &disposition
	}
	return out
}

// healthResponse is the liveness and readiness payload.
type healthResponse struct {
	Status  string `json:"status"`
	Version int    `json:"schema_version,omitempty"`
}
