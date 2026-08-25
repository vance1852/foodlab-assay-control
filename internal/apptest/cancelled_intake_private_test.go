package apptest

import (
	"context"
	"errors"
	"testing"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/app"
	"github.com/vance1852/foodlab-assay-control/internal/domain/identity"
	"github.com/vance1852/foodlab-assay-control/internal/reqctx"
	"github.com/vance1852/foodlab-assay-control/internal/service/intakesvc"
)

// TestCancelledSampleRegistrationLeavesNoRetentionFootprint checks that an
// abandoned intake request cannot occupy a retention position: when the caller
// context is already cancelled the registration must be reported as cancelled and
// must not store a sample unit, while a normal registration on the same slot still
// succeeds.
func TestCancelledSampleRegistrationLeavesNoRetentionFootprint(t *testing.T) {
	h := newHarness(t)
	officer := h.login("intake.officer")
	slot := h.newSlot("TST-CANCEL1", 4, 2)

	abandoned := h.createRequest(officer, "CL-CANCEL-01", "dairy", "routine")
	live := h.createRequest(officer, "CL-CANCEL-01", "dairy", "routine")

	account, err := h.store().Identity().UserByUsername(context.Background(), app.DefaultLaboratoryCode, "intake.officer")
	if err != nil {
		t.Fatalf("load intake officer: %v", err)
	}
	principalCtx := reqctx.WithRequestID(
		reqctx.WithPrincipal(context.Background(), identity.Principal{User: account}),
		"req_cancelled_intake",
	)

	cancelledCtx, cancel := context.WithCancel(principalCtx)
	cancel()

	_, registerErr := h.app.Intake.RegisterSample(cancelledCtx, intakesvc.RegisterSampleInput{
		RequestID:   abandoned.ID,
		Description: "abandoned courier carton",
		MassGrams:   240,
		SlotCode:    slot.Code,
	})
	if registerErr == nil {
		t.Fatalf("a cancelled registration must not succeed for request %s", abandoned.Code)
	}
	if !errors.Is(registerErr, apperr.ErrCanceled) {
		t.Fatalf("expected a cancellation error, got %v (code %q)", registerErr, apperr.CodeOf(registerErr))
	}

	abandonedUnits, err := h.store().Samples().SampleUnitsByRequest(context.Background(), h.laboratoryID(), abandoned.ID)
	if err != nil {
		t.Fatalf("read sample units of the abandoned request: %v", err)
	}
	if len(abandonedUnits) != 0 {
		t.Fatalf("a cancelled registration stored %d sample units for %s", len(abandonedUnits), abandoned.Code)
	}

	afterCancel, err := h.store().Retention().SlotByCode(context.Background(), h.laboratoryID(), slot.Code)
	if err != nil {
		t.Fatalf("read retention slot after the cancelled registration: %v", err)
	}
	if afterCancel.UsedCount != 0 {
		t.Fatalf("retention slot %s reports %d occupied positions after a cancelled registration", afterCancel.Code, afterCancel.UsedCount)
	}
	if afterCancel.Free() != afterCancel.Capacity {
		t.Fatalf("retention slot %s lost capacity: free %d of %d", afterCancel.Code, afterCancel.Free(), afterCancel.Capacity)
	}

	registered, err := h.app.Intake.RegisterSample(principalCtx, intakesvc.RegisterSampleInput{
		RequestID:   live.ID,
		Description: "accepted courier carton",
		MassGrams:   260,
		SlotCode:    slot.Code,
	})
	if err != nil {
		t.Fatalf("a live registration on the same slot must still succeed: %v", err)
	}
	if registered.Slot.UsedCount != 1 {
		t.Fatalf("expected one occupied position after the live registration, got %d", registered.Slot.UsedCount)
	}
	if registered.Unit.SlotID == nil || *registered.Unit.SlotID != slot.ID {
		t.Fatalf("the live sample unit must reference slot %d", slot.ID)
	}
}
