package sqliterepo

import (
	"context"
	"database/sql"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
)

type analysisRepo struct {
	q queryer
}

const methodColumns = `id, code, name, matrix, analyte, limit_value, unit, turnaround_hours, active, created_at`

func (r analysisRepo) CreateMethod(ctx context.Context, method analysis.Method) (analysis.Method, error) {
	if err := method.Validate(); err != nil {
		return analysis.Method{}, err
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO test_methods (code, name, matrix, analyte, limit_value, unit, turnaround_hours, active, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		method.Code, method.Name, method.Matrix, method.Analyte, method.LimitValue, method.Unit,
		method.TurnaroundHours, boolValue(method.Active), timeText(method.CreatedAt),
	)
	if err != nil {
		return analysis.Method{}, mapError(err, "test method")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return analysis.Method{}, mapError(err, "test method")
	}
	method.ID = id
	return method, nil
}

func (r analysisRepo) MethodByCode(ctx context.Context, code string) (analysis.Method, error) {
	row := r.q.QueryRowContext(ctx, `SELECT `+methodColumns+` FROM test_methods WHERE code = ?`, code)
	return scanMethod(row)
}

func (r analysisRepo) MethodByID(ctx context.Context, id int64) (analysis.Method, error) {
	row := r.q.QueryRowContext(ctx, `SELECT `+methodColumns+` FROM test_methods WHERE id = ?`, id)
	return scanMethod(row)
}

func (r analysisRepo) ListMethods(ctx context.Context) ([]analysis.Method, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT `+methodColumns+` FROM test_methods WHERE active = 1 ORDER BY code ASC`)
	if err != nil {
		return nil, mapError(err, "test method list")
	}
	defer rows.Close()

	methods := make([]analysis.Method, 0, 8)
	for rows.Next() {
		method, err := scanMethod(rows)
		if err != nil {
			return nil, err
		}
		methods = append(methods, method)
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err, "test method list")
	}
	return methods, nil
}

const instrumentColumns = `id, laboratory_id, code, model, status, calibration_due_at,
	active_assignment_id, version, updated_at`

func (r analysisRepo) CreateInstrument(ctx context.Context, instrument analysis.Instrument) (analysis.Instrument, error) {
	if err := instrument.Validate(); err != nil {
		return analysis.Instrument{}, err
	}
	if instrument.Version == 0 {
		instrument.Version = 1
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO instruments (laboratory_id, code, model, status, calibration_due_at,
			active_assignment_id, version, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		instrument.LaboratoryID, instrument.Code, instrument.Model, string(instrument.Status),
		timeText(instrument.CalibrationDueAt), nullInt(instrument.ActiveAssignmentID),
		instrument.Version, timeText(instrument.UpdatedAt),
	)
	if err != nil {
		return analysis.Instrument{}, mapError(err, "instrument")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return analysis.Instrument{}, mapError(err, "instrument")
	}
	instrument.ID = id
	return instrument, nil
}

func (r analysisRepo) InstrumentByID(ctx context.Context, laboratoryID, id int64) (analysis.Instrument, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT `+instrumentColumns+` FROM instruments WHERE laboratory_id = ? AND id = ?`,
		laboratoryID, id)
	return scanInstrument(row)
}

func (r analysisRepo) InstrumentByCode(ctx context.Context, laboratoryID int64, code string) (analysis.Instrument, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT `+instrumentColumns+` FROM instruments WHERE laboratory_id = ? AND code = ?`,
		laboratoryID, code)
	return scanInstrument(row)
}

func (r analysisRepo) ListInstruments(ctx context.Context, laboratoryID int64) ([]analysis.Instrument, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT `+instrumentColumns+` FROM instruments WHERE laboratory_id = ? ORDER BY code ASC`,
		laboratoryID)
	if err != nil {
		return nil, mapError(err, "instrument list")
	}
	defer rows.Close()

	instruments := make([]analysis.Instrument, 0, 8)
	for rows.Next() {
		instrument, err := scanInstrument(rows)
		if err != nil {
			return nil, err
		}
		instruments = append(instruments, instrument)
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err, "instrument list")
	}
	return instruments, nil
}

// OccupyInstrument binds an instrument to one assignment. The predicate enforces
// exclusivity and the calibration window inside the same statement, so two
// schedulers racing for the last idle instrument cannot both win.
func (r analysisRepo) OccupyInstrument(
	ctx context.Context,
	laboratoryID, instrumentID, assignmentID, expectedVersion int64,
	at time.Time,
) (analysis.Instrument, error) {
	if assignmentID <= 0 {
		return analysis.Instrument{}, apperr.New(apperr.CodeInvalidArgument,
			"assignment must be identified before occupying an instrument")
	}
	result, err := r.q.ExecContext(ctx, `
		UPDATE instruments
		SET status = 'busy', active_assignment_id = ?, version = version + 1, updated_at = ?
		WHERE id = ? AND laboratory_id = ? AND version = ?
			AND status = 'idle' AND active_assignment_id IS NULL AND calibration_due_at > ?`,
		assignmentID, timeText(at), instrumentID, laboratoryID, expectedVersion, timeText(at),
	)
	if err != nil {
		return analysis.Instrument{}, mapError(err, "instrument")
	}
	count, err := affectedRows(result, "instrument")
	if err != nil {
		return analysis.Instrument{}, err
	}
	if count == 0 {
		instrument, lookupErr := r.InstrumentByID(ctx, laboratoryID, instrumentID)
		if lookupErr != nil {
			return analysis.Instrument{}, lookupErr
		}
		if err := instrument.EnsureAssignable(at); err != nil {
			return analysis.Instrument{}, err
		}
		return analysis.Instrument{}, apperr.Newf(apperr.CodeConflict,
			"instrument %s was modified concurrently", instrument.Code)
	}
	return r.InstrumentByID(ctx, laboratoryID, instrumentID)
}

// ReleaseInstrument unbinds an instrument from the assignment that holds it.
func (r analysisRepo) ReleaseInstrument(
	ctx context.Context,
	laboratoryID, instrumentID, assignmentID int64,
	at time.Time,
) (analysis.Instrument, error) {
	result, err := r.q.ExecContext(ctx, `
		UPDATE instruments
		SET status = 'idle', active_assignment_id = NULL, version = version + 1, updated_at = ?
		WHERE id = ? AND laboratory_id = ? AND active_assignment_id = ?`,
		timeText(at), instrumentID, laboratoryID, assignmentID,
	)
	if err != nil {
		return analysis.Instrument{}, mapError(err, "instrument")
	}
	count, err := affectedRows(result, "instrument")
	if err != nil {
		return analysis.Instrument{}, err
	}
	if count == 0 {
		instrument, lookupErr := r.InstrumentByID(ctx, laboratoryID, instrumentID)
		if lookupErr != nil {
			return analysis.Instrument{}, lookupErr
		}
		return analysis.Instrument{}, apperr.Newf(apperr.CodeConflict,
			"instrument %s is not held by assignment %d", instrument.Code, assignmentID)
	}
	return r.InstrumentByID(ctx, laboratoryID, instrumentID)
}

func scanMethod(scanner rowScanner) (analysis.Method, error) {
	var (
		method    analysis.Method
		active    int64
		createdAt string
	)
	err := scanner.Scan(&method.ID, &method.Code, &method.Name, &method.Matrix, &method.Analyte,
		&method.LimitValue, &method.Unit, &method.TurnaroundHours, &active, &createdAt)
	if err != nil {
		return analysis.Method{}, mapError(err, "test method")
	}
	created, err := parseTime(createdAt, "test method")
	if err != nil {
		return analysis.Method{}, err
	}
	method.Active = active != 0
	method.CreatedAt = created
	return method, nil
}

func scanInstrument(scanner rowScanner) (analysis.Instrument, error) {
	var (
		instrument   analysis.Instrument
		status       string
		calibration  string
		assignmentID sql.NullInt64
		updatedAt    string
	)
	err := scanner.Scan(&instrument.ID, &instrument.LaboratoryID, &instrument.Code, &instrument.Model,
		&status, &calibration, &assignmentID, &instrument.Version, &updatedAt)
	if err != nil {
		return analysis.Instrument{}, mapError(err, "instrument")
	}
	due, err := parseTime(calibration, "instrument")
	if err != nil {
		return analysis.Instrument{}, err
	}
	updated, err := parseTime(updatedAt, "instrument")
	if err != nil {
		return analysis.Instrument{}, err
	}
	instrument.Status = analysis.InstrumentStatus(status)
	instrument.CalibrationDueAt = due
	instrument.ActiveAssignmentID = parseNullInt(assignmentID)
	instrument.UpdatedAt = updated
	return instrument, nil
}
