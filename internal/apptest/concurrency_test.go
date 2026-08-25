package apptest

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
)

// barrier releases every goroutine at the same moment so the outcome depends on
// the persistence guards, not on the goroutine start order.
type barrier struct {
	start chan struct{}
	wg    sync.WaitGroup
}

func newBarrier(workers int) *barrier {
	b := &barrier{start: make(chan struct{})}
	b.wg.Add(workers)
	return b
}

func (b *barrier) release() {
	close(b.start)
	b.wg.Wait()
}

func TestConcurrentRegistrationsCannotOversubscribeSlot(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	slot := h.newSlot("TST-RACE1", 4, 2)

	const attempts = 6
	requests := make([]requestFixture, 0, attempts)
	for i := 0; i < attempts; i++ {
		requests = append(requests, h.createRequest(intake, "CL-4001", "dairy", "routine"))
	}

	gate := newBarrier(attempts)
	statuses := make([]int, attempts)
	for index, request := range requests {
		go func(index int, requestID int64) {
			defer gate.wg.Done()
			<-gate.start
			statuses[index] = h.request(http.MethodPost, requestPath(requestID, "samples"), intake, map[string]any{
				"description": "parallel intake carton",
				"mass_grams":  200,
				"slot_code":   slot.Code,
			}, nil, nil)
		}(index, request.ID)
	}
	gate.release()

	stored := 0
	for _, status := range statuses {
		switch status {
		case http.StatusCreated:
			stored++
		case http.StatusTooManyRequests, http.StatusConflict:
		default:
			t.Fatalf("unexpected status %d from a parallel registration", status)
		}
	}
	if stored != slot.Capacity {
		t.Fatalf("expected exactly %d successful registrations, got %d", slot.Capacity, stored)
	}

	persisted, err := h.store().Retention().SlotByCode(context.Background(), h.laboratoryID(), slot.Code)
	if err != nil {
		t.Fatalf("read slot: %v", err)
	}
	if persisted.UsedCount != slot.Capacity {
		t.Fatalf("expected %d occupied positions, got %d", slot.Capacity, persisted.UsedCount)
	}
	if persisted.UsedCount > persisted.Capacity {
		t.Fatalf("capacity invariant broken: %d of %d", persisted.UsedCount, persisted.Capacity)
	}
	if persisted.Status != "full" {
		t.Fatalf("expected the slot to be reported as full, got %q", persisted.Status)
	}
}

func TestConcurrentSchedulingClaimsInstrumentOnce(t *testing.T) {
	h := newHarness(t)
	intake, analyst, _ := h.tokens()

	const attempts = 4
	prepared := make([]preparedRequest, 0, attempts)
	slots := []string{"CHL-01", "CHL-02", "CHL-01", "CHL-02"}
	for i := 0; i < attempts; i++ {
		prepared = append(prepared, prepare(t, h, intake, "CL-4002", "dairy", slots[i]))
	}

	gate := newBarrier(attempts)
	statuses := make([]int, attempts)
	for index, item := range prepared {
		go func(index int, requestID, sampleID int64) {
			defer gate.wg.Done()
			<-gate.start
			statuses[index] = h.request(http.MethodPost, "/v1/test-assignments", analyst, map[string]any{
				"request_id":      requestID,
				"sample_unit_id":  sampleID,
				"method_code":     "GB5009-268-DAIRY-PB",
				"instrument_code": "ICP-01",
			}, nil, nil)
		}(index, item.Request.ID, item.SampleID)
	}
	gate.release()

	scheduled := 0
	for _, status := range statuses {
		switch status {
		case http.StatusCreated:
			scheduled++
		case http.StatusConflict, http.StatusUnprocessableEntity:
		default:
			t.Fatalf("unexpected status %d from a parallel scheduling attempt", status)
		}
	}
	if scheduled != 1 {
		t.Fatalf("an instrument must accept exactly one assay, got %d", scheduled)
	}

	instrument, err := h.store().Analysis().InstrumentByCode(context.Background(), h.laboratoryID(), "ICP-01")
	if err != nil {
		t.Fatalf("read instrument: %v", err)
	}
	if instrument.Status != analysis.InstrumentBusy {
		t.Fatalf("expected the instrument to be busy, got %q", instrument.Status)
	}
	if instrument.ActiveAssignmentID == nil {
		t.Fatal("expected the instrument to reference its assignment")
	}
	if err := instrument.Validate(); err != nil {
		t.Fatalf("instrument invariant broken: %v", err)
	}

	total := 0
	for _, item := range prepared {
		assignments, err := h.store().Analysis().AssignmentsByRequest(context.Background(), h.laboratoryID(), item.Request.ID)
		if err != nil {
			t.Fatalf("read assignments: %v", err)
		}
		total += len(assignments)
	}
	if total != 1 {
		t.Fatalf("a rejected scheduling attempt must not leave an assignment behind, got %d", total)
	}
}

func TestConcurrentAcceptanceAdvancesRequestOnce(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	created := h.createRequest(intake, "CL-4003", "dairy", "routine")
	h.registerSample(intake, created.ID, "CHL-01", 220)

	const attempts = 5
	gate := newBarrier(attempts)
	statuses := make([]int, attempts)
	for index := 0; index < attempts; index++ {
		go func(index int) {
			defer gate.wg.Done()
			<-gate.start
			statuses[index] = h.request(http.MethodPost, requestPath(created.ID, "accept"), intake, map[string]any{}, nil, nil)
		}(index)
	}
	gate.release()

	accepted := 0
	for _, status := range statuses {
		switch status {
		case http.StatusOK:
			accepted++
		case http.StatusConflict, http.StatusUnprocessableEntity:
		default:
			t.Fatalf("unexpected status %d from a parallel acceptance", status)
		}
	}
	if accepted != 1 {
		t.Fatalf("only one acceptance may succeed, got %d", accepted)
	}

	stored, err := h.store().Requests().RequestByID(context.Background(), h.laboratoryID(), created.ID)
	if err != nil {
		t.Fatalf("read request: %v", err)
	}
	if stored.Status != assay.StatusAccepted {
		t.Fatalf("expected the request to be accepted exactly once, got %q", stored.Status)
	}
}

func TestOptimisticUpdateRejectsStaleVersion(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	created := h.createRequest(intake, "CL-4004", "dairy", "routine")

	stored, err := h.store().Requests().RequestByID(context.Background(), h.laboratoryID(), created.ID)
	if err != nil {
		t.Fatalf("read request: %v", err)
	}
	stale := stored

	stored.BatchNo = "B2026-0826"
	stored.UpdatedAt = h.clock.Now()
	stored, err = h.store().Requests().UpdateRequest(context.Background(), stored)
	if err != nil {
		t.Fatalf("first update: %v", err)
	}

	stale.BatchNo = "B2026-0827"
	stale.UpdatedAt = h.clock.Now()
	if _, err := h.store().Requests().UpdateRequest(context.Background(), stale); err == nil {
		t.Fatal("a stale version must not overwrite a concurrent update")
	} else if apperr.CodeOf(err) != apperr.CodeConflict {
		t.Fatalf("expected a conflict, got %v", err)
	}

	reloaded, err := h.store().Requests().RequestByID(context.Background(), h.laboratoryID(), created.ID)
	if err != nil {
		t.Fatalf("reload request: %v", err)
	}
	if reloaded.BatchNo != "B2026-0826" {
		t.Fatalf("expected the first writer to win, got batch %q", reloaded.BatchNo)
	}
	if reloaded.Version != stored.Version {
		t.Fatalf("expected version %d, got %d", stored.Version, reloaded.Version)
	}
}

func TestSequenceHandsOutUniqueNumbersUnderContention(t *testing.T) {
	h := newHarness(t)
	laboratoryID := h.laboratoryID()

	const attempts = 12
	gate := newBarrier(attempts)
	values := make([]int64, attempts)
	errs := make([]error, attempts)
	for index := 0; index < attempts; index++ {
		go func(index int) {
			defer gate.wg.Done()
			<-gate.start
			value, err := h.store().Sequences().Next(context.Background(), laboratoryID, "concurrency_probe")
			values[index] = value
			errs[index] = err
		}(index)
	}
	gate.release()

	seen := make(map[int64]bool, attempts)
	for index, err := range errs {
		if err != nil {
			t.Fatalf("sequence attempt %d failed: %v", index, err)
		}
		if seen[values[index]] {
			t.Fatalf("sequence value %d was handed out twice", values[index])
		}
		seen[values[index]] = true
	}
	if len(seen) != attempts {
		t.Fatalf("expected %d unique values, got %d", attempts, len(seen))
	}
}

func TestParallelRequestCreationProducesUniqueCodes(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")

	const attempts = 8
	gate := newBarrier(attempts)
	codes := make([]string, attempts)
	statuses := make([]int, attempts)
	for index := 0; index < attempts; index++ {
		go func(index int) {
			defer gate.wg.Done()
			<-gate.start
			var created requestFixture
			statuses[index] = h.request(http.MethodPost, "/v1/assay-requests", intake, map[string]any{
				"client_code":   "CL-4005",
				"client_name":   "Ruifeng Grain",
				"product_name":  "wheat flour 5kg",
				"food_category": "grain",
				"priority":      "routine",
			}, nil, &created)
			codes[index] = created.Code
		}(index)
	}
	gate.release()

	unique := make(map[string]bool, attempts)
	for index, status := range statuses {
		if status != http.StatusCreated {
			t.Fatalf("parallel creation %d returned status %d", index, status)
		}
		if codes[index] == "" {
			t.Fatalf("parallel creation %d returned an empty code", index)
		}
		if unique[codes[index]] {
			t.Fatalf("request code %s was issued twice", codes[index])
		}
		unique[codes[index]] = true
	}
	if len(unique) != attempts {
		t.Fatalf("expected %d unique request codes, got %d", attempts, len(unique))
	}
}
