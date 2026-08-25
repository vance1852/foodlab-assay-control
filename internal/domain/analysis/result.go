package analysis

import (
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

// Result is one recorded measurement for an assignment attempt.
type Result struct {
	ID            int64
	AssignmentID  int64
	Attempt       int
	MeasuredValue float64
	Unit          string
	Verdict       Verdict
	ControlPassed bool
	Remark        string
	RecordedBy    int64
	RecordedAt    time.Time
	ReviewedBy    *int64
	ReviewedAt    *time.Time
	ReviewNote    string
}

// Validate rejects results that cannot be persisted.
func (r Result) Validate() error {
	if r.AssignmentID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "result must reference an assignment")
	}
	if r.Attempt < 1 {
		return apperr.New(apperr.CodeInvalidArgument, "result attempt must start at 1")
	}
	if r.MeasuredValue < 0 {
		return apperr.New(apperr.CodeInvalidArgument, "measured value must not be negative")
	}
	if strings.TrimSpace(r.Unit) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "result unit must not be empty")
	}
	switch r.Verdict {
	case VerdictPass, VerdictFail, VerdictInconclusive:
	default:
		return apperr.Newf(apperr.CodeInvalidArgument, "verdict %q is not recognised", string(r.Verdict))
	}
	if r.RecordedBy <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "result must record the analyst")
	}
	if r.RecordedAt.IsZero() {
		return apperr.New(apperr.CodeInvalidArgument, "result timestamp must be set")
	}
	return nil
}

// Reviewed reports whether a quality reviewer accepted the result.
func (r Result) Reviewed() bool {
	return r.ReviewedBy != nil && r.ReviewedAt != nil
}

// RequiresRetest reports whether the result forces a retest order. An
// out-of-limit finding and a failed quality control both block the report until
// the reviewer resolves the retest.
func (r Result) RequiresRetest() bool {
	return r.Verdict == VerdictFail || r.Verdict == VerdictInconclusive || !r.ControlPassed
}

// Accept records the reviewer decision on the result.
func (r *Result) Accept(reviewerID int64, note string, at time.Time) error {
	if reviewerID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "reviewer must be identified")
	}
	if r.Reviewed() {
		return apperr.Newf(apperr.CodeFailedPrecondition, "result %d was already reviewed", r.ID)
	}
	reviewer := reviewerID
	reviewedAt := at
	r.ReviewedBy = &reviewer
	r.ReviewedAt = &reviewedAt
	r.ReviewNote = strings.TrimSpace(note)
	return nil
}

// RetestStatus is the lifecycle state of a retest order.
type RetestStatus string

const (
	// RetestOpen means the finding is still pending a quality decision.
	RetestOpen RetestStatus = "open"
	// RetestResolved means the reviewer confirmed the finding is handled.
	RetestResolved RetestStatus = "resolved"
	// RetestRejected means the reviewer dismissed the retest request.
	RetestRejected RetestStatus = "rejected"
)

// RetestOrder records that a finding must be repeated or adjudicated before the
// laboratory may issue a report.
type RetestOrder struct {
	ID           int64
	LaboratoryID int64
	RequestID    int64
	AssignmentID int64
	Reason       string
	Status       RetestStatus
	OpenedBy     int64
	OpenedAt     time.Time
	ResolvedBy   *int64
	ResolvedAt   *time.Time
	Resolution   string
}

// Validate rejects retest orders that cannot be persisted.
func (o RetestOrder) Validate() error {
	if o.RequestID <= 0 || o.AssignmentID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "retest order must reference a request and an assignment")
	}
	if strings.TrimSpace(o.Reason) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "retest reason must not be empty")
	}
	switch o.Status {
	case RetestOpen, RetestResolved, RetestRejected:
	default:
		return apperr.Newf(apperr.CodeInvalidArgument, "retest status %q is not recognised", string(o.Status))
	}
	return nil
}

// Pending reports whether the order still blocks report issuance.
func (o RetestOrder) Pending() bool {
	return o.Status == RetestOpen
}

// Resolve closes the retest order with a documented decision.
func (o *RetestOrder) Resolve(status RetestStatus, reviewerID int64, resolution string, at time.Time) error {
	if status != RetestResolved && status != RetestRejected {
		return apperr.Newf(apperr.CodeInvalidArgument, "retest orders cannot be closed as %q", string(status))
	}
	if !o.Pending() {
		return apperr.Newf(apperr.CodeFailedPrecondition, "retest order %d is already %s", o.ID, string(o.Status))
	}
	if reviewerID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "reviewer must be identified")
	}
	if strings.TrimSpace(resolution) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "retest resolution must be documented")
	}
	reviewer := reviewerID
	resolvedAt := at
	o.Status = status
	o.ResolvedBy = &reviewer
	o.ResolvedAt = &resolvedAt
	o.Resolution = strings.TrimSpace(resolution)
	return nil
}
