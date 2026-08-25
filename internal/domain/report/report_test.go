package report_test

import (
	"strings"
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
	"github.com/vance1852/foodlab-assay-control/internal/domain/report"
)

var reference = time.Date(2026, 8, 25, 9, 0, 0, 0, clock.Zone())

func reviewedResult(id int64, verdict analysis.Verdict) analysis.Result {
	reviewer := int64(9)
	reviewedAt := reference.Add(time.Hour)
	return analysis.Result{
		ID:            id,
		AssignmentID:  id * 2,
		Attempt:       1,
		MeasuredValue: 0.01,
		Unit:          "mg/kg",
		Verdict:       verdict,
		ControlPassed: true,
		RecordedBy:    2,
		RecordedAt:    reference,
		ReviewedBy:    &reviewer,
		ReviewedAt:    &reviewedAt,
	}
}

func TestConcludeCompliantAndNonCompliant(t *testing.T) {
	decision, failed, summary, err := report.Conclude([]analysis.Result{
		reviewedResult(1, analysis.VerdictPass),
		reviewedResult(2, analysis.VerdictPass),
	})
	if err != nil {
		t.Fatalf("concluding compliant results: %v", err)
	}
	if decision != report.DecisionCompliant || failed != 0 {
		t.Fatalf("expected a compliant conclusion, got %q with %d failures", decision, failed)
	}
	if !strings.Contains(summary, "0 of 2") {
		t.Fatalf("unexpected summary %q", summary)
	}

	decision, failed, summary, err = report.Conclude([]analysis.Result{
		reviewedResult(1, analysis.VerdictPass),
		reviewedResult(2, analysis.VerdictFail),
		reviewedResult(3, analysis.VerdictFail),
	})
	if err != nil {
		t.Fatalf("concluding mixed results: %v", err)
	}
	if decision != report.DecisionNonCompliant || failed != 2 {
		t.Fatalf("expected a non compliant conclusion with two failures, got %q and %d", decision, failed)
	}
	if !strings.Contains(summary, "2 of 3") {
		t.Fatalf("unexpected summary %q", summary)
	}
}

func TestConcludeRejectsIncompleteEvidence(t *testing.T) {
	if _, _, _, err := report.Conclude(nil); apperr.CodeOf(err) != apperr.CodeFailedPrecondition {
		t.Fatalf("an empty result set must be rejected, got %v", err)
	}

	unreviewed := reviewedResult(1, analysis.VerdictPass)
	unreviewed.ReviewedBy = nil
	unreviewed.ReviewedAt = nil
	if _, _, _, err := report.Conclude([]analysis.Result{unreviewed}); apperr.CodeOf(err) != apperr.CodeFailedPrecondition {
		t.Fatalf("an unreviewed measurement must block the report, got %v", err)
	}

	inconclusive := reviewedResult(2, analysis.VerdictInconclusive)
	if _, _, _, err := report.Conclude([]analysis.Result{inconclusive}); apperr.CodeOf(err) != apperr.CodeFailedPrecondition {
		t.Fatalf("an inconclusive measurement must block the report, got %v", err)
	}
}

func newDisposition() report.Disposition {
	return report.Disposition{
		ID:           1,
		LaboratoryID: 1,
		RequestID:    7,
		ReportNo:     "SHFA01-20260825-00001",
		Decision:     report.DecisionCompliant,
		Summary:      "0 of 2 reviewed assays exceeded the regulatory limit",
		TotalAssays:  2,
		FailedAssays: 0,
		IssuedBy:     9,
		IssuedAt:     reference,
	}
}

func TestDispositionValidationConsistency(t *testing.T) {
	if err := newDisposition().Validate(); err != nil {
		t.Fatalf("a complete disposition must validate: %v", err)
	}

	compliantWithFailures := newDisposition()
	compliantWithFailures.FailedAssays = 1
	if code := apperr.CodeOf(compliantWithFailures.Validate()); code != apperr.CodeConflict {
		t.Fatalf("a compliant report cannot list failures, got %q", code)
	}

	nonCompliantWithoutFailures := newDisposition()
	nonCompliantWithoutFailures.Decision = report.DecisionNonCompliant
	if code := apperr.CodeOf(nonCompliantWithoutFailures.Validate()); code != apperr.CodeConflict {
		t.Fatalf("a non compliant report must list a failure, got %q", code)
	}

	tooManyFailures := newDisposition()
	tooManyFailures.Decision = report.DecisionNonCompliant
	tooManyFailures.FailedAssays = 3
	if err := tooManyFailures.Validate(); err == nil {
		t.Fatal("more failures than covered assays must be rejected")
	}

	invalid := map[string]func(*report.Disposition){
		"missing laboratory": func(d *report.Disposition) { d.LaboratoryID = 0 },
		"missing request":    func(d *report.Disposition) { d.RequestID = 0 },
		"missing report no":  func(d *report.Disposition) { d.ReportNo = " " },
		"unknown decision":   func(d *report.Disposition) { d.Decision = report.Decision("pending") },
		"no coverage":        func(d *report.Disposition) { d.TotalAssays = 0 },
		"missing reviewer":   func(d *report.Disposition) { d.IssuedBy = 0 },
		"missing timestamp":  func(d *report.Disposition) { d.IssuedAt = time.Time{} },
	}
	for name, mutate := range invalid {
		candidate := newDisposition()
		mutate(&candidate)
		if err := candidate.Validate(); err == nil {
			t.Fatalf("%s must be rejected", name)
		}
	}
}

func TestDecisionParsing(t *testing.T) {
	if decision, err := report.ParseDecision(" Non_Compliant "); err != nil || decision != report.DecisionNonCompliant {
		t.Fatalf("expected a normalised decision, got %q (%v)", decision, err)
	}
	if _, err := report.ParseDecision("under_review"); err == nil {
		t.Fatal("an unknown decision must be rejected")
	}
}

func TestReportNumberFormat(t *testing.T) {
	number := report.FormatReportNo("shfa01", reference, 42)
	if number != "SHFA01-20260825-00042" {
		t.Fatalf("unexpected report number %q", number)
	}
	other := report.FormatReportNo("shfa01", reference, 43)
	if other == number {
		t.Fatal("report numbers must be unique per sequence value")
	}
}
