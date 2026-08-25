package apptest

import (
	"context"
	"net/http"
	"testing"

	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
)

// TestClosingRequestReturnsEveryRetentionPositionOfOneSlot checks that archiving a
// request which stored two sample units in the same retention slot returns both
// positions to the cabinet and leaves the slot reusable.
func TestClosingRequestReturnsEveryRetentionPositionOfOneSlot(t *testing.T) {
	h := newHarness(t)
	officer, analyst, reviewer := h.tokens()
	slot := h.newSlot("TST-CLOSE1", 4, 3)

	created := h.createRequest(officer, "CL-CLOSE-01", "dairy", "expedite")
	first := h.registerSample(officer, created.ID, slot.Code, 300)
	second := h.registerSample(officer, created.ID, slot.Code, 320)
	if first.Slot.UsedCount != 1 || second.Slot.UsedCount != 2 {
		t.Fatalf("expected the slot usage to grow to two, got %d then %d", first.Slot.UsedCount, second.Slot.UsedCount)
	}
	h.acceptRequest(officer, created.ID)

	scheduled := h.schedule(analyst, created.ID, first.Sample.ID, "GB5009-268-DAIRY-PB", "ICP-01")
	h.record(analyst, scheduled.Assignment.ID, 0.03, "mg/kg", true)
	h.review(reviewer, scheduled.Assignment.ID, true, "duplicate injection within tolerance")
	if status := h.request(http.MethodPost, requestPath(created.ID, "report"), reviewer, map[string]any{}, nil, nil); status != http.StatusCreated {
		t.Fatalf("issue report: unexpected status %d", status)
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
		t.Fatalf("both stored units must be disposed, got %d", closed.DisposedUnit)
	}

	persisted, err := h.store().Retention().SlotByCode(context.Background(), h.laboratoryID(), slot.Code)
	if err != nil {
		t.Fatalf("read retention slot after closing: %v", err)
	}
	if persisted.UsedCount != 0 {
		t.Fatalf("retention slot %s still reports %d occupied positions after closing", persisted.Code, persisted.UsedCount)
	}
	if persisted.Free() != persisted.Capacity {
		t.Fatalf("retention slot %s did not get its capacity back: free %d of %d", persisted.Code, persisted.Free(), persisted.Capacity)
	}

	units, err := h.store().Samples().SampleUnitsByRequest(context.Background(), h.laboratoryID(), created.ID)
	if err != nil {
		t.Fatalf("read sample units after closing: %v", err)
	}
	for _, unit := range units {
		if unit.Status != assay.SampleDisposed {
			t.Fatalf("sample unit %s is %q instead of disposed", unit.Code, unit.Status)
		}
		if unit.OccupiesSlot() {
			t.Fatalf("sample unit %s still occupies retention capacity", unit.Code)
		}
	}

	follow := h.createRequest(officer, "CL-CLOSE-02", "dairy", "routine")
	reused := h.registerSample(officer, follow.ID, slot.Code, 280)
	if reused.Slot.UsedCount != 1 {
		t.Fatalf("a released slot must start from one occupied position again, got %d", reused.Slot.UsedCount)
	}
}
