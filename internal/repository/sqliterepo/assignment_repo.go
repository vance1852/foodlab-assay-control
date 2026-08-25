package sqliterepo

import (
	"context"
	"database/sql"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
)

const assignmentColumns = `id, laboratory_id, request_id, sample_unit_id, method_id, analyst_id,
	instrument_id, status, attempt, version, scheduled_at, due_at, started_at, measured_at, reviewed_at, updated_at`

func (r analysisRepo) CreateAssignment(ctx context.Context, assignment analysis.Assignment) (analysis.Assignment, error) {
	if err := assignment.Validate(); err != nil {
		return analysis.Assignment{}, err
	}
	if assignment.Version == 0 {
		assignment.Version = 1
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO test_assignments (laboratory_id, request_id, sample_unit_id, method_id, analyst_id,
			instrument_id, status, attempt, version, scheduled_at, due_at, started_at, measured_at, reviewed_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		assignment.LaboratoryID, assignment.RequestID, assignment.SampleUnitID, assignment.MethodID,
		assignment.AnalystID, assignment.InstrumentID, string(assignment.Status), assignment.Attempt,
		assignment.Version, timeText(assignment.ScheduledAt), timeText(assignment.DueAt),
		nullTimeText(assignment.StartedAt), nullTimeText(assignment.MeasuredAt),
		nullTimeText(assignment.ReviewedAt), timeText(assignment.UpdatedAt),
	)
	if err != nil {
		return analysis.Assignment{}, mapError(err, "test assignment")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return analysis.Assignment{}, mapError(err, "test assignment")
	}
	assignment.ID = id
	return assignment, nil
}

func (r analysisRepo) AssignmentByID(ctx context.Context, laboratoryID, id int64) (analysis.Assignment, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT `+assignmentColumns+` FROM test_assignments WHERE laboratory_id = ? AND id = ?`,
		laboratoryID, id)
	return scanAssignment(row)
}

func (r analysisRepo) AssignmentsByRequest(ctx context.Context, laboratoryID, requestID int64) ([]analysis.Assignment, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT `+assignmentColumns+` FROM test_assignments
		 WHERE laboratory_id = ? AND request_id = ?
		 ORDER BY id ASC`,
		laboratoryID, requestID)
	if err != nil {
		return nil, mapError(err, "test assignment list")
	}
	defer rows.Close()

	assignments := make([]analysis.Assignment, 0, 4)
	for rows.Next() {
		assignment, err := scanAssignment(rows)
		if err != nil {
			return nil, err
		}
		assignments = append(assignments, assignment)
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err, "test assignment list")
	}
	return assignments, nil
}

// UpdateAssignment applies an optimistic update keyed on the observed version.
func (r analysisRepo) UpdateAssignment(ctx context.Context, assignment analysis.Assignment) (analysis.Assignment, error) {
	if assignment.ID <= 0 {
		return analysis.Assignment{}, apperr.New(apperr.CodeInvalidArgument, "assignment identifier is required")
	}
	if err := assignment.Validate(); err != nil {
		return analysis.Assignment{}, err
	}
	next := assignment.Version + 1
	result, err := r.q.ExecContext(ctx, `
		UPDATE test_assignments
		SET analyst_id = ?, instrument_id = ?, status = ?, attempt = ?, version = ?,
			due_at = ?, started_at = ?, measured_at = ?, reviewed_at = ?, updated_at = ?
		WHERE id = ? AND laboratory_id = ? AND version = ?`,
		assignment.AnalystID, assignment.InstrumentID, string(assignment.Status), assignment.Attempt,
		next, timeText(assignment.DueAt), nullTimeText(assignment.StartedAt),
		nullTimeText(assignment.MeasuredAt), nullTimeText(assignment.ReviewedAt),
		timeText(assignment.UpdatedAt), assignment.ID, assignment.LaboratoryID, assignment.Version,
	)
	if err != nil {
		return analysis.Assignment{}, mapError(err, "test assignment")
	}
	count, err := affectedRows(result, "test assignment")
	if err != nil {
		return analysis.Assignment{}, err
	}
	if count == 0 {
		return analysis.Assignment{}, apperr.Newf(apperr.CodeConflict,
			"test assignment %d was modified concurrently", assignment.ID)
	}
	assignment.Version = next
	return assignment, nil
}

const resultColumns = `id, assignment_id, attempt, measured_value, unit, verdict, control_passed,
	remark, recorded_by, recorded_at, reviewed_by, reviewed_at, review_note`

func (r analysisRepo) CreateResult(ctx context.Context, result analysis.Result) (analysis.Result, error) {
	if err := result.Validate(); err != nil {
		return analysis.Result{}, err
	}
	inserted, err := r.q.ExecContext(ctx, `
		INSERT INTO assay_results (assignment_id, attempt, measured_value, unit, verdict, control_passed,
			remark, recorded_by, recorded_at, reviewed_by, reviewed_at, review_note)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		result.AssignmentID, result.Attempt, result.MeasuredValue, result.Unit, string(result.Verdict),
		boolValue(result.ControlPassed), result.Remark, result.RecordedBy, timeText(result.RecordedAt),
		nullInt(result.ReviewedBy), nullTimeText(result.ReviewedAt), result.ReviewNote,
	)
	if err != nil {
		return analysis.Result{}, mapError(err, "assay result")
	}
	id, err := inserted.LastInsertId()
	if err != nil {
		return analysis.Result{}, mapError(err, "assay result")
	}
	result.ID = id
	return result, nil
}

func (r analysisRepo) UpdateResult(ctx context.Context, result analysis.Result) (analysis.Result, error) {
	if result.ID <= 0 {
		return analysis.Result{}, apperr.New(apperr.CodeInvalidArgument, "result identifier is required")
	}
	if err := result.Validate(); err != nil {
		return analysis.Result{}, err
	}
	updated, err := r.q.ExecContext(ctx, `
		UPDATE assay_results
		SET measured_value = ?, unit = ?, verdict = ?, control_passed = ?, remark = ?,
			reviewed_by = ?, reviewed_at = ?, review_note = ?
		WHERE id = ?`,
		result.MeasuredValue, result.Unit, string(result.Verdict), boolValue(result.ControlPassed),
		result.Remark, nullInt(result.ReviewedBy), nullTimeText(result.ReviewedAt), result.ReviewNote,
		result.ID,
	)
	if err != nil {
		return analysis.Result{}, mapError(err, "assay result")
	}
	count, err := affectedRows(updated, "assay result")
	if err != nil {
		return analysis.Result{}, err
	}
	if count == 0 {
		return analysis.Result{}, apperr.Newf(apperr.CodeNotFound, "assay result %d was not found", result.ID)
	}
	return result, nil
}

// LatestResultByAssignment returns the newest attempt of an assignment.
func (r analysisRepo) LatestResultByAssignment(ctx context.Context, assignmentID int64) (analysis.Result, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT `+resultColumns+` FROM assay_results
		 WHERE assignment_id = ?
		 ORDER BY attempt DESC
		 LIMIT 1`,
		assignmentID)
	return scanResult(row)
}

// ResultsByRequest returns the newest attempt of every assignment of a request.
// The report path relies on this projection, so the join keeps one row per
// assignment even when earlier attempts were repeated.
func (r analysisRepo) ResultsByRequest(ctx context.Context, laboratoryID, requestID int64) ([]analysis.Result, error) {
	rows, err := r.q.QueryContext(ctx, `
		SELECT r.id, r.assignment_id, r.attempt, r.measured_value, r.unit, r.verdict, r.control_passed,
			r.remark, r.recorded_by, r.recorded_at, r.reviewed_by, r.reviewed_at, r.review_note
		FROM assay_results r
		JOIN test_assignments a ON a.id = r.assignment_id
		WHERE a.laboratory_id = ? AND a.request_id = ? AND r.attempt = a.attempt
		ORDER BY r.assignment_id ASC`,
		laboratoryID, requestID)
	if err != nil {
		return nil, mapError(err, "assay result list")
	}
	defer rows.Close()

	results := make([]analysis.Result, 0, 4)
	for rows.Next() {
		result, err := scanResult(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err, "assay result list")
	}
	return results, nil
}

const retestColumns = `id, laboratory_id, request_id, assignment_id, reason, status, opened_by,
	opened_at, resolved_by, resolved_at, resolution`

func (r analysisRepo) CreateRetestOrder(ctx context.Context, order analysis.RetestOrder) (analysis.RetestOrder, error) {
	if err := order.Validate(); err != nil {
		return analysis.RetestOrder{}, err
	}
	inserted, err := r.q.ExecContext(ctx, `
		INSERT INTO retest_orders (laboratory_id, request_id, assignment_id, reason, status, opened_by,
			opened_at, resolved_by, resolved_at, resolution)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		order.LaboratoryID, order.RequestID, order.AssignmentID, order.Reason, string(order.Status),
		order.OpenedBy, timeText(order.OpenedAt), nullInt(order.ResolvedBy),
		nullTimeText(order.ResolvedAt), order.Resolution,
	)
	if err != nil {
		return analysis.RetestOrder{}, mapError(err, "retest order")
	}
	id, err := inserted.LastInsertId()
	if err != nil {
		return analysis.RetestOrder{}, mapError(err, "retest order")
	}
	order.ID = id
	return order, nil
}

func (r analysisRepo) UpdateRetestOrder(ctx context.Context, order analysis.RetestOrder) (analysis.RetestOrder, error) {
	if order.ID <= 0 {
		return analysis.RetestOrder{}, apperr.New(apperr.CodeInvalidArgument, "retest order identifier is required")
	}
	if err := order.Validate(); err != nil {
		return analysis.RetestOrder{}, err
	}
	updated, err := r.q.ExecContext(ctx, `
		UPDATE retest_orders
		SET reason = ?, status = ?, resolved_by = ?, resolved_at = ?, resolution = ?
		WHERE id = ? AND laboratory_id = ?`,
		order.Reason, string(order.Status), nullInt(order.ResolvedBy), nullTimeText(order.ResolvedAt),
		order.Resolution, order.ID, order.LaboratoryID,
	)
	if err != nil {
		return analysis.RetestOrder{}, mapError(err, "retest order")
	}
	count, err := affectedRows(updated, "retest order")
	if err != nil {
		return analysis.RetestOrder{}, err
	}
	if count == 0 {
		return analysis.RetestOrder{}, apperr.Newf(apperr.CodeNotFound, "retest order %d was not found", order.ID)
	}
	return order, nil
}

func (r analysisRepo) RetestOrdersByRequest(ctx context.Context, laboratoryID, requestID int64) ([]analysis.RetestOrder, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT `+retestColumns+` FROM retest_orders
		 WHERE laboratory_id = ? AND request_id = ?
		 ORDER BY id ASC`,
		laboratoryID, requestID)
	if err != nil {
		return nil, mapError(err, "retest order list")
	}
	defer rows.Close()

	orders := make([]analysis.RetestOrder, 0, 4)
	for rows.Next() {
		order, err := scanRetestOrder(rows)
		if err != nil {
			return nil, err
		}
		orders = append(orders, order)
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err, "retest order list")
	}
	return orders, nil
}

func scanAssignment(scanner rowScanner) (analysis.Assignment, error) {
	var (
		assignment  analysis.Assignment
		status      string
		scheduledAt string
		dueAt       string
		startedAt   sql.NullString
		measuredAt  sql.NullString
		reviewedAt  sql.NullString
		updatedAt   string
	)
	err := scanner.Scan(&assignment.ID, &assignment.LaboratoryID, &assignment.RequestID,
		&assignment.SampleUnitID, &assignment.MethodID, &assignment.AnalystID, &assignment.InstrumentID,
		&status, &assignment.Attempt, &assignment.Version, &scheduledAt, &dueAt, &startedAt,
		&measuredAt, &reviewedAt, &updatedAt)
	if err != nil {
		return analysis.Assignment{}, mapError(err, "test assignment")
	}
	scheduled, err := parseTime(scheduledAt, "test assignment")
	if err != nil {
		return analysis.Assignment{}, err
	}
	due, err := parseTime(dueAt, "test assignment")
	if err != nil {
		return analysis.Assignment{}, err
	}
	started, err := parseNullTime(startedAt, "test assignment")
	if err != nil {
		return analysis.Assignment{}, err
	}
	measured, err := parseNullTime(measuredAt, "test assignment")
	if err != nil {
		return analysis.Assignment{}, err
	}
	reviewed, err := parseNullTime(reviewedAt, "test assignment")
	if err != nil {
		return analysis.Assignment{}, err
	}
	updated, err := parseTime(updatedAt, "test assignment")
	if err != nil {
		return analysis.Assignment{}, err
	}
	assignment.Status = analysis.AssignmentStatus(status)
	assignment.ScheduledAt = scheduled
	assignment.DueAt = due
	assignment.StartedAt = started
	assignment.MeasuredAt = measured
	assignment.ReviewedAt = reviewed
	assignment.UpdatedAt = updated
	return assignment, nil
}

func scanResult(scanner rowScanner) (analysis.Result, error) {
	var (
		result        analysis.Result
		verdict       string
		controlPassed int64
		recordedAt    string
		reviewedBy    sql.NullInt64
		reviewedAt    sql.NullString
	)
	err := scanner.Scan(&result.ID, &result.AssignmentID, &result.Attempt, &result.MeasuredValue,
		&result.Unit, &verdict, &controlPassed, &result.Remark, &result.RecordedBy, &recordedAt,
		&reviewedBy, &reviewedAt, &result.ReviewNote)
	if err != nil {
		return analysis.Result{}, mapError(err, "assay result")
	}
	recorded, err := parseTime(recordedAt, "assay result")
	if err != nil {
		return analysis.Result{}, err
	}
	reviewed, err := parseNullTime(reviewedAt, "assay result")
	if err != nil {
		return analysis.Result{}, err
	}
	result.Verdict = analysis.Verdict(verdict)
	result.ControlPassed = controlPassed != 0
	result.RecordedAt = recorded
	result.ReviewedBy = parseNullInt(reviewedBy)
	result.ReviewedAt = reviewed
	return result, nil
}

func scanRetestOrder(scanner rowScanner) (analysis.RetestOrder, error) {
	var (
		order      analysis.RetestOrder
		status     string
		openedAt   string
		resolvedBy sql.NullInt64
		resolvedAt sql.NullString
	)
	err := scanner.Scan(&order.ID, &order.LaboratoryID, &order.RequestID, &order.AssignmentID,
		&order.Reason, &status, &order.OpenedBy, &openedAt, &resolvedBy, &resolvedAt, &order.Resolution)
	if err != nil {
		return analysis.RetestOrder{}, mapError(err, "retest order")
	}
	opened, err := parseTime(openedAt, "retest order")
	if err != nil {
		return analysis.RetestOrder{}, err
	}
	resolved, err := parseNullTime(resolvedAt, "retest order")
	if err != nil {
		return analysis.RetestOrder{}, err
	}
	order.Status = analysis.RetestStatus(status)
	order.OpenedAt = opened
	order.ResolvedBy = parseNullInt(resolvedBy)
	order.ResolvedAt = resolved
	return order, nil
}
