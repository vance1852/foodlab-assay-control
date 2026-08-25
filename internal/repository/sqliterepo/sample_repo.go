package sqliterepo

import (
	"context"
	"database/sql"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
)

type sampleRepo struct {
	q queryer
}

const sampleColumns = `id, request_id, laboratory_id, code, description, mass_grams, status,
	slot_id, stored_at, released_at, created_at, updated_at`

func (r sampleRepo) CreateSampleUnit(ctx context.Context, unit assay.SampleUnit) (assay.SampleUnit, error) {
	if err := unit.Validate(); err != nil {
		return assay.SampleUnit{}, err
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO sample_units (request_id, laboratory_id, code, description, mass_grams, status,
			slot_id, stored_at, released_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		unit.RequestID, unit.LaboratoryID, unit.Code, unit.Description, unit.MassGrams,
		string(unit.Status), nullInt(unit.SlotID), nullTimeText(unit.StoredAt),
		nullTimeText(unit.ReleasedAt), timeText(unit.CreatedAt), timeText(unit.UpdatedAt),
	)
	if err != nil {
		return assay.SampleUnit{}, mapError(err, "sample unit")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return assay.SampleUnit{}, mapError(err, "sample unit")
	}
	unit.ID = id
	return unit, nil
}

func (r sampleRepo) SampleUnitByID(ctx context.Context, laboratoryID, id int64) (assay.SampleUnit, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT `+sampleColumns+` FROM sample_units WHERE laboratory_id = ? AND id = ?`,
		laboratoryID, id)
	return scanSampleUnit(row)
}

// SampleUnitsByRequest returns an independent slice for every call. Callers may
// sort or mutate the result without affecting other readers.
func (r sampleRepo) SampleUnitsByRequest(ctx context.Context, laboratoryID, requestID int64) ([]assay.SampleUnit, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT `+sampleColumns+` FROM sample_units
		 WHERE laboratory_id = ? AND request_id = ?
		 ORDER BY id ASC`,
		laboratoryID, requestID)
	if err != nil {
		return nil, mapError(err, "sample unit list")
	}
	defer rows.Close()

	units := make([]assay.SampleUnit, 0, 4)
	for rows.Next() {
		unit, err := scanSampleUnit(rows)
		if err != nil {
			return nil, err
		}
		units = append(units, unit)
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err, "sample unit list")
	}
	return units, nil
}

func (r sampleRepo) UpdateSampleUnit(ctx context.Context, unit assay.SampleUnit) (assay.SampleUnit, error) {
	if unit.ID <= 0 {
		return assay.SampleUnit{}, apperr.New(apperr.CodeInvalidArgument, "sample unit identifier is required")
	}
	if err := unit.Validate(); err != nil {
		return assay.SampleUnit{}, err
	}
	result, err := r.q.ExecContext(ctx, `
		UPDATE sample_units
		SET description = ?, mass_grams = ?, status = ?, slot_id = ?, stored_at = ?, released_at = ?, updated_at = ?
		WHERE id = ? AND laboratory_id = ?`,
		unit.Description, unit.MassGrams, string(unit.Status), nullInt(unit.SlotID),
		nullTimeText(unit.StoredAt), nullTimeText(unit.ReleasedAt), timeText(unit.UpdatedAt),
		unit.ID, unit.LaboratoryID,
	)
	if err != nil {
		return assay.SampleUnit{}, mapError(err, "sample unit")
	}
	count, err := affectedRows(result, "sample unit")
	if err != nil {
		return assay.SampleUnit{}, err
	}
	if count == 0 {
		return assay.SampleUnit{}, apperr.Newf(apperr.CodeNotFound, "sample unit %s was not found", unit.Code)
	}
	return unit, nil
}

func scanSampleUnit(scanner rowScanner) (assay.SampleUnit, error) {
	var (
		unit       assay.SampleUnit
		status     string
		slotID     sql.NullInt64
		storedAt   sql.NullString
		releasedAt sql.NullString
		createdAt  string
		updatedAt  string
	)
	err := scanner.Scan(&unit.ID, &unit.RequestID, &unit.LaboratoryID, &unit.Code, &unit.Description,
		&unit.MassGrams, &status, &slotID, &storedAt, &releasedAt, &createdAt, &updatedAt)
	if err != nil {
		return assay.SampleUnit{}, mapError(err, "sample unit")
	}
	stored, err := parseNullTime(storedAt, "sample unit")
	if err != nil {
		return assay.SampleUnit{}, err
	}
	released, err := parseNullTime(releasedAt, "sample unit")
	if err != nil {
		return assay.SampleUnit{}, err
	}
	created, err := parseTime(createdAt, "sample unit")
	if err != nil {
		return assay.SampleUnit{}, err
	}
	updated, err := parseTime(updatedAt, "sample unit")
	if err != nil {
		return assay.SampleUnit{}, err
	}
	unit.Status = assay.SampleStatus(status)
	unit.SlotID = parseNullInt(slotID)
	unit.StoredAt = stored
	unit.ReleasedAt = released
	unit.CreatedAt = created
	unit.UpdatedAt = updated
	return unit, nil
}
