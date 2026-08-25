package apptest

import (
	"context"
	"net/http"
	"testing"

	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
	"github.com/vance1852/foodlab-assay-control/internal/domain/audit"
	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
)

// TestRejectedIssuanceDoesNotNotifyTheClient checks that a report which is refused
// because a retest is still open leaves no client notification, no audit entry and
// no report number behind, while the issuance after the adjudication informs the
// client exactly once.
func TestRejectedIssuanceDoesNotNotifyTheClient(t *testing.T) {
	h := newHarness(t)
	officer, analyst, reviewer := h.tokens()
	prepared := prepare(t, h, officer, "CL-ANNOUNCE-01", "grain", "AMB-01")

	scheduled := h.schedule(analyst, prepared.Request.ID, prepared.SampleID, "GB5009-22-GRAIN-AFB1", "LC-01")
	recorded := h.record(analyst, scheduled.Assignment.ID, 9.1, "ug/kg", true)
	if recorded.Retest == nil {
		t.Fatalf("an out-of-limit finding must open a retest order, got %+v", recorded.Result)
	}
	h.review(reviewer, scheduled.Assignment.ID, true, "finding confirmed against the calibration curve")

	var blocked errorEnvelope
	blockedStatus := h.request(http.MethodPost, requestPath(prepared.Request.ID, "report"), reviewer, map[string]any{}, nil, &blocked)
	if blockedStatus != http.StatusUnprocessableEntity {
		t.Fatalf("issuance with an open retest must be refused, got status %d (code %q)", blockedStatus, blocked.Error.Code)
	}

	pendingJobs, err := h.store().Notifications().ListByKind(context.Background(), h.laboratoryID(), notify.KindReportIssued)
	if err != nil {
		t.Fatalf("read report notifications: %v", err)
	}
	if len(pendingJobs) != 0 {
		t.Fatalf("a refused issuance queued %d client notifications", len(pendingJobs))
	}
	issuedEvents, err := h.store().Audit().CountByAction(context.Background(), h.laboratoryID(), audit.ActionReportIssued)
	if err != nil {
		t.Fatalf("count report audit events: %v", err)
	}
	if issuedEvents != 0 {
		t.Fatalf("a refused issuance recorded %d report audit events", issuedEvents)
	}
	stored, err := h.store().Requests().RequestByID(context.Background(), h.laboratoryID(), prepared.Request.ID)
	if err != nil {
		t.Fatalf("read the request after the refused issuance: %v", err)
	}
	if stored.Status != assay.StatusReviewed {
		t.Fatalf("the refused issuance moved the request to %q", stored.Status)
	}
	if stored.ReportNo != "" {
		t.Fatalf("the refused issuance assigned report number %q", stored.ReportNo)
	}

	resolvePath := requestPath(prepared.Request.ID, "retests/"+itoa(recorded.Retest.ID)+"/resolve")
	var resolved retestFixture
	if status := h.request(http.MethodPost, resolvePath, reviewer, map[string]any{
		"resolved":   true,
		"resolution": "client informed and the batch was withdrawn from sale",
	}, nil, &resolved); status != http.StatusOK {
		t.Fatalf("resolve retest: unexpected status %d", status)
	}
	if resolved.Status != string(analysis.RetestResolved) {
		t.Fatalf("expected a resolved retest order, got %q", resolved.Status)
	}

	var issued struct {
		Disposition struct {
			ReportNo string `json:"report_no"`
			Decision string `json:"decision"`
		} `json:"disposition"`
		Request requestFixture `json:"request"`
	}
	if status := h.request(http.MethodPost, requestPath(prepared.Request.ID, "report"), reviewer, map[string]any{}, nil, &issued); status != http.StatusCreated {
		t.Fatalf("the report must be issuable after the adjudication, got status %d", status)
	}
	if issued.Request.Status != string(assay.StatusReported) {
		t.Fatalf("expected the request to be reported, got %q", issued.Request.Status)
	}
	if issued.Disposition.ReportNo == "" || issued.Disposition.Decision != "non_compliant" {
		t.Fatalf("unexpected disposition: %+v", issued.Disposition)
	}

	deliveredJobs, err := h.store().Notifications().ListByKind(context.Background(), h.laboratoryID(), notify.KindReportIssued)
	if err != nil {
		t.Fatalf("read report notifications after issuance: %v", err)
	}
	if len(deliveredJobs) != 1 {
		t.Fatalf("the client must be notified exactly once, got %d notifications", len(deliveredJobs))
	}
}
