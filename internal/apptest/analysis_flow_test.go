package apptest

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
	"github.com/vance1852/foodlab-assay-control/internal/domain/report"
)

// preparedRequest is an accepted request with one stored sample unit.
type preparedRequest struct {
	Request  requestFixture
	SampleID int64
	SlotCode string
}

// prepare walks the intake chain so measurement tests start from a real state.
func prepare(t *testing.T, h *harness, intake string, clientCode, category, slotCode string) preparedRequest {
	t.Helper()
	created := h.createRequest(intake, clientCode, category, "expedite")
	registered := h.registerSample(intake, created.ID, slotCode, 350)
	accepted := h.acceptRequest(intake, created.ID)
	return preparedRequest{Request: accepted, SampleID: registered.Sample.ID, SlotCode: slotCode}
}

func TestFullAssayChainProducesCompliantReport(t *testing.T) {
	h := newHarness(t)
	intake, analyst, reviewer := h.tokens()
	prepared := prepare(t, h, intake, "CL-2001", "dairy", "CHL-01")

	scheduled := h.schedule(analyst, prepared.Request.ID, prepared.SampleID, "GB5009-268-DAIRY-PB", "ICP-01")
	if scheduled.Instrument.Status != string(analysis.InstrumentBusy) {
		t.Fatalf("expected the instrument to be busy, got %q", scheduled.Instrument.Status)
	}
	if scheduled.Instrument.ActiveAssignmentID != scheduled.Assignment.ID {
		t.Fatalf("expected instrument to hold assignment %d, got %d",
			scheduled.Assignment.ID, scheduled.Instrument.ActiveAssignmentID)
	}
	if scheduled.Request.Status != string(assay.StatusTesting) {
		t.Fatalf("expected the request to enter testing, got %q", scheduled.Request.Status)
	}

	recorded := h.record(analyst, scheduled.Assignment.ID, 0.02, "mg/kg", true)
	if recorded.Result.Verdict != string(analysis.VerdictPass) {
		t.Fatalf("expected a compliant verdict, got %q", recorded.Result.Verdict)
	}
	if recorded.Retest != nil {
		t.Fatalf("a compliant result must not open a retest, got order %d", recorded.Retest.ID)
	}

	instruments := h.instruments(analyst)
	if instruments["ICP-01"].Status != string(analysis.InstrumentIdle) {
		t.Fatalf("expected the instrument to be released, got %q", instruments["ICP-01"].Status)
	}

	reviewed := h.review(reviewer, scheduled.Assignment.ID, true, "peak integration verified")
	if reviewed.Request.Status != string(assay.StatusReviewed) {
		t.Fatalf("expected the request to be reviewed, got %q", reviewed.Request.Status)
	}

	var issued struct {
		Disposition struct {
			ReportNo     string `json:"report_no"`
			Decision     string `json:"decision"`
			TotalAssays  int    `json:"total_assays"`
			FailedAssays int    `json:"failed_assays"`
			Summary      string `json:"summary"`
		} `json:"disposition"`
		Request requestFixture `json:"request"`
	}
	if status := h.request(http.MethodPost, requestPath(prepared.Request.ID, "report"), reviewer, map[string]any{}, nil, &issued); status != http.StatusCreated {
		t.Fatalf("issue report: unexpected status %d", status)
	}
	if issued.Disposition.Decision != string(report.DecisionCompliant) {
		t.Fatalf("expected a compliant decision, got %q", issued.Disposition.Decision)
	}
	if issued.Disposition.TotalAssays != 1 || issued.Disposition.FailedAssays != 0 {
		t.Fatalf("unexpected coverage: %d total, %d failed",
			issued.Disposition.TotalAssays, issued.Disposition.FailedAssays)
	}
	if !strings.HasPrefix(issued.Disposition.ReportNo, "SHFA01-") {
		t.Fatalf("expected the report number to carry the laboratory code, got %q", issued.Disposition.ReportNo)
	}
	if issued.Request.Status != string(assay.StatusReported) {
		t.Fatalf("expected the request to be reported, got %q", issued.Request.Status)
	}

	var closed struct {
		Request      requestFixture `json:"request"`
		FreedSlots   []string       `json:"freed_slots"`
		DisposedUnit int            `json:"disposed_units"`
	}
	if status := h.request(http.MethodPost, requestPath(prepared.Request.ID, "close"), reviewer, map[string]any{}, nil, &closed); status != http.StatusOK {
		t.Fatalf("close request: unexpected status %d", status)
	}
	if closed.Request.Status != string(assay.StatusClosed) {
		t.Fatalf("expected the request to be closed, got %q", closed.Request.Status)
	}
	if closed.DisposedUnit != 1 || len(closed.FreedSlots) != 1 || closed.FreedSlots[0] != "CHL-01" {
		t.Fatalf("expected one released position in CHL-01, got %d units and %v", closed.DisposedUnit, closed.FreedSlots)
	}

	slot, err := h.store().Retention().SlotByCode(context.Background(), h.laboratoryID(), "CHL-01")
	if err != nil {
		t.Fatalf("read slot: %v", err)
	}
	if slot.UsedCount != 0 {
		t.Fatalf("expected the retention position to be free again, got %d occupied", slot.UsedCount)
	}
}

func TestOutOfLimitResultOpensRetestAndBlocksReport(t *testing.T) {
	h := newHarness(t)
	intake, analyst, reviewer := h.tokens()
	prepared := prepare(t, h, intake, "CL-2002", "grain", "AMB-01")

	scheduled := h.schedule(analyst, prepared.Request.ID, prepared.SampleID, "GB5009-22-GRAIN-AFB1", "LC-01")
	recorded := h.record(analyst, scheduled.Assignment.ID, 8.4, "ug/kg", true)
	if recorded.Result.Verdict != string(analysis.VerdictFail) {
		t.Fatalf("expected a non compliant verdict, got %q", recorded.Result.Verdict)
	}
	if recorded.Retest == nil {
		t.Fatal("an out-of-limit finding must open a retest order")
	}
	if recorded.Retest.Status != string(analysis.RetestOpen) {
		t.Fatalf("expected an open retest order, got %q", recorded.Retest.Status)
	}
	if !strings.Contains(recorded.Retest.Reason, "aflatoxin B1") {
		t.Fatalf("expected the retest reason to name the analyte, got %q", recorded.Retest.Reason)
	}

	h.review(reviewer, scheduled.Assignment.ID, true, "confirmed against the calibration curve")

	var envelope errorEnvelope
	status := h.request(http.MethodPost, requestPath(prepared.Request.ID, "report"), reviewer, map[string]any{}, nil, &envelope)
	h.expectError(http.StatusUnprocessableEntity, "failed_precondition", status, envelope)

	var resolved retestFixture
	path := requestPath(prepared.Request.ID, "retests/"+itoa(recorded.Retest.ID)+"/resolve")
	if status := h.request(http.MethodPost, path, reviewer, map[string]any{
		"resolved":   true,
		"resolution": "second portion confirmed the finding, client notified for recall",
	}, nil, &resolved); status != http.StatusOK {
		t.Fatalf("resolve retest: unexpected status %d", status)
	}
	if resolved.Status != string(analysis.RetestResolved) {
		t.Fatalf("expected a resolved retest order, got %q", resolved.Status)
	}

	var issued struct {
		Disposition struct {
			Decision     string `json:"decision"`
			FailedAssays int    `json:"failed_assays"`
		} `json:"disposition"`
	}
	if status := h.request(http.MethodPost, requestPath(prepared.Request.ID, "report"), reviewer, map[string]any{}, nil, &issued); status != http.StatusCreated {
		t.Fatalf("issue report after resolution: unexpected status %d", status)
	}
	if issued.Disposition.Decision != string(report.DecisionNonCompliant) {
		t.Fatalf("expected a non compliant report, got %q", issued.Disposition.Decision)
	}
	if issued.Disposition.FailedAssays != 1 {
		t.Fatalf("expected one failed assay in the report, got %d", issued.Disposition.FailedAssays)
	}

	jobs, err := h.store().Notifications().ListByKind(context.Background(), h.laboratoryID(), notify.KindRetestOpened)
	if err != nil {
		t.Fatalf("read notification jobs: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("expected exactly one retest notification, got %d", len(jobs))
	}
}

func TestFailedControlProducesInconclusiveVerdict(t *testing.T) {
	h := newHarness(t)
	intake, analyst, reviewer := h.tokens()
	prepared := prepare(t, h, intake, "CL-2003", "dairy", "CHL-01")

	scheduled := h.schedule(analyst, prepared.Request.ID, prepared.SampleID, "GB4789-2-DAIRY-APC", "INC-01")
	recorded := h.record(analyst, scheduled.Assignment.ID, 120, "CFU/g", false)
	if recorded.Result.Verdict != string(analysis.VerdictInconclusive) {
		t.Fatalf("a failed control must produce an inconclusive verdict, got %q", recorded.Result.Verdict)
	}
	if recorded.Retest == nil || !strings.Contains(recorded.Retest.Reason, "quality control") {
		t.Fatalf("expected a control driven retest order, got %+v", recorded.Retest)
	}

	h.review(reviewer, scheduled.Assignment.ID, true, "control chart reviewed, repeat scheduled")

	// An inconclusive measurement can never be reported, even when the retest is
	// closed administratively.
	path := requestPath(prepared.Request.ID, "retests/"+itoa(recorded.Retest.ID)+"/resolve")
	var resolved retestFixture
	if status := h.request(http.MethodPost, path, reviewer, map[string]any{
		"resolved":   false,
		"resolution": "instrument drift, sample re-queued",
	}, nil, &resolved); status != http.StatusOK {
		t.Fatalf("resolve retest: unexpected status %d", status)
	}

	var envelope errorEnvelope
	status := h.request(http.MethodPost, requestPath(prepared.Request.ID, "report"), reviewer, map[string]any{}, nil, &envelope)
	h.expectError(http.StatusUnprocessableEntity, "failed_precondition", status, envelope)
}

func TestExpiredCalibrationBlocksScheduling(t *testing.T) {
	h := newHarness(t)
	intake, analyst, _ := h.tokens()
	prepared := prepare(t, h, intake, "CL-2004", "vegetable", "AMB-01")

	// The seeded incubator calibration expires after 30 days. Moving past it also
	// expires the current sessions, so the analyst signs in again afterwards.
	h.clock.Advance(31 * 24 * time.Hour)
	analyst = h.login("lab.analyst")

	var envelope errorEnvelope
	status := h.request(http.MethodPost, "/v1/test-assignments", analyst, map[string]any{
		"request_id":      prepared.Request.ID,
		"sample_unit_id":  prepared.SampleID,
		"method_code":     "GB23200-113-VEG-PEST",
		"instrument_code": "INC-01",
	}, nil, &envelope)
	h.expectError(http.StatusUnprocessableEntity, "failed_precondition", status, envelope)
	if !strings.Contains(envelope.Error.Message, "calibration") {
		t.Fatalf("expected a calibration message, got %q", envelope.Error.Message)
	}
}

func TestBusyInstrumentCannotTakeSecondAssay(t *testing.T) {
	h := newHarness(t)
	intake, analyst, _ := h.tokens()
	first := prepare(t, h, intake, "CL-2005", "dairy", "CHL-01")
	second := prepare(t, h, intake, "CL-2006", "dairy", "CHL-02")

	h.schedule(analyst, first.Request.ID, first.SampleID, "GB5009-268-DAIRY-PB", "ICP-01")

	var envelope errorEnvelope
	status := h.request(http.MethodPost, "/v1/test-assignments", analyst, map[string]any{
		"request_id":      second.Request.ID,
		"sample_unit_id":  second.SampleID,
		"method_code":     "GB5009-268-DAIRY-PB",
		"instrument_code": "ICP-01",
	}, nil, &envelope)
	h.expectError(http.StatusConflict, "conflict", status, envelope)
}

func TestMethodMatrixMustMatchFoodCategory(t *testing.T) {
	h := newHarness(t)
	intake, analyst, _ := h.tokens()
	prepared := prepare(t, h, intake, "CL-2007", "dairy", "CHL-01")

	var envelope errorEnvelope
	status := h.request(http.MethodPost, "/v1/test-assignments", analyst, map[string]any{
		"request_id":      prepared.Request.ID,
		"sample_unit_id":  prepared.SampleID,
		"method_code":     "GB5009-22-GRAIN-AFB1",
		"instrument_code": "LC-01",
	}, nil, &envelope)
	h.expectError(http.StatusUnprocessableEntity, "failed_precondition", status, envelope)
}

func TestUnitMismatchRejectsMeasurement(t *testing.T) {
	h := newHarness(t)
	intake, analyst, _ := h.tokens()
	prepared := prepare(t, h, intake, "CL-2008", "dairy", "CHL-01")
	scheduled := h.schedule(analyst, prepared.Request.ID, prepared.SampleID, "GB5009-268-DAIRY-PB", "ICP-01")

	var envelope errorEnvelope
	status := h.request(http.MethodPost, assignmentPath(scheduled.Assignment.ID, "result"), analyst, map[string]any{
		"measured_value": 0.01,
		"unit":           "ug/kg",
		"control_passed": true,
	}, nil, &envelope)
	h.expectError(http.StatusBadRequest, "invalid_argument", status, envelope)

	// The assignment must still be schedulable, so the instrument stays bound.
	instruments := h.instruments(analyst)
	if instruments["ICP-01"].Status != string(analysis.InstrumentBusy) {
		t.Fatalf("a rejected measurement must not release the instrument, got %q", instruments["ICP-01"].Status)
	}
}

func TestLimitBoundaryIsCompliant(t *testing.T) {
	h := newHarness(t)
	intake, analyst, _ := h.tokens()
	prepared := prepare(t, h, intake, "CL-2009", "dairy", "CHL-01")
	scheduled := h.schedule(analyst, prepared.Request.ID, prepared.SampleID, "GB5009-268-DAIRY-PB", "ICP-01")

	recorded := h.record(analyst, scheduled.Assignment.ID, 0.05, "mg/kg", true)
	if recorded.Result.Verdict != string(analysis.VerdictPass) {
		t.Fatalf("a value exactly at the limit must be compliant, got %q", recorded.Result.Verdict)
	}
	if recorded.Retest != nil {
		t.Fatalf("a compliant boundary value must not open a retest, got %d", recorded.Retest.ID)
	}
}

func TestRejectedReviewStartsNewAttempt(t *testing.T) {
	h := newHarness(t)
	intake, analyst, reviewer := h.tokens()
	prepared := prepare(t, h, intake, "CL-2010", "dairy", "CHL-01")
	scheduled := h.schedule(analyst, prepared.Request.ID, prepared.SampleID, "GB5009-268-DAIRY-PB", "ICP-01")
	h.record(analyst, scheduled.Assignment.ID, 0.01, "mg/kg", true)

	rejected := h.review(reviewer, scheduled.Assignment.ID, false, "blank contamination suspected")
	if rejected.Assignment.Status != string(analysis.AssignmentRunning) {
		t.Fatalf("a rejected review must send the assay back onto the instrument, got %q", rejected.Assignment.Status)
	}
	if rejected.Assignment.Attempt != 2 {
		t.Fatalf("expected the second attempt, got %d", rejected.Assignment.Attempt)
	}
	if rejected.Request.Status != string(assay.StatusTesting) {
		t.Fatalf("the request must stay in testing, got %q", rejected.Request.Status)
	}

	instruments := h.instruments(analyst)
	if instruments["ICP-01"].Status != string(analysis.InstrumentBusy) {
		t.Fatalf("the repeated attempt must hold the instrument again, got %q", instruments["ICP-01"].Status)
	}

	second := h.record(analyst, scheduled.Assignment.ID, 0.03, "mg/kg", true)
	if second.Result.ID == 0 {
		t.Fatal("expected the second attempt to store its own result")
	}
	accepted := h.review(reviewer, scheduled.Assignment.ID, true, "repeat within tolerance")
	if accepted.Request.Status != string(assay.StatusReviewed) {
		t.Fatalf("expected the request to be reviewed after the repeat, got %q", accepted.Request.Status)
	}

	results, err := h.store().Analysis().ResultsByRequest(context.Background(), h.laboratoryID(), prepared.Request.ID)
	if err != nil {
		t.Fatalf("read results: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("the report projection must keep one row per assignment, got %d", len(results))
	}
	if results[0].Attempt != 2 {
		t.Fatalf("expected the projection to expose the latest attempt, got %d", results[0].Attempt)
	}
}

func TestReportRejectedWhileAssayUnsettled(t *testing.T) {
	h := newHarness(t)
	intake, analyst, reviewer := h.tokens()
	prepared := prepare(t, h, intake, "CL-2011", "dairy", "CHL-01")
	h.schedule(analyst, prepared.Request.ID, prepared.SampleID, "GB5009-268-DAIRY-PB", "ICP-01")

	var envelope errorEnvelope
	status := h.request(http.MethodPost, requestPath(prepared.Request.ID, "report"), reviewer, map[string]any{}, nil, &envelope)
	h.expectError(http.StatusUnprocessableEntity, "failed_precondition", status, envelope)
}

func TestCloseRejectedBeforeReport(t *testing.T) {
	h := newHarness(t)
	intake, _, reviewer := h.tokens()
	prepared := prepare(t, h, intake, "CL-2012", "dairy", "CHL-01")

	var envelope errorEnvelope
	status := h.request(http.MethodPost, requestPath(prepared.Request.ID, "close"), reviewer, map[string]any{}, nil, &envelope)
	h.expectError(http.StatusUnprocessableEntity, "failed_precondition", status, envelope)
}

// TestCloseReleasesEveryUnitInSharedSlot reproduces the milk commission that keeps
// two sample bottles in the same chilled slot. Both bottles reserved their own
// position, so archiving the request must hand both positions back; otherwise the
// cabinet would leak one available slot per closed commission and force the intake
// desk to open the cabinet and correct the count by hand.
func TestCloseReleasesEveryUnitInSharedSlot(t *testing.T) {
	h := newHarness(t)
	intake, analyst, reviewer := h.tokens()
	slot := h.newSlot("TST-REL", 4, 2)

	created := h.createRequest(intake, "CL-2100", "dairy", "expedite")
	first := h.registerSample(intake, created.ID, slot.Code, 350)
	second := h.registerSample(intake, created.ID, slot.Code, 350)
	if first.Sample.SlotID != second.Sample.SlotID {
		t.Fatalf("both milk bottles must share the same retention slot, got %d and %d",
			first.Sample.SlotID, second.Sample.SlotID)
	}
	h.acceptRequest(intake, created.ID)

	// Drive each bottle through its own reviewed measurement so the report can be
	// issued and the request can reach the reported state required for closing. The
	// two bottles run on different instruments so both assignments can be scheduled
	// before either is reviewed; reviewing the first one settles the request into
	// the reviewed state and would otherwise block scheduling the second.
	firstAssignment := h.schedule(analyst, created.ID, first.Sample.ID, "GB5009-268-DAIRY-PB", "ICP-01").Assignment
	secondAssignment := h.schedule(analyst, created.ID, second.Sample.ID, "GB4789-2-DAIRY-APC", "INC-01").Assignment
	h.record(analyst, firstAssignment.ID, 0.02, "mg/kg", true)
	h.record(analyst, secondAssignment.ID, 120, "CFU/g", true)
	h.review(reviewer, firstAssignment.ID, true, "first bottle within limits")
	h.review(reviewer, secondAssignment.ID, true, "second bottle within limits")

	if status := h.request(http.MethodPost, requestPath(created.ID, "report"), reviewer, map[string]any{}, nil, nil); status != http.StatusCreated {
		t.Fatalf("issue report: unexpected status %d", status)
	}

	// Both positions are occupied before the close.
	before, err := h.store().Retention().SlotByCode(context.Background(), h.laboratoryID(), slot.Code)
	if err != nil {
		t.Fatalf("read slot before close: %v", err)
	}
	if before.UsedCount != 2 {
		t.Fatalf("expected two occupied positions before close, got %d", before.UsedCount)
	}

	var closed struct {
		Request      requestFixture `json:"request"`
		FreedSlots   []string       `json:"freed_slots"`
		DisposedUnit int            `json:"disposed_units"`
	}
	if status := h.request(http.MethodPost, requestPath(created.ID, "close"), reviewer, map[string]any{}, nil, &closed); status != http.StatusOK {
		t.Fatalf("close request: unexpected status %d", status)
	}
	if closed.Request.Status != string(assay.StatusClosed) {
		t.Fatalf("expected the request to be closed, got %q", closed.Request.Status)
	}
	if closed.DisposedUnit != 2 {
		t.Fatalf("expected both sample units to be disposed, got %d", closed.DisposedUnit)
	}

	// The slot must be fully available again: each bottle returned its position.
	after, err := h.store().Retention().SlotByCode(context.Background(), h.laboratoryID(), slot.Code)
	if err != nil {
		t.Fatalf("read slot after close: %v", err)
	}
	if after.UsedCount != 0 {
		t.Fatalf("the shared slot must report zero occupied positions after close, got %d", after.UsedCount)
	}
	if !after.Accepts() {
		t.Fatalf("the cabinet must accept new samples again after the commission was archived")
	}
}

func TestBatchSchedulingReportsPartialFailure(t *testing.T) {
	h := newHarness(t)
	intake, analyst, _ := h.tokens()
	prepared := prepare(t, h, intake, "CL-2013", "dairy", "CHL-01")

	var response struct {
		Items []struct {
			Index        int    `json:"index"`
			Scheduled    bool   `json:"scheduled"`
			AssignmentID int64  `json:"assignment_id"`
			Instrument   string `json:"instrument"`
			ErrorCode    string `json:"error_code"`
		} `json:"items"`
		Succeeded int `json:"succeeded"`
		Failed    int `json:"failed"`
	}
	status := h.request(http.MethodPost, "/v1/test-assignments/batch", analyst, map[string]any{
		"items": []map[string]any{
			{
				"request_id":      prepared.Request.ID,
				"sample_unit_id":  prepared.SampleID,
				"method_code":     "GB5009-268-DAIRY-PB",
				"instrument_code": "ICP-01",
			},
			{
				"request_id":      prepared.Request.ID,
				"sample_unit_id":  prepared.SampleID,
				"method_code":     "GB4789-2-DAIRY-APC",
				"instrument_code": "ICP-01",
			},
			{
				"request_id":      prepared.Request.ID,
				"sample_unit_id":  prepared.SampleID,
				"method_code":     "GB4789-2-DAIRY-APC",
				"instrument_code": "INC-01",
			},
		},
	}, nil, &response)
	if status != http.StatusMultiStatus {
		t.Fatalf("expected a multi status answer for a partially failed batch, got %d", status)
	}
	if response.Succeeded != 2 || response.Failed != 1 {
		t.Fatalf("expected two scheduled and one rejected entry, got %d and %d", response.Succeeded, response.Failed)
	}
	if !response.Items[0].Scheduled || response.Items[0].Instrument != "ICP-01" {
		t.Fatalf("the first entry must be scheduled on ICP-01, got %+v", response.Items[0])
	}
	if response.Items[1].Scheduled || response.Items[1].ErrorCode != "conflict" {
		t.Fatalf("the second entry must be reported as a conflict, got %+v", response.Items[1])
	}
	if !response.Items[2].Scheduled || response.Items[2].Instrument != "INC-01" {
		t.Fatalf("the third entry must still succeed on a free instrument, got %+v", response.Items[2])
	}

	assignments, err := h.store().Analysis().AssignmentsByRequest(context.Background(), h.laboratoryID(), prepared.Request.ID)
	if err != nil {
		t.Fatalf("read assignments: %v", err)
	}
	if len(assignments) != 2 {
		t.Fatalf("a rejected batch entry must not leave an assignment behind, got %d", len(assignments))
	}
}

// retestFixture is the wire shape of a retest order.
type retestFixture struct {
	ID         int64  `json:"id"`
	Status     string `json:"status"`
	Resolution string `json:"resolution"`
	ResolvedAt string `json:"resolved_at"`
}

// instrumentFixture is the wire shape of an instrument.
type instrumentFixture struct {
	Code               string `json:"code"`
	Status             string `json:"status"`
	CalibrationValid   bool   `json:"calibration_valid"`
	ActiveAssignmentID int64  `json:"active_assignment_id"`
	Version            int64  `json:"version"`
}

// instruments reads the instrument fleet keyed by code.
func (h *harness) instruments(token string) map[string]instrumentFixture {
	h.t.Helper()
	var response struct {
		Items []instrumentFixture `json:"items"`
	}
	if status := h.request(http.MethodGet, "/v1/instruments", token, nil, nil, &response); status != http.StatusOK {
		h.t.Fatalf("list instruments: unexpected status %d", status)
	}
	out := make(map[string]instrumentFixture, len(response.Items))
	for _, item := range response.Items {
		out[item.Code] = item
	}
	return out
}
