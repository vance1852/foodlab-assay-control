package apptest

import (
	"context"
	"net/http"
	"testing"

	"github.com/vance1852/foodlab-assay-control/internal/idempotency"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
)

// TestUnfinishedIntakeKeyDoesNotCreateSecondRequest checks the retry contract of the
// intake endpoint: while a submission with the same key has not produced a response
// yet, a retry must be refused instead of registering a second inspection request,
// and once the first attempt is completed the stored answer is replayed.
func TestUnfinishedIntakeKeyDoesNotCreateSecondRequest(t *testing.T) {
	h := newHarness(t)
	officer := h.login("intake.officer")
	const key = "intake-retry-3391"
	const body = `{"client_code":"CL-RETRY-01","client_name":"Ruiyuan Dairy","product_name":"sterilised milk 1L","food_category":"dairy","priority":"routine"}`

	reserved, owned, err := h.store().Idempotency().Reserve(context.Background(), repository.IdempotencyRecord{
		LaboratoryID: h.laboratoryID(),
		Method:       http.MethodPost,
		Path:         "/v1/assay-requests",
		Key:          key,
		Fingerprint:  idempotency.Fingerprint([]byte(body)),
		Status:       "in_progress",
		CreatedAt:    h.clock.Now(),
	})
	if err != nil || !owned {
		t.Fatalf("seed the unfinished reservation: owned=%v err=%v", owned, err)
	}
	if reserved.Status != "in_progress" {
		t.Fatalf("expected an unfinished reservation, got %q", reserved.Status)
	}

	retry := h.rawRequest(http.MethodPost, "/v1/assay-requests", officer, body, map[string]string{
		"Content-Type":         "application/json",
		idempotency.HeaderName: key,
	})
	if retry.Code != http.StatusConflict {
		t.Fatalf("a retry of an unfinished submission must be refused with 409, got %d: %s", retry.Code, retry.Body.String())
	}

	var page struct {
		Total int `json:"total"`
	}
	if status := h.request(http.MethodGet, "/v1/assay-requests", officer, nil, nil, &page); status != http.StatusOK {
		t.Fatalf("list requests: unexpected status %d", status)
	}
	if page.Total != 0 {
		t.Fatalf("the refused retry registered %d inspection requests", page.Total)
	}

	if err := h.store().Idempotency().Complete(context.Background(), reserved.ID,
		`{"id":9001,"code":"SHFA01-RQ-RETRY-0001"}`, h.clock.Now()); err != nil {
		t.Fatalf("complete the first attempt: %v", err)
	}
	replay := h.rawRequest(http.MethodPost, "/v1/assay-requests", officer, body, map[string]string{
		"Content-Type":         "application/json",
		idempotency.HeaderName: key,
	})
	if replay.Code != http.StatusOK {
		t.Fatalf("a completed submission must be replayed with 200, got %d", replay.Code)
	}
	if replay.Body.String() != `{"id":9001,"code":"SHFA01-RQ-RETRY-0001"}` {
		t.Fatalf("unexpected replayed body: %s", replay.Body.String())
	}

	fresh := h.rawRequest(http.MethodPost, "/v1/assay-requests", officer, body, map[string]string{
		"Content-Type":         "application/json",
		idempotency.HeaderName: "intake-retry-3392",
	})
	if fresh.Code != http.StatusCreated {
		t.Fatalf("a submission with a new key must be registered, got %d: %s", fresh.Code, fresh.Body.String())
	}
	if status := h.request(http.MethodGet, "/v1/assay-requests", officer, nil, nil, &page); status != http.StatusOK {
		t.Fatalf("list requests after the fresh submission: unexpected status %d", status)
	}
	if page.Total != 1 {
		t.Fatalf("expected exactly one registered request, got %d", page.Total)
	}
}
