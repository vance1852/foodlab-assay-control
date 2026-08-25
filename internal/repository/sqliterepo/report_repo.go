package sqliterepo

import (
	"context"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/report"
)

type reportRepo struct {
	q queryer
}

const dispositionColumns = `id, laboratory_id, request_id, report_no, decision, summary,
	total_assays, failed_assays, issued_by, issued_at, notified_client`

func (r reportRepo) CreateDisposition(ctx context.Context, disposition report.Disposition) (report.Disposition, error) {
	if err := disposition.Validate(); err != nil {
		return report.Disposition{}, err
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO dispositions (laboratory_id, request_id, report_no, decision, summary,
			total_assays, failed_assays, issued_by, issued_at, notified_client)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		disposition.LaboratoryID, disposition.RequestID, disposition.ReportNo, string(disposition.Decision),
		disposition.Summary, disposition.TotalAssays, disposition.FailedAssays, disposition.IssuedBy,
		timeText(disposition.IssuedAt), boolValue(disposition.NotifiedClient),
	)
	if err != nil {
		return report.Disposition{}, mapError(err, "disposition")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return report.Disposition{}, mapError(err, "disposition")
	}
	disposition.ID = id
	return disposition, nil
}

func (r reportRepo) DispositionByRequest(ctx context.Context, laboratoryID, requestID int64) (report.Disposition, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT `+dispositionColumns+` FROM dispositions WHERE laboratory_id = ? AND request_id = ?`,
		laboratoryID, requestID)

	var (
		disposition report.Disposition
		decision    string
		issuedAt    string
		notified    int64
	)
	err := row.Scan(&disposition.ID, &disposition.LaboratoryID, &disposition.RequestID,
		&disposition.ReportNo, &decision, &disposition.Summary, &disposition.TotalAssays,
		&disposition.FailedAssays, &disposition.IssuedBy, &issuedAt, &notified)
	if err != nil {
		return report.Disposition{}, mapError(err, "disposition")
	}
	issued, err := parseTime(issuedAt, "disposition")
	if err != nil {
		return report.Disposition{}, err
	}
	disposition.Decision = report.Decision(decision)
	disposition.IssuedAt = issued
	disposition.NotifiedClient = notified != 0
	return disposition, nil
}

func (r reportRepo) MarkClientNotified(ctx context.Context, dispositionID int64, at time.Time) error {
	result, err := r.q.ExecContext(ctx,
		`UPDATE dispositions SET notified_client = 1 WHERE id = ? AND notified_client = 0`,
		dispositionID)
	if err != nil {
		return mapError(err, "disposition")
	}
	count, err := affectedRows(result, "disposition")
	if err != nil {
		return err
	}
	if count == 0 {
		return apperr.Newf(apperr.CodeFailedPrecondition,
			"disposition %d was already marked as notified", dispositionID)
	}
	return nil
}
