package analysis

import (
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

// InstrumentStatus is the availability state of a laboratory instrument.
type InstrumentStatus string

const (
	// InstrumentIdle means the instrument can take a new assignment.
	InstrumentIdle InstrumentStatus = "idle"
	// InstrumentBusy means the instrument is bound to one running assignment.
	InstrumentBusy InstrumentStatus = "busy"
	// InstrumentMaintenance means the instrument is withdrawn from service.
	InstrumentMaintenance InstrumentStatus = "maintenance"
)

// Instrument is a measuring device with a calibration window. Instruments are an
// exclusive resource: at most one assignment may hold an instrument at a time.
type Instrument struct {
	ID                 int64
	LaboratoryID       int64
	Code               string
	Model              string
	Status             InstrumentStatus
	CalibrationDueAt   time.Time
	ActiveAssignmentID *int64
	Version            int64
	UpdatedAt          time.Time
}

// Validate rejects instruments that cannot be persisted.
func (i Instrument) Validate() error {
	if i.LaboratoryID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "instrument must belong to a laboratory")
	}
	if strings.TrimSpace(i.Code) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "instrument code must not be empty")
	}
	if strings.TrimSpace(i.Model) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "instrument model must not be empty")
	}
	switch i.Status {
	case InstrumentIdle, InstrumentBusy, InstrumentMaintenance:
	default:
		return apperr.Newf(apperr.CodeInvalidArgument, "instrument status %q is not recognised", string(i.Status))
	}
	if i.CalibrationDueAt.IsZero() {
		return apperr.New(apperr.CodeInvalidArgument, "instrument calibration due date must be set")
	}
	if i.Status == InstrumentBusy && i.ActiveAssignmentID == nil {
		return apperr.Newf(apperr.CodeConflict, "instrument %s is busy without an active assignment", i.Code)
	}
	if i.Status != InstrumentBusy && i.ActiveAssignmentID != nil {
		return apperr.Newf(apperr.CodeConflict, "instrument %s holds an assignment while not busy", i.Code)
	}
	return nil
}

// CalibrationValid reports whether the calibration certificate still covers the
// given instant. The due instant itself is already out of calibration.
func (i Instrument) CalibrationValid(now time.Time) bool {
	return now.Before(i.CalibrationDueAt)
}

// EnsureAssignable is the single gate used before binding an assignment. It keeps
// the calibration rule and the exclusivity rule in one place so both the service
// and the batch scheduler apply identical semantics.
func (i Instrument) EnsureAssignable(now time.Time) error {
	switch i.Status {
	case InstrumentMaintenance:
		return apperr.Newf(apperr.CodeFailedPrecondition, "instrument %s is under maintenance", i.Code)
	case InstrumentBusy:
		return apperr.Newf(apperr.CodeConflict, "instrument %s already runs another assignment", i.Code)
	}
	if !i.CalibrationValid(now) {
		return apperr.Newf(apperr.CodeFailedPrecondition,
			"instrument %s calibration expired on %s", i.Code, i.CalibrationDueAt.Format(time.RFC3339))
	}
	return nil
}

// Occupy binds the instrument to an assignment.
func (i *Instrument) Occupy(assignmentID int64, at time.Time) error {
	if err := i.EnsureAssignable(at); err != nil {
		return err
	}
	if assignmentID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "assignment must be identified before occupying an instrument")
	}
	bound := assignmentID
	i.ActiveAssignmentID = &bound
	i.Status = InstrumentBusy
	i.UpdatedAt = at
	return nil
}

// Release unbinds the instrument after a measurement completes.
func (i *Instrument) Release(assignmentID int64, at time.Time) error {
	if i.ActiveAssignmentID == nil {
		return apperr.Newf(apperr.CodeFailedPrecondition, "instrument %s holds no assignment", i.Code)
	}
	if *i.ActiveAssignmentID != assignmentID {
		return apperr.Newf(apperr.CodeConflict,
			"instrument %s is held by assignment %d, not %d", i.Code, *i.ActiveAssignmentID, assignmentID)
	}
	i.ActiveAssignmentID = nil
	i.Status = InstrumentIdle
	i.UpdatedAt = at
	return nil
}
