package apptest

import (
	"context"
	"net/http"
	"testing"

	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
	"github.com/vance1852/foodlab-assay-control/internal/domain/audit"
)

func TestIntakeChainStoresSamplesAndAcceptsRequest(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")

	created := h.createRequest(intake, "CL-1001", "dairy", "expedite")
	if created.Status != string(assay.StatusDraft) {
		t.Fatalf("expected a draft request, got %q", created.Status)
	}
	if created.IntakeChannel != "courier" {
		t.Fatalf("expected the courier intake channel, got %q", created.IntakeChannel)
	}
	if created.Code == "" {
		t.Fatal("expected the request to carry a business code")
	}

	registered := h.registerSample(intake, created.ID, "CHL-01", 400)
	if registered.Sample.Status != string(assay.SampleInStorage) {
		t.Fatalf("expected the unit to be stored, got %q", registered.Sample.Status)
	}
	if registered.Slot.UsedCount != 1 {
		t.Fatalf("expected one occupied position, got %d", registered.Slot.UsedCount)
	}
	if registered.Slot.Free != registered.Slot.Capacity-1 {
		t.Fatalf("expected %d free positions, got %d", registered.Slot.Capacity-1, registered.Slot.Free)
	}

	accepted := h.acceptRequest(intake, created.ID)
	if accepted.Status != string(assay.StatusAccepted) {
		t.Fatalf("expected an accepted request, got %q", accepted.Status)
	}
	if accepted.Version <= created.Version {
		t.Fatalf("expected the version to advance past %d, got %d", created.Version, accepted.Version)
	}

	events, err := h.store().Audit().ListByObject(context.Background(), h.laboratoryID(), "assay_request", itoa(created.ID))
	if err != nil {
		t.Fatalf("read audit trail: %v", err)
	}
	actions := make([]string, 0, len(events))
	for _, event := range events {
		actions = append(actions, event.Action)
		if event.RequestID == "" {
			t.Fatalf("audit event %s is missing the correlation id", event.Action)
		}
		if event.ActorRole == "" {
			t.Fatalf("audit event %s is missing the actor role", event.Action)
		}
	}
	if len(actions) != 2 || actions[0] != audit.ActionRequestCreated || actions[1] != audit.ActionRequestAccepted {
		t.Fatalf("unexpected audit trail: %v", actions)
	}
}

func TestAcceptRejectedWithoutStoredSample(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	created := h.createRequest(intake, "CL-1002", "dairy", "routine")

	var envelope errorEnvelope
	status := h.request(http.MethodPost, requestPath(created.ID, "accept"), intake, map[string]any{}, nil, &envelope)
	h.expectError(http.StatusUnprocessableEntity, "failed_precondition", status, envelope)

	var detail struct {
		Request requestFixture `json:"request"`
	}
	if status := h.request(http.MethodGet, requestPath(created.ID, ""), intake, nil, nil, &detail); status != http.StatusOK {
		t.Fatalf("read request: unexpected status %d", status)
	}
	if detail.Request.Status != string(assay.StatusDraft) {
		t.Fatalf("a rejected acceptance must leave the request in draft, got %q", detail.Request.Status)
	}
}

func TestRetentionCapacityExhaustionIsReported(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	slot := h.newSlot("TST-CAP1", 4, 1)

	first := h.createRequest(intake, "CL-1003", "dairy", "routine")
	h.registerSample(intake, first.ID, slot.Code, 300)

	second := h.createRequest(intake, "CL-1003", "dairy", "routine")
	var envelope errorEnvelope
	status := h.request(http.MethodPost, requestPath(second.ID, "samples"), intake, map[string]any{
		"description": "second carton",
		"mass_grams":  300,
		"slot_code":   slot.Code,
	}, nil, &envelope)
	h.expectError(http.StatusTooManyRequests, "resource_exhausted", status, envelope)

	// The failed registration must not have created a sample unit, because the
	// whole operation runs in one transaction.
	units, err := h.store().Samples().SampleUnitsByRequest(context.Background(), h.laboratoryID(), second.ID)
	if err != nil {
		t.Fatalf("read sample units: %v", err)
	}
	if len(units) != 0 {
		t.Fatalf("expected no stored unit after the exhausted slot, got %d", len(units))
	}
	stored, err := h.store().Retention().SlotByCode(context.Background(), h.laboratoryID(), slot.Code)
	if err != nil {
		t.Fatalf("read slot: %v", err)
	}
	if stored.UsedCount != 1 {
		t.Fatalf("expected the slot to stay at one occupied position, got %d", stored.UsedCount)
	}
	if stored.Status != "full" {
		t.Fatalf("expected the slot to be reported as full, got %q", stored.Status)
	}
}

func TestFrozenCategoryRejectsAmbientSlot(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	created := h.createRequest(intake, "CL-1004", "frozen_food", "routine")

	var envelope errorEnvelope
	status := h.request(http.MethodPost, requestPath(created.ID, "samples"), intake, map[string]any{
		"description": "frozen dumplings",
		"mass_grams":  500,
		"slot_code":   "AMB-01",
	}, nil, &envelope)
	h.expectError(http.StatusUnprocessableEntity, "failed_precondition", status, envelope)

	accepted := h.registerSample(intake, created.ID, "FRZ-01", 500)
	if accepted.Slot.Code != "FRZ-01" {
		t.Fatalf("expected the frozen slot to accept the unit, got %q", accepted.Slot.Code)
	}
}

func TestSampleMassBoundariesRejected(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	created := h.createRequest(intake, "CL-1005", "grain", "routine")

	for _, mass := range []int{0, 49, 20001} {
		var envelope errorEnvelope
		status := h.request(http.MethodPost, requestPath(created.ID, "samples"), intake, map[string]any{
			"description": "rice sack sub-sample",
			"mass_grams":  mass,
			"slot_code":   "AMB-01",
		}, nil, &envelope)
		h.expectError(http.StatusBadRequest, "invalid_argument", status, envelope)
	}

	registered := h.registerSample(intake, created.ID, "AMB-01", 50)
	if registered.Sample.Status != string(assay.SampleInStorage) {
		t.Fatalf("the minimum retention mass must be accepted, got status %q", registered.Sample.Status)
	}
}

func TestRegisterSampleRejectedAfterAcceptance(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	created := h.createRequest(intake, "CL-1006", "dairy", "routine")
	h.registerSample(intake, created.ID, "CHL-01", 250)
	h.acceptRequest(intake, created.ID)

	var envelope errorEnvelope
	status := h.request(http.MethodPost, requestPath(created.ID, "samples"), intake, map[string]any{
		"description": "late carton",
		"mass_grams":  250,
		"slot_code":   "CHL-01",
	}, nil, &envelope)
	h.expectError(http.StatusUnprocessableEntity, "failed_precondition", status, envelope)
}

func TestUnknownClientRequiresName(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")

	var envelope errorEnvelope
	status := h.request(http.MethodPost, "/v1/assay-requests", intake, map[string]any{
		"client_code":   "CL-9999",
		"product_name":  "yogurt cup 200g",
		"food_category": "dairy",
		"priority":      "routine",
	}, nil, &envelope)
	h.expectError(http.StatusBadRequest, "invalid_argument", status, envelope)
}

func TestPriorityDrivesTurnaroundDeadline(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")

	urgent := h.createRequest(intake, "CL-1007", "dairy", "urgent")
	routine := h.createRequest(intake, "CL-1007", "dairy", "routine")
	if urgent.DueAt >= routine.DueAt {
		t.Fatalf("an urgent request must be due earlier: urgent %s, routine %s", urgent.DueAt, routine.DueAt)
	}

	var envelope errorEnvelope
	status := h.request(http.MethodPost, "/v1/assay-requests", intake, map[string]any{
		"client_code":   "CL-1007",
		"product_name":  "cheese block 1kg",
		"food_category": "dairy",
		"priority":      "immediately",
	}, nil, &envelope)
	h.expectError(http.StatusBadRequest, "invalid_argument", status, envelope)
}

func TestRoleSeparationOnIntakeEndpoints(t *testing.T) {
	h := newHarness(t)
	intake, analyst, reviewer := h.tokens()

	created := h.createRequest(intake, "CL-1008", "dairy", "routine")

	var envelope errorEnvelope
	status := h.request(http.MethodPost, "/v1/assay-requests", analyst, map[string]any{
		"client_code":   "CL-1008",
		"product_name":  "milk powder 800g",
		"food_category": "dairy",
		"priority":      "routine",
	}, nil, &envelope)
	h.expectError(http.StatusForbidden, "permission_denied", status, envelope)

	envelope = errorEnvelope{}
	status = h.request(http.MethodPost, requestPath(created.ID, "accept"), reviewer, map[string]any{}, nil, &envelope)
	h.expectError(http.StatusForbidden, "permission_denied", status, envelope)

	// Reading a request is allowed for every role involved in the workflow.
	if status := h.request(http.MethodGet, requestPath(created.ID, ""), analyst, nil, nil, nil); status != http.StatusOK {
		t.Fatalf("an analyst must be able to read a request, got status %d", status)
	}
}

func TestSampleUnitPersistsMassAndSlot(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	created := h.createRequest(intake, "CL-1009", "vegetable", "routine")
	registered := h.registerSample(intake, created.ID, "AMB-01", 780)

	units, err := h.store().Samples().SampleUnitsByRequest(context.Background(), h.laboratoryID(), created.ID)
	if err != nil {
		t.Fatalf("read sample units: %v", err)
	}
	if len(units) != 1 {
		t.Fatalf("expected exactly one stored unit, got %d", len(units))
	}
	if units[0].MassGrams != 780 {
		t.Fatalf("expected 780 grams to be persisted, got %d", units[0].MassGrams)
	}
	if units[0].SlotID == nil || *units[0].SlotID != registered.Sample.SlotID {
		t.Fatalf("expected the unit to reference slot %d", registered.Sample.SlotID)
	}
	if units[0].StoredAt == nil {
		t.Fatal("expected the storage timestamp to be persisted")
	}
}
