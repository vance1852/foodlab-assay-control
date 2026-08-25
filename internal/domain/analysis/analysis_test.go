package analysis_test

import (
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
)

var reference = time.Date(2026, 8, 25, 9, 0, 0, 0, clock.Zone())

func newMethod() analysis.Method {
	return analysis.Method{
		ID:              5,
		Code:            "GB5009-268-DAIRY-PB",
		Name:            "Lead in dairy products",
		Matrix:          "dairy",
		Analyte:         "lead",
		LimitValue:      0.05,
		Unit:            "mg/kg",
		TurnaroundHours: 48,
		Active:          true,
		CreatedAt:       reference,
	}
}

func TestMethodJudgeUsesInclusiveLimit(t *testing.T) {
	method := newMethod()

	verdict, err := method.Judge(0.049, "mg/kg")
	if err != nil || verdict != analysis.VerdictPass {
		t.Fatalf("a value below the limit is compliant, got %q (%v)", verdict, err)
	}
	verdict, err = method.Judge(0.05, "mg/kg")
	if err != nil || verdict != analysis.VerdictPass {
		t.Fatalf("a value at the limit is compliant, got %q (%v)", verdict, err)
	}
	verdict, err = method.Judge(0.0501, "mg/kg")
	if err != nil || verdict != analysis.VerdictFail {
		t.Fatalf("a value above the limit is not compliant, got %q (%v)", verdict, err)
	}
	verdict, err = method.Judge(0, "mg/kg")
	if err != nil || verdict != analysis.VerdictPass {
		t.Fatalf("a non detected analyte is compliant, got %q (%v)", verdict, err)
	}
}

func TestMethodJudgeRejectsBadInput(t *testing.T) {
	method := newMethod()

	if _, err := method.Judge(0.01, "ug/kg"); apperr.CodeOf(err) != apperr.CodeInvalidArgument {
		t.Fatalf("a unit mismatch must be an invalid argument, got %v", err)
	}
	if _, err := method.Judge(0.01, " MG/KG "); err != nil {
		t.Fatalf("units must be compared case insensitively after trimming: %v", err)
	}
	if _, err := method.Judge(-0.01, "mg/kg"); apperr.CodeOf(err) != apperr.CodeInvalidArgument {
		t.Fatalf("a negative measurement must be rejected, got %v", err)
	}
}

func TestMethodDeadlineHonoursTheTighterAllowance(t *testing.T) {
	method := newMethod()

	// The contractual allowance is tighter than the method turnaround.
	deadline := method.Deadline(reference, 12*time.Hour)
	if !deadline.Equal(reference.Add(12 * time.Hour)) {
		t.Fatalf("expected the request allowance to win, got %s", deadline)
	}

	// The method turnaround is tighter than the allowance.
	deadline = method.Deadline(reference, 120*time.Hour)
	if !deadline.Equal(reference.Add(48 * time.Hour)) {
		t.Fatalf("expected the method turnaround to win, got %s", deadline)
	}
}

func TestMethodValidation(t *testing.T) {
	cases := map[string]func(*analysis.Method){
		"missing code":        func(m *analysis.Method) { m.Code = " " },
		"missing name":        func(m *analysis.Method) { m.Name = "" },
		"missing analyte":     func(m *analysis.Method) { m.Analyte = "" },
		"missing unit":        func(m *analysis.Method) { m.Unit = "" },
		"zero limit":          func(m *analysis.Method) { m.LimitValue = 0 },
		"negative limit":      func(m *analysis.Method) { m.LimitValue = -1 },
		"zero turnaround":     func(m *analysis.Method) { m.TurnaroundHours = 0 },
		"negative turnaround": func(m *analysis.Method) { m.TurnaroundHours = -4 },
	}
	for name, mutate := range cases {
		method := newMethod()
		mutate(&method)
		if err := method.Validate(); err == nil {
			t.Fatalf("%s must be rejected", name)
		}
	}
	if _, err := analysis.ParseVerdict("PASS"); err != nil {
		t.Fatalf("a known verdict must parse: %v", err)
	}
	if _, err := analysis.ParseVerdict("probably_fine"); err == nil {
		t.Fatal("an unknown verdict must be rejected")
	}
}

func newInstrument() analysis.Instrument {
	return analysis.Instrument{
		ID:               3,
		LaboratoryID:     1,
		Code:             "ICP-01",
		Model:            "ICP-MS 7900",
		Status:           analysis.InstrumentIdle,
		CalibrationDueAt: reference.Add(30 * 24 * time.Hour),
		Version:          1,
		UpdatedAt:        reference,
	}
}

func TestInstrumentCalibrationBoundary(t *testing.T) {
	instrument := newInstrument()

	if !instrument.CalibrationValid(instrument.CalibrationDueAt.Add(-time.Second)) {
		t.Fatal("a calibration is valid one second before it is due")
	}
	if instrument.CalibrationValid(instrument.CalibrationDueAt) {
		t.Fatal("a calibration is no longer valid at its due instant")
	}
	if err := instrument.EnsureAssignable(instrument.CalibrationDueAt); apperr.CodeOf(err) != apperr.CodeFailedPrecondition {
		t.Fatalf("an expired calibration must block scheduling, got %v", err)
	}
	if err := instrument.EnsureAssignable(reference); err != nil {
		t.Fatalf("a calibrated idle instrument must be assignable: %v", err)
	}
}

func TestInstrumentExclusiveOccupation(t *testing.T) {
	instrument := newInstrument()
	if err := instrument.Occupy(42, reference); err != nil {
		t.Fatalf("occupying an idle instrument: %v", err)
	}
	if instrument.Status != analysis.InstrumentBusy {
		t.Fatalf("expected a busy instrument, got %q", instrument.Status)
	}
	if instrument.ActiveAssignmentID == nil || *instrument.ActiveAssignmentID != 42 {
		t.Fatalf("expected the assignment to be bound, got %v", instrument.ActiveAssignmentID)
	}
	if err := instrument.Validate(); err != nil {
		t.Fatalf("a busy instrument with an assignment must be valid: %v", err)
	}

	if err := instrument.Occupy(43, reference); apperr.CodeOf(err) != apperr.CodeConflict {
		t.Fatalf("a busy instrument must not take a second assay, got %v", err)
	}
	if err := instrument.Release(43, reference); apperr.CodeOf(err) != apperr.CodeConflict {
		t.Fatalf("only the holding assignment may release the instrument, got %v", err)
	}
	if err := instrument.Release(42, reference); err != nil {
		t.Fatalf("releasing the instrument: %v", err)
	}
	if instrument.Status != analysis.InstrumentIdle || instrument.ActiveAssignmentID != nil {
		t.Fatalf("expected an idle unbound instrument, got %+v", instrument)
	}
	if err := instrument.Release(42, reference); apperr.CodeOf(err) != apperr.CodeFailedPrecondition {
		t.Fatalf("releasing an idle instrument must be a precondition failure, got %v", err)
	}
}

func TestInstrumentMaintenanceAndValidation(t *testing.T) {
	instrument := newInstrument()
	instrument.Status = analysis.InstrumentMaintenance
	if err := instrument.EnsureAssignable(reference); apperr.CodeOf(err) != apperr.CodeFailedPrecondition {
		t.Fatalf("an instrument under maintenance must not be assignable, got %v", err)
	}
	if err := instrument.Occupy(1, reference); err == nil {
		t.Fatal("an instrument under maintenance must not be occupied")
	}

	busyWithout := newInstrument()
	busyWithout.Status = analysis.InstrumentBusy
	if err := busyWithout.Validate(); apperr.CodeOf(err) != apperr.CodeConflict {
		t.Fatalf("a busy instrument without an assignment is inconsistent, got %v", err)
	}

	idleWith := newInstrument()
	bound := int64(9)
	idleWith.ActiveAssignmentID = &bound
	if err := idleWith.Validate(); apperr.CodeOf(err) != apperr.CodeConflict {
		t.Fatalf("an idle instrument holding an assignment is inconsistent, got %v", err)
	}

	unknown := newInstrument()
	unknown.Status = analysis.InstrumentStatus("warming_up")
	if err := unknown.Validate(); apperr.CodeOf(err) != apperr.CodeInvalidArgument {
		t.Fatalf("an unknown instrument status must be rejected, got %v", err)
	}
}

func newAssignment() analysis.Assignment {
	return analysis.Assignment{
		ID:           21,
		LaboratoryID: 1,
		RequestID:    7,
		SampleUnitID: 11,
		MethodID:     5,
		AnalystID:    2,
		InstrumentID: 3,
		Status:       analysis.AssignmentScheduled,
		Attempt:      1,
		Version:      1,
		ScheduledAt:  reference,
		DueAt:        reference.Add(24 * time.Hour),
		UpdatedAt:    reference,
	}
}

func TestAssignmentLifecycle(t *testing.T) {
	assignment := newAssignment()
	if err := assignment.Start(reference.Add(time.Minute)); err != nil {
		t.Fatalf("starting the assay: %v", err)
	}
	if assignment.StartedAt == nil {
		t.Fatal("the start timestamp must be recorded")
	}
	if err := assignment.Measure(reference.Add(time.Hour)); err != nil {
		t.Fatalf("measuring: %v", err)
	}
	if assignment.MeasuredAt == nil {
		t.Fatal("the measurement timestamp must be recorded")
	}
	if assignment.Status.Settled() {
		t.Fatal("a measured assay is not settled before review")
	}
	if err := assignment.Review(reference.Add(2 * time.Hour)); err != nil {
		t.Fatalf("reviewing: %v", err)
	}
	if !assignment.Status.Settled() {
		t.Fatal("a reviewed assay is settled")
	}
	if err := assignment.Review(reference.Add(3 * time.Hour)); err == nil {
		t.Fatal("a reviewed assay cannot be reviewed again")
	}
}

func TestAssignmentRepeatIncrementsAttempt(t *testing.T) {
	assignment := newAssignment()
	if err := assignment.Start(reference); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := assignment.Measure(reference.Add(time.Hour)); err != nil {
		t.Fatalf("measure: %v", err)
	}
	if err := assignment.Repeat(reference.Add(2 * time.Hour)); err != nil {
		t.Fatalf("repeating a rejected measurement: %v", err)
	}
	if assignment.Attempt != 2 {
		t.Fatalf("expected the second attempt, got %d", assignment.Attempt)
	}
	if assignment.MeasuredAt != nil {
		t.Fatal("a repeated attempt must clear the previous measurement timestamp")
	}
	if assignment.Status != analysis.AssignmentRunning {
		t.Fatalf("expected the assay to run again, got %q", assignment.Status)
	}
}

func TestAssignmentIllegalTransitions(t *testing.T) {
	scheduled := newAssignment()
	if err := scheduled.Measure(reference); apperr.CodeOf(err) != apperr.CodeFailedPrecondition {
		t.Fatalf("a scheduled assay must start before it is measured, got %v", err)
	}
	if err := scheduled.Review(reference); err == nil {
		t.Fatal("a scheduled assay cannot be reviewed")
	}

	voided := newAssignment()
	if err := voided.Void(reference); err != nil {
		t.Fatalf("voiding a scheduled assay: %v", err)
	}
	if !voided.Status.Settled() {
		t.Fatal("a voided assay is settled")
	}
	if err := voided.Start(reference); err == nil {
		t.Fatal("a voided assay is terminal")
	}
}

func TestAssignmentOverdueAndValidation(t *testing.T) {
	assignment := newAssignment()
	if assignment.Overdue(assignment.DueAt.Add(-time.Second)) {
		t.Fatal("an assay is not overdue before its deadline")
	}
	if !assignment.Overdue(assignment.DueAt) {
		t.Fatal("an assay is overdue at its deadline")
	}
	if err := assignment.Review(reference); err == nil {
		if assignment.Overdue(assignment.DueAt.Add(time.Hour)) {
			t.Fatal("a settled assay is never overdue")
		}
	}

	cases := map[string]func(*analysis.Assignment){
		"missing laboratory": func(a *analysis.Assignment) { a.LaboratoryID = 0 },
		"missing request":    func(a *analysis.Assignment) { a.RequestID = 0 },
		"missing unit":       func(a *analysis.Assignment) { a.SampleUnitID = 0 },
		"missing method":     func(a *analysis.Assignment) { a.MethodID = 0 },
		"missing analyst":    func(a *analysis.Assignment) { a.AnalystID = 0 },
		"missing instrument": func(a *analysis.Assignment) { a.InstrumentID = 0 },
		"zero attempt":       func(a *analysis.Assignment) { a.Attempt = 0 },
		"unknown status":     func(a *analysis.Assignment) { a.Status = analysis.AssignmentStatus("paused") },
		"missing schedule":   func(a *analysis.Assignment) { a.ScheduledAt = time.Time{} },
		"deadline before schedule": func(a *analysis.Assignment) {
			a.DueAt = a.ScheduledAt.Add(-time.Hour)
		},
	}
	for name, mutate := range cases {
		candidate := newAssignment()
		mutate(&candidate)
		if err := candidate.Validate(); err == nil {
			t.Fatalf("%s must be rejected", name)
		}
	}
	if _, err := analysis.ParseAssignmentStatus("measured"); err != nil {
		t.Fatalf("a known assignment status must parse: %v", err)
	}
	if _, err := analysis.ParseAssignmentStatus("hibernating"); err == nil {
		t.Fatal("an unknown assignment status must be rejected")
	}
}

func newResult() analysis.Result {
	return analysis.Result{
		ID:            31,
		AssignmentID:  21,
		Attempt:       1,
		MeasuredValue: 0.02,
		Unit:          "mg/kg",
		Verdict:       analysis.VerdictPass,
		ControlPassed: true,
		RecordedBy:    2,
		RecordedAt:    reference,
	}
}

func TestResultRetestRules(t *testing.T) {
	compliant := newResult()
	if compliant.RequiresRetest() {
		t.Fatal("a compliant result with a passing control needs no retest")
	}

	failed := newResult()
	failed.Verdict = analysis.VerdictFail
	if !failed.RequiresRetest() {
		t.Fatal("an out-of-limit result must trigger a retest")
	}

	inconclusive := newResult()
	inconclusive.Verdict = analysis.VerdictInconclusive
	if !inconclusive.RequiresRetest() {
		t.Fatal("an inconclusive result must trigger a retest")
	}

	controlFailed := newResult()
	controlFailed.ControlPassed = false
	if !controlFailed.RequiresRetest() {
		t.Fatal("a failed quality control must trigger a retest even for a compliant value")
	}
}

func TestResultReviewLifecycle(t *testing.T) {
	result := newResult()
	if result.Reviewed() {
		t.Fatal("a fresh result is not reviewed")
	}
	if err := result.Accept(0, "note", reference); apperr.CodeOf(err) != apperr.CodeInvalidArgument {
		t.Fatalf("an unidentified reviewer must be rejected, got %v", err)
	}
	if err := result.Accept(9, "  peak checked  ", reference); err != nil {
		t.Fatalf("accepting the result: %v", err)
	}
	if !result.Reviewed() {
		t.Fatal("an accepted result is reviewed")
	}
	if result.ReviewNote != "peak checked" {
		t.Fatalf("the review note must be trimmed, got %q", result.ReviewNote)
	}
	if err := result.Accept(9, "again", reference); apperr.CodeOf(err) != apperr.CodeFailedPrecondition {
		t.Fatalf("a reviewed result cannot be accepted twice, got %v", err)
	}
}

func TestResultValidation(t *testing.T) {
	cases := map[string]func(*analysis.Result){
		"missing assignment": func(r *analysis.Result) { r.AssignmentID = 0 },
		"zero attempt":       func(r *analysis.Result) { r.Attempt = 0 },
		"negative value":     func(r *analysis.Result) { r.MeasuredValue = -1 },
		"missing unit":       func(r *analysis.Result) { r.Unit = " " },
		"unknown verdict":    func(r *analysis.Result) { r.Verdict = analysis.Verdict("maybe") },
		"missing analyst":    func(r *analysis.Result) { r.RecordedBy = 0 },
		"missing timestamp":  func(r *analysis.Result) { r.RecordedAt = time.Time{} },
	}
	for name, mutate := range cases {
		candidate := newResult()
		mutate(&candidate)
		if err := candidate.Validate(); err == nil {
			t.Fatalf("%s must be rejected", name)
		}
	}
}

func TestRetestOrderResolution(t *testing.T) {
	order := analysis.RetestOrder{
		ID:           41,
		LaboratoryID: 1,
		RequestID:    7,
		AssignmentID: 21,
		Reason:       "lead measured 0.08 mg/kg above the limit of 0.05 mg/kg",
		Status:       analysis.RetestOpen,
		OpenedBy:     2,
		OpenedAt:     reference,
	}
	if err := order.Validate(); err != nil {
		t.Fatalf("a complete retest order must validate: %v", err)
	}
	if !order.Pending() {
		t.Fatal("an open retest order is pending")
	}

	if err := order.Resolve(analysis.RetestOpen, 9, "note", reference); apperr.CodeOf(err) != apperr.CodeInvalidArgument {
		t.Fatalf("a retest order cannot be closed as open, got %v", err)
	}
	if err := order.Resolve(analysis.RetestResolved, 9, "  ", reference); apperr.CodeOf(err) != apperr.CodeInvalidArgument {
		t.Fatalf("a resolution must be documented, got %v", err)
	}
	if err := order.Resolve(analysis.RetestResolved, 0, "confirmed", reference); apperr.CodeOf(err) != apperr.CodeInvalidArgument {
		t.Fatalf("an unidentified reviewer must be rejected, got %v", err)
	}
	if err := order.Resolve(analysis.RetestResolved, 9, "second portion confirmed the finding", reference); err != nil {
		t.Fatalf("resolving the order: %v", err)
	}
	if order.Pending() {
		t.Fatal("a resolved order is no longer pending")
	}
	if order.ResolvedBy == nil || order.ResolvedAt == nil {
		t.Fatal("the resolution must record the reviewer and the timestamp")
	}
	if err := order.Resolve(analysis.RetestRejected, 9, "changed my mind", reference); apperr.CodeOf(err) != apperr.CodeFailedPrecondition {
		t.Fatalf("a closed order cannot be resolved again, got %v", err)
	}
}

func TestRetestOrderValidation(t *testing.T) {
	base := analysis.RetestOrder{
		LaboratoryID: 1,
		RequestID:    7,
		AssignmentID: 21,
		Reason:       "control failure",
		Status:       analysis.RetestOpen,
		OpenedBy:     2,
		OpenedAt:     reference,
	}
	missingReason := base
	missingReason.Reason = " "
	if err := missingReason.Validate(); err == nil {
		t.Fatal("a retest order without a reason must be rejected")
	}
	missingRequest := base
	missingRequest.RequestID = 0
	if err := missingRequest.Validate(); err == nil {
		t.Fatal("a retest order without a request must be rejected")
	}
	unknownStatus := base
	unknownStatus.Status = analysis.RetestStatus("escalated")
	if err := unknownStatus.Validate(); err == nil {
		t.Fatal("an unknown retest status must be rejected")
	}
}
