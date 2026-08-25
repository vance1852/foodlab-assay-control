// Package analysis models the measurement side of the laboratory: accredited test
// methods, instruments with calibration windows, scheduled assignments, recorded
// results and the retest orders raised for out-of-limit findings.
package analysis

import (
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

// Method is an accredited test method with its regulatory limit.
type Method struct {
	ID              int64
	Code            string
	Name            string
	Matrix          string
	Analyte         string
	LimitValue      float64
	Unit            string
	TurnaroundHours int
	Active          bool
	CreatedAt       time.Time
}

// Validate rejects methods that cannot be persisted.
func (m Method) Validate() error {
	if strings.TrimSpace(m.Code) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "method code must not be empty")
	}
	if strings.TrimSpace(m.Name) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "method name must not be empty")
	}
	if strings.TrimSpace(m.Analyte) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "method analyte must not be empty")
	}
	if strings.TrimSpace(m.Unit) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "method unit must not be empty")
	}
	if m.LimitValue <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "method limit must be positive")
	}
	if m.TurnaroundHours <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "method turnaround must be positive")
	}
	return nil
}

// Verdict is the compliance judgement of a single measurement.
type Verdict string

const (
	// VerdictPass means the measured value is within the regulatory limit.
	VerdictPass Verdict = "pass"
	// VerdictFail means the measured value exceeds the regulatory limit.
	VerdictFail Verdict = "fail"
	// VerdictInconclusive means the run must be repeated, for example after a
	// quality control failure.
	VerdictInconclusive Verdict = "inconclusive"
)

// ParseVerdict validates an external verdict value.
func ParseVerdict(value string) (Verdict, error) {
	verdict := Verdict(strings.TrimSpace(strings.ToLower(value)))
	switch verdict {
	case VerdictPass, VerdictFail, VerdictInconclusive:
		return verdict, nil
	default:
		return "", apperr.Newf(apperr.CodeInvalidArgument, "verdict %q is not recognised", value)
	}
}

// Judge derives the verdict of a measurement against the method limit. Values at
// exactly the limit are compliant, which mirrors the national standard wording
// "not exceeding". A negative measurement is rejected as invalid input rather
// than silently treated as compliant.
func (m Method) Judge(value float64, unit string) (Verdict, error) {
	if !strings.EqualFold(strings.TrimSpace(unit), m.Unit) {
		return "", apperr.Newf(apperr.CodeInvalidArgument,
			"method %s reports results in %s, received %s", m.Code, m.Unit, unit)
	}
	if value < 0 {
		return "", apperr.New(apperr.CodeInvalidArgument, "measured value must not be negative")
	}
	if value > m.LimitValue {
		return VerdictFail, nil
	}
	return VerdictPass, nil
}

// Deadline computes the assignment deadline from the scheduling instant, honouring
// both the method turnaround and the contractual request allowance.
func (m Method) Deadline(scheduledAt time.Time, requestAllowance time.Duration) time.Time {
	methodDeadline := scheduledAt.Add(time.Duration(m.TurnaroundHours) * time.Hour)
	requestDeadline := scheduledAt.Add(requestAllowance)
	if requestDeadline.Before(methodDeadline) {
		return requestDeadline
	}
	return methodDeadline
}
