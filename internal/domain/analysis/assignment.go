package analysis

import (
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

// AssignmentStatus is the lifecycle state of one scheduled measurement.
type AssignmentStatus string

const (
	// AssignmentScheduled means the analyst and instrument are reserved.
	AssignmentScheduled AssignmentStatus = "scheduled"
	// AssignmentRunning means the sample unit is on the instrument.
	AssignmentRunning AssignmentStatus = "running"
	// AssignmentMeasured means a raw result exists but is not reviewed.
	AssignmentMeasured AssignmentStatus = "measured"
	// AssignmentReviewed means the quality reviewer accepted the result.
	AssignmentReviewed AssignmentStatus = "reviewed"
	// AssignmentVoided is the terminal branch for cancelled measurements.
	AssignmentVoided AssignmentStatus = "voided"
)

var assignmentTransitions = map[AssignmentStatus][]AssignmentStatus{
	AssignmentScheduled: {AssignmentRunning, AssignmentVoided},
	AssignmentRunning:   {AssignmentMeasured, AssignmentVoided},
	AssignmentMeasured:  {AssignmentReviewed, AssignmentRunning},
	AssignmentReviewed:  {},
	AssignmentVoided:    {},
}

// ParseAssignmentStatus validates an external assignment status value.
func ParseAssignmentStatus(value string) (AssignmentStatus, error) {
	status := AssignmentStatus(strings.TrimSpace(strings.ToLower(value)))
	if _, ok := assignmentTransitions[status]; !ok {
		return "", apperr.Newf(apperr.CodeInvalidArgument, "assignment status %q is not recognised", value)
	}
	return status, nil
}

// CanTransitionTo reports whether the move belongs to the state machine.
func (s AssignmentStatus) CanTransitionTo(next AssignmentStatus) bool {
	for _, allowed := range assignmentTransitions[s] {
		if allowed == next {
			return true
		}
	}
	return false
}

// Settled reports whether the assignment no longer blocks a report.
func (s AssignmentStatus) Settled() bool {
	return s == AssignmentReviewed || s == AssignmentVoided
}

// Assignment binds one sample unit, one method, one analyst and one instrument.
type Assignment struct {
	ID           int64
	LaboratoryID int64
	RequestID    int64
	SampleUnitID int64
	MethodID     int64
	AnalystID    int64
	InstrumentID int64
	Status       AssignmentStatus
	Attempt      int
	Version      int64
	ScheduledAt  time.Time
	DueAt        time.Time
	StartedAt    *time.Time
	MeasuredAt   *time.Time
	ReviewedAt   *time.Time
	UpdatedAt    time.Time
}

// Validate rejects assignments that cannot be persisted.
func (a Assignment) Validate() error {
	if a.LaboratoryID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "assignment must belong to a laboratory")
	}
	if a.RequestID <= 0 || a.SampleUnitID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "assignment must reference a request and a sample unit")
	}
	if a.MethodID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "assignment must reference a method")
	}
	if a.AnalystID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "assignment must reference an analyst")
	}
	if a.InstrumentID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "assignment must reference an instrument")
	}
	if _, ok := assignmentTransitions[a.Status]; !ok {
		return apperr.Newf(apperr.CodeInvalidArgument, "assignment status %q is not recognised", string(a.Status))
	}
	if a.Attempt < 1 {
		return apperr.New(apperr.CodeInvalidArgument, "assignment attempt must start at 1")
	}
	if a.ScheduledAt.IsZero() {
		return apperr.New(apperr.CodeInvalidArgument, "assignment schedule timestamp must be set")
	}
	if !a.DueAt.After(a.ScheduledAt) {
		return apperr.New(apperr.CodeInvalidArgument, "assignment deadline must be after the schedule timestamp")
	}
	return nil
}

// Start moves the assignment onto the instrument.
func (a *Assignment) Start(at time.Time) error {
	if err := a.transition(AssignmentRunning, at); err != nil {
		return err
	}
	started := at
	a.StartedAt = &started
	return nil
}

// Measure records that a raw value exists.
func (a *Assignment) Measure(at time.Time) error {
	if err := a.transition(AssignmentMeasured, at); err != nil {
		return err
	}
	measured := at
	a.MeasuredAt = &measured
	return nil
}

// Review accepts the measurement.
func (a *Assignment) Review(at time.Time) error {
	if err := a.transition(AssignmentReviewed, at); err != nil {
		return err
	}
	reviewed := at
	a.ReviewedAt = &reviewed
	return nil
}

// Repeat sends a rejected measurement back onto the instrument for a new attempt.
func (a *Assignment) Repeat(at time.Time) error {
	if err := a.transition(AssignmentRunning, at); err != nil {
		return err
	}
	a.Attempt++
	a.MeasuredAt = nil
	started := at
	a.StartedAt = &started
	return nil
}

// Void terminates the assignment without a usable result.
func (a *Assignment) Void(at time.Time) error {
	return a.transition(AssignmentVoided, at)
}

func (a *Assignment) transition(next AssignmentStatus, at time.Time) error {
	if !a.Status.CanTransitionTo(next) {
		return apperr.Newf(apperr.CodeFailedPrecondition,
			"assignment %d cannot move from %s to %s", a.ID, string(a.Status), string(next))
	}
	a.Status = next
	a.UpdatedAt = at
	return nil
}

// Overdue reports whether an unsettled assignment passed its deadline.
func (a Assignment) Overdue(now time.Time) bool {
	if a.Status.Settled() {
		return false
	}
	return !now.Before(a.DueAt)
}
