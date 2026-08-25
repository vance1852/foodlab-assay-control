package apptest

import (
	"context"
	"net/http"
	"testing"

	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
)

// TestRequestStaysInTestingUntilEveryAssayIsReviewed checks the review milestone of
// a request that carries two accredited assays: accepting the first measurement must
// not advertise the file as reviewed, and only after the second review may the
// report cover both assays.
func TestRequestStaysInTestingUntilEveryAssayIsReviewed(t *testing.T) {
	h := newHarness(t)
	officer, analyst, reviewer := h.tokens()
	prepared := prepare(t, h, officer, "CL-TWOASSAY-01", "dairy", "CHL-01")

	metals := h.schedule(analyst, prepared.Request.ID, prepared.SampleID, "GB5009-268-DAIRY-PB", "ICP-01")
	microbiology := h.schedule(analyst, prepared.Request.ID, prepared.SampleID, "GB4789-2-DAIRY-APC", "INC-01")
	if metals.Assignment.ID == microbiology.Assignment.ID {
		t.Fatalf("expected two independent assays, got %d twice", metals.Assignment.ID)
	}

	h.record(analyst, metals.Assignment.ID, 0.02, "mg/kg", true)
	h.record(analyst, microbiology.Assignment.ID, 900, "CFU/g", true)

	firstReview := h.review(reviewer, metals.Assignment.ID, true, "metal scan verified against the calibration curve")
	if firstReview.Request.Status != string(assay.StatusTesting) {
		t.Fatalf("after one of two reviews the request must stay in testing, got %q", firstReview.Request.Status)
	}

	stored, err := h.store().Requests().RequestByID(context.Background(), h.laboratoryID(), prepared.Request.ID)
	if err != nil {
		t.Fatalf("read the request after the first review: %v", err)
	}
	if stored.Status != assay.StatusTesting {
		t.Fatalf("the persisted request advanced too early: %q", stored.Status)
	}

	var blocked errorEnvelope
	blockedStatus := h.request(http.MethodPost, requestPath(prepared.Request.ID, "report"), reviewer, map[string]any{}, nil, &blocked)
	if blockedStatus != http.StatusUnprocessableEntity {
		t.Fatalf("a report must not be issuable while one assay is unreviewed, got status %d (code %q)",
			blockedStatus, blocked.Error.Code)
	}

	secondReview := h.review(reviewer, microbiology.Assignment.ID, true, "plate count within the accredited range")
	if secondReview.Request.Status != string(assay.StatusReviewed) {
		t.Fatalf("after both reviews the request must be reviewed, got %q", secondReview.Request.Status)
	}

	var issued struct {
		Disposition struct {
			Decision     string `json:"decision"`
			TotalAssays  int    `json:"total_assays"`
			FailedAssays int    `json:"failed_assays"`
		} `json:"disposition"`
		Request requestFixture `json:"request"`
	}
	if status := h.request(http.MethodPost, requestPath(prepared.Request.ID, "report"), reviewer, map[string]any{}, nil, &issued); status != http.StatusCreated {
		t.Fatalf("the report must be issuable once both assays are reviewed, got status %d", status)
	}
	if issued.Disposition.TotalAssays != 2 {
		t.Fatalf("the report must cover both assays, got %d", issued.Disposition.TotalAssays)
	}
	if issued.Disposition.FailedAssays != 0 || issued.Disposition.Decision != "compliant" {
		t.Fatalf("unexpected disposition: %+v", issued.Disposition)
	}
}
