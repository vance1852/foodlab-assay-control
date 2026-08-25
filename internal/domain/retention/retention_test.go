package retention_test

import (
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/domain/retention"
)

var reference = time.Date(2026, 8, 25, 9, 0, 0, 0, clock.Zone())

func newSlot() retention.Slot {
	return retention.Slot{
		ID:           4,
		LaboratoryID: 1,
		Code:         "CHL-01",
		Zone:         "chilled",
		TemperatureC: 4,
		Capacity:     2,
		UsedCount:    0,
		Status:       retention.SlotAvailable,
		Version:      1,
		UpdatedAt:    reference,
	}
}

func TestSlotCapacityInvariant(t *testing.T) {
	slot := newSlot()
	if slot.Free() != 2 || !slot.Accepts() {
		t.Fatalf("a fresh slot must accept units, got free %d", slot.Free())
	}

	if err := slot.Reserve(reference); err != nil {
		t.Fatalf("first reservation: %v", err)
	}
	if slot.UsedCount != 1 || slot.Status != retention.SlotAvailable {
		t.Fatalf("unexpected state after the first reservation: %+v", slot)
	}

	if err := slot.Reserve(reference.Add(time.Minute)); err != nil {
		t.Fatalf("second reservation: %v", err)
	}
	if slot.UsedCount != 2 {
		t.Fatalf("expected two occupied positions, got %d", slot.UsedCount)
	}
	if slot.Status != retention.SlotFull {
		t.Fatalf("a saturated slot must report as full, got %q", slot.Status)
	}
	if slot.Accepts() || slot.Free() != 0 {
		t.Fatal("a full slot must not accept another unit")
	}

	err := slot.Reserve(reference.Add(2 * time.Minute))
	if apperr.CodeOf(err) != apperr.CodeExhausted {
		t.Fatalf("an exhausted slot must report resource exhaustion, got %v", err)
	}
	if slot.UsedCount != 2 {
		t.Fatalf("a rejected reservation must not change the counter, got %d", slot.UsedCount)
	}
}

func TestSlotReleaseRestoresAvailability(t *testing.T) {
	slot := newSlot()
	if err := slot.Reserve(reference); err != nil {
		t.Fatalf("reserve: %v", err)
	}
	if err := slot.Reserve(reference); err != nil {
		t.Fatalf("reserve: %v", err)
	}
	if err := slot.Release(reference.Add(time.Hour)); err != nil {
		t.Fatalf("release: %v", err)
	}
	if slot.UsedCount != 1 {
		t.Fatalf("expected one occupied position, got %d", slot.UsedCount)
	}
	if slot.Status != retention.SlotAvailable {
		t.Fatalf("a released slot must accept units again, got %q", slot.Status)
	}
	if slot.LastReleaseAt == nil {
		t.Fatal("the release timestamp must be recorded")
	}

	if err := slot.Release(reference.Add(2 * time.Hour)); err != nil {
		t.Fatalf("release: %v", err)
	}
	err := slot.Release(reference.Add(3 * time.Hour))
	if apperr.CodeOf(err) != apperr.CodeFailedPrecondition {
		t.Fatalf("releasing an empty slot must fail as a precondition, got %v", err)
	}
	if slot.UsedCount != 0 {
		t.Fatalf("the counter must never go negative, got %d", slot.UsedCount)
	}
}

func TestMaintenanceSlotRejectsReservation(t *testing.T) {
	slot := newSlot()
	slot.Status = retention.SlotMaintenance
	err := slot.Reserve(reference)
	if apperr.CodeOf(err) != apperr.CodeFailedPrecondition {
		t.Fatalf("a slot under maintenance must be reported as a precondition failure, got %v", err)
	}
	if slot.Accepts() {
		t.Fatal("a slot under maintenance must not accept units")
	}
}

func TestTemperatureFitsRulesPerCategory(t *testing.T) {
	frozen := newSlot()
	frozen.TemperatureC = -18
	chilled := newSlot()
	chilled.TemperatureC = 4
	ambient := newSlot()
	ambient.TemperatureC = 20

	cases := []struct {
		category string
		frozen   bool
		chilled  bool
		ambient  bool
	}{
		{"frozen_food", true, false, false},
		{"ice_cream", true, false, false},
		{"dairy", true, true, false},
		{"fresh_meat", true, true, false},
		{"aquatic_product", true, true, false},
		{"chilled_deli", true, true, false},
		{"grain", true, true, true},
		{"vegetable", true, true, true},
		{"", true, true, true},
	}
	for _, testCase := range cases {
		if got := frozen.TemperatureFits(testCase.category); got != testCase.frozen {
			t.Fatalf("frozen cabinet and %q: expected %v", testCase.category, testCase.frozen)
		}
		if got := chilled.TemperatureFits(testCase.category); got != testCase.chilled {
			t.Fatalf("chilled cabinet and %q: expected %v", testCase.category, testCase.chilled)
		}
		if got := ambient.TemperatureFits(testCase.category); got != testCase.ambient {
			t.Fatalf("ambient cabinet and %q: expected %v", testCase.category, testCase.ambient)
		}
	}
	if !chilled.TemperatureFits("  DAIRY  ") {
		t.Fatal("categories must be compared after trimming and case folding")
	}
}

func TestSlotValidation(t *testing.T) {
	if err := newSlot().Validate(); err != nil {
		t.Fatalf("a complete slot must validate: %v", err)
	}

	invalid := map[string]func(*retention.Slot){
		"missing laboratory": func(s *retention.Slot) { s.LaboratoryID = 0 },
		"missing code":       func(s *retention.Slot) { s.Code = " " },
		"zero capacity":      func(s *retention.Slot) { s.Capacity = 0 },
		"negative usage":     func(s *retention.Slot) { s.UsedCount = -1 },
		"unknown status":     func(s *retention.Slot) { s.Status = retention.SlotStatus("defrosting") },
		"too cold":           func(s *retention.Slot) { s.TemperatureC = -40 },
		"too warm":           func(s *retention.Slot) { s.TemperatureC = 30 },
	}
	for name, mutate := range invalid {
		slot := newSlot()
		mutate(&slot)
		if err := slot.Validate(); err == nil {
			t.Fatalf("%s must be rejected", name)
		}
	}

	oversubscribed := newSlot()
	oversubscribed.UsedCount = 3
	err := oversubscribed.Validate()
	if apperr.CodeOf(err) != apperr.CodeConflict {
		t.Fatalf("a slot beyond its capacity must be reported as a conflict, got %v", err)
	}
}

func TestFreeNeverReportsNegativeCapacity(t *testing.T) {
	slot := newSlot()
	slot.UsedCount = 5
	if slot.Free() != 0 {
		t.Fatalf("free capacity must never be negative, got %d", slot.Free())
	}
}
