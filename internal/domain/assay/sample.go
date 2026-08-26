package assay

import (
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

// SampleStatus is the custody state of one physical sample unit.
type SampleStatus string

const (
	// SampleRegistered means the unit was recorded but not yet stored.
	SampleRegistered SampleStatus = "registered"
	// SampleInStorage means the unit occupies a retention slot.
	SampleInStorage SampleStatus = "in_storage"
	// SampleInTest means an analyst holds the unit for measurement.
	SampleInTest SampleStatus = "in_test"
	// SampleReturned means the unit went back to storage after testing.
	SampleReturned SampleStatus = "returned"
	// SampleDisposed is the terminal state after the retention period.
	SampleDisposed SampleStatus = "disposed"
)

var sampleTransitions = map[SampleStatus][]SampleStatus{
	SampleRegistered: {SampleInStorage},
	SampleInStorage:  {SampleInTest, SampleDisposed},
	SampleInTest:     {SampleReturned},
	SampleReturned:   {SampleInTest, SampleDisposed},
	SampleDisposed:   {},
}

// ParseSampleStatus validates an external sample status value.
func ParseSampleStatus(value string) (SampleStatus, error) {
	status := SampleStatus(strings.TrimSpace(strings.ToLower(value)))
	if _, ok := sampleTransitions[status]; !ok {
		return "", apperr.Newf(apperr.CodeInvalidArgument, "sample status %q is not recognised", value)
	}
	return status, nil
}

// CanTransitionTo reports whether the custody move is allowed.
func (s SampleStatus) CanTransitionTo(next SampleStatus) bool {
	for _, allowed := range sampleTransitions[s] {
		if allowed == next {
			return true
		}
	}
	return false
}

// SampleUnit is one physical portion of the submitted product. Units are the
// objects that occupy retention slots and that assignments are scheduled against.
type SampleUnit struct {
	ID           int64
	RequestID    int64
	LaboratoryID int64
	Code         string
	Description  string
	MassGrams    int
	Status       SampleStatus
	SlotID       *int64
	StoredAt     *time.Time
	ReleasedAt   *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Validate rejects sample units that cannot be persisted.
func (s SampleUnit) Validate() error {
	if s.RequestID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "sample unit must reference a request")
	}
	if s.LaboratoryID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "sample unit must belong to a laboratory")
	}
	if strings.TrimSpace(s.Description) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "sample description must not be empty")
	}
	if s.MassGrams < 50 {
		return apperr.New(apperr.CodeInvalidArgument, "retention rules require at least 50 grams per sample unit")
	}
	if s.MassGrams > 20000 {
		return apperr.New(apperr.CodeInvalidArgument, "a single sample unit may not exceed 20000 grams")
	}
	if _, ok := sampleTransitions[s.Status]; !ok {
		return apperr.Newf(apperr.CodeInvalidArgument, "sample status %q is not recognised", string(s.Status))
	}
	return nil
}

// Store moves the unit into a retention slot.
func (s *SampleUnit) Store(slotID int64, at time.Time) error {
	if !s.Status.CanTransitionTo(SampleInStorage) {
		return apperr.Newf(apperr.CodeFailedPrecondition,
			"sample %s cannot move from %s to %s", s.Code, string(s.Status), string(SampleInStorage))
	}
	if slotID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "retention slot must be identified")
	}
	stored := at
	s.SlotID = &slotID
	s.StoredAt = &stored
	s.Status = SampleInStorage
	s.UpdatedAt = at
	return nil
}

// CheckOut hands the unit to an analyst for measurement.
func (s *SampleUnit) CheckOut(at time.Time) error {
	if !s.Status.CanTransitionTo(SampleInTest) {
		return apperr.Newf(apperr.CodeFailedPrecondition,
			"sample %s cannot move from %s to %s", s.Code, string(s.Status), string(SampleInTest))
	}
	s.Status = SampleInTest
	s.UpdatedAt = at
	return nil
}

// CheckIn returns the unit to its retention slot.
func (s *SampleUnit) CheckIn(at time.Time) error {
	if !s.Status.CanTransitionTo(SampleReturned) {
		return apperr.Newf(apperr.CodeFailedPrecondition,
			"sample %s cannot move from %s to %s", s.Code, string(s.Status), string(SampleReturned))
	}
	s.Status = SampleReturned
	s.UpdatedAt = at
	return nil
}

// Dispose releases the unit at the end of the retention period.
func (s *SampleUnit) Dispose(at time.Time) error {
	if !s.Status.CanTransitionTo(SampleDisposed) {
		return apperr.Newf(apperr.CodeFailedPrecondition,
			"sample %s cannot move from %s to %s", s.Code, string(s.Status), string(SampleDisposed))
	}
	released := at
	s.Status = SampleDisposed
	s.ReleasedAt = &released
	s.SlotID = nil
	s.UpdatedAt = at
	return nil
}

// OccupiesSlot reports whether the unit currently holds retention capacity.
func (s SampleUnit) OccupiesSlot() bool {
	return s.SlotID != nil && s.Status != SampleDisposed
}
