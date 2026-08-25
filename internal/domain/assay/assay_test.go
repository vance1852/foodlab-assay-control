package assay_test

import (
	"errors"
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
)

var reference = time.Date(2026, 8, 25, 9, 0, 0, 0, clock.Zone())

func newRequest() assay.Request {
	return assay.Request{
		ID:            7,
		LaboratoryID:  1,
		ClientID:      3,
		Code:          "SHFA01-RQ-20260825-0007",
		ProductName:   "pasteurised milk 950ml",
		FoodCategory:  "dairy",
		IntakeChannel: assay.ChannelCourier,
		Priority:      assay.PriorityExpedite,
		Status:        assay.StatusDraft,
		Version:       1,
		ReceivedAt:    reference,
		DueAt:         reference.Add(48 * time.Hour),
		CreatedAt:     reference,
		UpdatedAt:     reference,
	}
}

func TestRequestValidationRejectsIncompleteRecords(t *testing.T) {
	valid := newRequest()
	if err := valid.Validate(); err != nil {
		t.Fatalf("a complete request must validate: %v", err)
	}

	cases := map[string]func(*assay.Request){
		"missing laboratory": func(r *assay.Request) { r.LaboratoryID = 0 },
		"missing client":     func(r *assay.Request) { r.ClientID = 0 },
		"missing product":    func(r *assay.Request) { r.ProductName = "  " },
		"missing category":   func(r *assay.Request) { r.FoodCategory = "" },
		"unknown priority":   func(r *assay.Request) { r.Priority = assay.Priority("whenever") },
		"unknown channel":    func(r *assay.Request) { r.IntakeChannel = assay.IntakeChannel("teleport") },
		"unknown status":     func(r *assay.Request) { r.Status = assay.RequestStatus("archived") },
		"missing receipt":    func(r *assay.Request) { r.ReceivedAt = time.Time{} },
		"deadline before receipt": func(r *assay.Request) {
			r.DueAt = r.ReceivedAt.Add(-time.Hour)
		},
	}
	for name, mutate := range cases {
		candidate := newRequest()
		mutate(&candidate)
		err := candidate.Validate()
		if err == nil {
			t.Fatalf("%s must be rejected", name)
		}
		if code := apperr.CodeOf(err); code != apperr.CodeInvalidArgument {
			t.Fatalf("%s must be an invalid argument, got %q", name, code)
		}
	}
}

func TestRequestStateMachineAllowsOnlyDeclaredMoves(t *testing.T) {
	allowed := []struct {
		from assay.RequestStatus
		to   assay.RequestStatus
	}{
		{assay.StatusDraft, assay.StatusAccepted},
		{assay.StatusDraft, assay.StatusCancelled},
		{assay.StatusAccepted, assay.StatusTesting},
		{assay.StatusTesting, assay.StatusReviewed},
		{assay.StatusReviewed, assay.StatusReported},
		{assay.StatusReported, assay.StatusClosed},
	}
	for _, move := range allowed {
		request := newRequest()
		request.Status = move.from
		if err := request.Transition(move.to, reference); err != nil {
			t.Fatalf("%s to %s must be allowed: %v", move.from, move.to, err)
		}
		if request.Status != move.to {
			t.Fatalf("expected status %s, got %s", move.to, request.Status)
		}
	}

	rejected := []struct {
		from assay.RequestStatus
		to   assay.RequestStatus
	}{
		{assay.StatusDraft, assay.StatusReported},
		{assay.StatusDraft, assay.StatusTesting},
		{assay.StatusAccepted, assay.StatusReviewed},
		{assay.StatusTesting, assay.StatusReported},
		{assay.StatusReviewed, assay.StatusClosed},
		{assay.StatusClosed, assay.StatusReported},
		{assay.StatusCancelled, assay.StatusAccepted},
	}
	for _, move := range rejected {
		request := newRequest()
		request.Status = move.from
		err := request.Transition(move.to, reference)
		if err == nil {
			t.Fatalf("%s to %s must be rejected", move.from, move.to)
		}
		if code := apperr.CodeOf(err); code != apperr.CodeFailedPrecondition {
			t.Fatalf("%s to %s must fail as a precondition, got %q", move.from, move.to, code)
		}
		if request.Status != move.from {
			t.Fatalf("a rejected move must not change the state, got %s", request.Status)
		}
	}
}

func TestRepeatedTransitionIsReportedAsPrecondition(t *testing.T) {
	request := newRequest()
	if err := request.Transition(assay.StatusAccepted, reference); err != nil {
		t.Fatalf("first acceptance: %v", err)
	}
	err := request.Transition(assay.StatusAccepted, reference)
	if !errors.Is(err, apperr.ErrFailedPrecondition) {
		t.Fatalf("accepting twice must be rejected, got %v", err)
	}
}

func TestUnknownTransitionTargetIsInvalidArgument(t *testing.T) {
	request := newRequest()
	err := request.Transition(assay.RequestStatus("shredded"), reference)
	if code := apperr.CodeOf(err); code != apperr.CodeInvalidArgument {
		t.Fatalf("an unknown target must be an invalid argument, got %q", code)
	}
}

func TestClosingRecordsTheTimestamp(t *testing.T) {
	request := newRequest()
	request.Status = assay.StatusReported
	closedAt := reference.Add(72 * time.Hour)
	if err := request.Transition(assay.StatusClosed, closedAt); err != nil {
		t.Fatalf("closing a reported request: %v", err)
	}
	if request.ClosedAt == nil || !request.ClosedAt.Equal(closedAt) {
		t.Fatalf("expected the close timestamp to be recorded, got %v", request.ClosedAt)
	}
}

func TestOverdueBoundaryIsInclusive(t *testing.T) {
	request := newRequest()
	request.Status = assay.StatusTesting

	if request.Overdue(request.DueAt.Add(-time.Second)) {
		t.Fatal("a request is not overdue one second before its deadline")
	}
	if !request.Overdue(request.DueAt) {
		t.Fatal("a request is overdue at its deadline")
	}
	if !request.Overdue(request.DueAt.Add(time.Hour)) {
		t.Fatal("a request stays overdue after its deadline")
	}

	for _, status := range []assay.RequestStatus{assay.StatusReported, assay.StatusClosed, assay.StatusCancelled} {
		settled := newRequest()
		settled.Status = status
		if settled.Overdue(settled.DueAt.Add(30 * 24 * time.Hour)) {
			t.Fatalf("a %s request must never be overdue", status)
		}
	}
}

func TestPriorityTurnaroundOrdering(t *testing.T) {
	if assay.PriorityUrgent.MaxTurnaround() >= assay.PriorityExpedite.MaxTurnaround() {
		t.Fatal("urgent work must have the shortest turnaround")
	}
	if assay.PriorityExpedite.MaxTurnaround() >= assay.PriorityRoutine.MaxTurnaround() {
		t.Fatal("expedited work must be faster than routine work")
	}
	if assay.Priority("unknown").MaxTurnaround() != assay.PriorityRoutine.MaxTurnaround() {
		t.Fatal("an unknown priority must fall back to the routine allowance")
	}

	if _, err := assay.ParsePriority(" URGENT "); err != nil {
		t.Fatalf("priority parsing must trim and normalise: %v", err)
	}
	if _, err := assay.ParsePriority("immediately"); err == nil {
		t.Fatal("an unknown priority must be rejected")
	}
}

func TestIntakeChannelParsing(t *testing.T) {
	channel, err := assay.ParseIntakeChannel("")
	if err != nil {
		t.Fatalf("an empty channel must default: %v", err)
	}
	if channel != assay.ChannelWalkIn {
		t.Fatalf("expected the walk-in default, got %q", channel)
	}
	if channel, err = assay.ParseIntakeChannel(" Regulator_Transfer "); err != nil || channel != assay.ChannelRegulatorTransfer {
		t.Fatalf("expected a normalised regulator transfer, got %q (%v)", channel, err)
	}
	if _, err := assay.ParseIntakeChannel("drone"); err == nil {
		t.Fatal("an unknown channel must be rejected")
	}
}

func TestAcceptsAssignmentsOnlyInWorkingStates(t *testing.T) {
	cases := map[assay.RequestStatus]bool{
		assay.StatusDraft:     false,
		assay.StatusAccepted:  true,
		assay.StatusTesting:   true,
		assay.StatusReviewed:  false,
		assay.StatusReported:  false,
		assay.StatusClosed:    false,
		assay.StatusCancelled: false,
	}
	for status, expected := range cases {
		request := newRequest()
		request.Status = status
		if request.AcceptsAssignments() != expected {
			t.Fatalf("status %s must report %v", status, expected)
		}
	}
}

func newSampleUnit() assay.SampleUnit {
	return assay.SampleUnit{
		ID:           11,
		RequestID:    7,
		LaboratoryID: 1,
		Code:         "SHFA01-RQ-20260825-0007-S0001",
		Description:  "retail carton, sealed",
		MassGrams:    350,
		Status:       assay.SampleRegistered,
		CreatedAt:    reference,
		UpdatedAt:    reference,
	}
}

func TestSampleCustodyLifecycle(t *testing.T) {
	unit := newSampleUnit()
	if err := unit.Store(4, reference); err != nil {
		t.Fatalf("storing a registered unit: %v", err)
	}
	if unit.Status != assay.SampleInStorage || unit.SlotID == nil || *unit.SlotID != 4 {
		t.Fatalf("unexpected state after storing: %+v", unit)
	}
	if !unit.OccupiesSlot() {
		t.Fatal("a stored unit occupies retention capacity")
	}

	if err := unit.CheckOut(reference.Add(time.Hour)); err != nil {
		t.Fatalf("checking a stored unit out: %v", err)
	}
	if unit.Status != assay.SampleInTest {
		t.Fatalf("expected the unit to be in test, got %q", unit.Status)
	}
	if !unit.OccupiesSlot() {
		t.Fatal("a unit in test still holds its retention position")
	}

	if err := unit.CheckIn(reference.Add(2 * time.Hour)); err != nil {
		t.Fatalf("checking the unit back in: %v", err)
	}
	if unit.Status != assay.SampleReturned {
		t.Fatalf("expected the unit to be returned, got %q", unit.Status)
	}

	if err := unit.Dispose(reference.Add(72 * time.Hour)); err != nil {
		t.Fatalf("disposing the unit: %v", err)
	}
	if unit.Status != assay.SampleDisposed || unit.SlotID != nil || unit.ReleasedAt == nil {
		t.Fatalf("unexpected state after disposal: %+v", unit)
	}
	if unit.OccupiesSlot() {
		t.Fatal("a disposed unit must not hold retention capacity")
	}
}

func TestSampleCustodyRejectsIllegalMoves(t *testing.T) {
	registered := newSampleUnit()
	if err := registered.CheckOut(reference); err == nil {
		t.Fatal("a unit that was never stored cannot be checked out")
	}
	if err := registered.Dispose(reference); err == nil {
		t.Fatal("a unit that was never stored cannot be disposed")
	}

	stored := newSampleUnit()
	if err := stored.Store(4, reference); err != nil {
		t.Fatalf("store unit: %v", err)
	}
	if err := stored.Store(5, reference); err == nil {
		t.Fatal("a stored unit cannot be stored again")
	}
	if err := stored.CheckIn(reference); err == nil {
		t.Fatal("a unit in storage cannot be checked in")
	}

	inTest := stored
	if err := inTest.CheckOut(reference); err != nil {
		t.Fatalf("check out: %v", err)
	}
	if err := inTest.Dispose(reference); err == nil {
		t.Fatal("a unit on the instrument cannot be disposed")
	}

	disposed := newSampleUnit()
	disposed.Status = assay.SampleDisposed
	if err := disposed.CheckOut(reference); err == nil {
		t.Fatal("a disposed unit is terminal")
	}
}

func TestSampleValidationBoundaries(t *testing.T) {
	unit := newSampleUnit()
	unit.MassGrams = 49
	if err := unit.Validate(); err == nil {
		t.Fatal("less than the legal retention mass must be rejected")
	}
	unit.MassGrams = 50
	if err := unit.Validate(); err != nil {
		t.Fatalf("the minimum retention mass must be accepted: %v", err)
	}
	unit.MassGrams = 20000
	if err := unit.Validate(); err != nil {
		t.Fatalf("the maximum retention mass must be accepted: %v", err)
	}
	unit.MassGrams = 20001
	if err := unit.Validate(); err == nil {
		t.Fatal("more than the maximum retention mass must be rejected")
	}

	unit = newSampleUnit()
	unit.Description = "   "
	if err := unit.Validate(); err == nil {
		t.Fatal("an empty description must be rejected")
	}
	unit = newSampleUnit()
	unit.Status = assay.SampleStatus("frozen_solid")
	if err := unit.Validate(); err == nil {
		t.Fatal("an unknown custody state must be rejected")
	}
	if _, err := assay.ParseSampleStatus("in_storage"); err != nil {
		t.Fatalf("a known custody state must parse: %v", err)
	}
	if _, err := assay.ParseSampleStatus("evaporated"); err == nil {
		t.Fatal("an unknown custody state must not parse")
	}
	if _, err := assay.ParseRequestStatus("reported"); err != nil {
		t.Fatalf("a known request status must parse: %v", err)
	}
}

func TestStoreRequiresIdentifiedSlot(t *testing.T) {
	unit := newSampleUnit()
	err := unit.Store(0, reference)
	if code := apperr.CodeOf(err); code != apperr.CodeInvalidArgument {
		t.Fatalf("storing without a slot must be an invalid argument, got %q", code)
	}
}

func TestClientValidation(t *testing.T) {
	client := assay.Client{LaboratoryID: 1, Code: "CL-1", Name: "Yuanhe Food"}
	if err := client.Validate(); err != nil {
		t.Fatalf("a complete client must validate: %v", err)
	}
	client.Name = " "
	if err := client.Validate(); err == nil {
		t.Fatal("a client without a name must be rejected")
	}
	client = assay.Client{LaboratoryID: 0, Code: "CL-1", Name: "Yuanhe Food"}
	if err := client.Validate(); err == nil {
		t.Fatal("a client without a laboratory must be rejected")
	}
	client = assay.Client{LaboratoryID: 1, Code: "", Name: "Yuanhe Food"}
	if err := client.Validate(); err == nil {
		t.Fatal("a client without a code must be rejected")
	}
}
