// Package report models the regulated outcome of an inspection request: the
// disposition decision, its report number and the summary that is handed back to
// the client and to the food safety authority.
package report

import (
	"fmt"
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
)

// Decision is the compliance conclusion of a whole request.
type Decision string

const (
	// DecisionCompliant means every reviewed measurement is within limits.
	DecisionCompliant Decision = "compliant"
	// DecisionNonCompliant means at least one measurement exceeded its limit.
	DecisionNonCompliant Decision = "non_compliant"
	// DecisionWithdrawn means the client withdrew the request before testing.
	DecisionWithdrawn Decision = "withdrawn"
)

// ParseDecision validates an external decision value.
func ParseDecision(value string) (Decision, error) {
	decision := Decision(strings.TrimSpace(strings.ToLower(value)))
	switch decision {
	case DecisionCompliant, DecisionNonCompliant, DecisionWithdrawn:
		return decision, nil
	default:
		return "", apperr.Newf(apperr.CodeInvalidArgument, "decision %q is not recognised", value)
	}
}

// Disposition is the issued report record.
type Disposition struct {
	ID             int64
	LaboratoryID   int64
	RequestID      int64
	ReportNo       string
	Decision       Decision
	Summary        string
	TotalAssays    int
	FailedAssays   int
	IssuedBy       int64
	IssuedAt       time.Time
	NotifiedClient bool
}

// Validate rejects dispositions that cannot be persisted.
func (d Disposition) Validate() error {
	if d.LaboratoryID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "disposition must belong to a laboratory")
	}
	if d.RequestID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "disposition must reference a request")
	}
	if strings.TrimSpace(d.ReportNo) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "report number must not be empty")
	}
	if _, err := ParseDecision(string(d.Decision)); err != nil {
		return err
	}
	if d.TotalAssays <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "a report must cover at least one assay")
	}
	if d.FailedAssays < 0 || d.FailedAssays > d.TotalAssays {
		return apperr.New(apperr.CodeInvalidArgument, "failed assay count must fall inside the covered assays")
	}
	if d.Decision == DecisionNonCompliant && d.FailedAssays == 0 {
		return apperr.New(apperr.CodeConflict, "a non compliant report must list at least one failed assay")
	}
	if d.Decision == DecisionCompliant && d.FailedAssays > 0 {
		return apperr.New(apperr.CodeConflict, "a compliant report must not list failed assays")
	}
	if d.IssuedBy <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "disposition must record the issuing reviewer")
	}
	if d.IssuedAt.IsZero() {
		return apperr.New(apperr.CodeInvalidArgument, "issue timestamp must be set")
	}
	return nil
}

// Conclude derives the decision and summary from the reviewed results of a
// request. Callers must pass every result that the report covers; an empty set is
// rejected so an unreported request can never be closed as compliant.
func Conclude(results []analysis.Result) (Decision, int, string, error) {
	if len(results) == 0 {
		return "", 0, "", apperr.New(apperr.CodeFailedPrecondition,
			"a report requires at least one reviewed measurement")
	}
	failed := 0
	for _, result := range results {
		if !result.Reviewed() {
			return "", 0, "", apperr.Newf(apperr.CodeFailedPrecondition,
				"measurement %d is not reviewed yet", result.ID)
		}
		if result.Verdict == analysis.VerdictInconclusive {
			return "", 0, "", apperr.Newf(apperr.CodeFailedPrecondition,
				"measurement %d is inconclusive and must be repeated", result.ID)
		}
		if result.Verdict == analysis.VerdictFail {
			failed++
		}
	}
	decision := DecisionCompliant
	if failed > 0 {
		decision = DecisionNonCompliant
	}
	summary := fmt.Sprintf("%d of %d reviewed assays exceeded the regulatory limit", failed, len(results))
	return decision, failed, summary, nil
}

// FormatReportNo builds the human readable report number.
func FormatReportNo(labCode string, issuedAt time.Time, sequence int64) string {
	return fmt.Sprintf("%s-%s-%05d", strings.ToUpper(labCode), issuedAt.Format("20060102"), sequence)
}
