package sqliterepo

import (
	"context"
	"database/sql"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/retention"
)

type retentionRepo struct {
	q queryer
}

const slotColumns = `id, laboratory_id, code, zone, temperature_c, capacity, used_count, status,
	version, updated_at, last_release_at`

func (r retentionRepo) CreateSlot(ctx context.Context, slot retention.Slot) (retention.Slot, error) {
	if err := slot.Validate(); err != nil {
		return retention.Slot{}, err
	}
	if slot.Version == 0 {
		slot.Version = 1
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO retention_slots (laboratory_id, code, zone, temperature_c, capacity, used_count,
			status, version, updated_at, last_release_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		slot.LaboratoryID, slot.Code, slot.Zone, slot.TemperatureC, slot.Capacity, slot.UsedCount,
		string(slot.Status), slot.Version, timeText(slot.UpdatedAt), nullTimeText(slot.LastReleaseAt),
	)
	if err != nil {
		return retention.Slot{}, mapError(err, "retention slot")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return retention.Slot{}, mapError(err, "retention slot")
	}
	slot.ID = id
	return slot, nil
}

func (r retentionRepo) SlotByID(ctx context.Context, laboratoryID, id int64) (retention.Slot, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT `+slotColumns+` FROM retention_slots WHERE laboratory_id = ? AND id = ?`,
		laboratoryID, id)
	return scanSlot(row)
}

func (r retentionRepo) SlotByCode(ctx context.Context, laboratoryID int64, code string) (retention.Slot, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT `+slotColumns+` FROM retention_slots WHERE laboratory_id = ? AND code = ?`,
		laboratoryID, code)
	return scanSlot(row)
}

func (r retentionRepo) ListSlots(ctx context.Context, laboratoryID int64) ([]retention.Slot, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT `+slotColumns+` FROM retention_slots WHERE laboratory_id = ? ORDER BY code ASC`,
		laboratoryID)
	if err != nil {
		return nil, mapError(err, "retention slot list")
	}
	defer rows.Close()

	slots := make([]retention.Slot, 0, 8)
	for rows.Next() {
		slot, err := scanSlot(rows)
		if err != nil {
			return nil, err
		}
		slots = append(slots, slot)
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err, "retention slot list")
	}
	return slots, nil
}

// ReserveSlot claims one retention position with a single conditional statement.
// The capacity predicate lives in SQL on purpose: two concurrent intake requests
// that both read the same free capacity must not both succeed, and a service
// level check-then-write cannot provide that guarantee.
func (r retentionRepo) ReserveSlot(
	ctx context.Context,
	laboratoryID, slotID int64,
	expectedVersion int64,
	at time.Time,
) (retention.Slot, error) {
	result, err := r.q.ExecContext(ctx, `
		UPDATE retention_slots
		SET used_count = used_count + 1,
			status = CASE WHEN used_count + 1 >= capacity THEN 'full' ELSE status END,
			version = version + 1,
			updated_at = ?
		WHERE id = ? AND laboratory_id = ? AND version = ? AND status <> 'maintenance' AND used_count < capacity`,
		timeText(at), slotID, laboratoryID, expectedVersion,
	)
	if err != nil {
		return retention.Slot{}, mapError(err, "retention slot")
	}
	count, err := affectedRows(result, "retention slot")
	if err != nil {
		return retention.Slot{}, err
	}
	if count == 0 {
		return retention.Slot{}, r.explainReservationFailure(ctx, laboratoryID, slotID, expectedVersion)
	}
	return r.SlotByID(ctx, laboratoryID, slotID)
}

// explainReservationFailure turns a zero row update into the precise business
// error, which keeps the API answer actionable for the intake officer.
func (r retentionRepo) explainReservationFailure(ctx context.Context, laboratoryID, slotID, expectedVersion int64) error {
	slot, err := r.SlotByID(ctx, laboratoryID, slotID)
	if err != nil {
		return err
	}
	switch {
	case slot.Status == retention.SlotMaintenance:
		return apperr.Newf(apperr.CodeFailedPrecondition, "retention slot %s is under maintenance", slot.Code)
	case slot.Free() <= 0:
		return apperr.Newf(apperr.CodeExhausted,
			"retention slot %s has no free position (capacity %d)", slot.Code, slot.Capacity)
	case slot.Version != expectedVersion:
		return apperr.Newf(apperr.CodeConflict,
			"retention slot %s was modified concurrently", slot.Code)
	default:
		return apperr.Newf(apperr.CodeConflict, "retention slot %s could not be reserved", slot.Code)
	}
}

// ReleaseSlot frees one position. The guard on used_count keeps the counter from
// going negative even if two disposals race.
func (r retentionRepo) ReleaseSlot(ctx context.Context, laboratoryID, slotID int64, at time.Time) (retention.Slot, error) {
	result, err := r.q.ExecContext(ctx, `
		UPDATE retention_slots
		SET used_count = used_count - 1,
			status = CASE WHEN status = 'full' THEN 'available' ELSE status END,
			version = version + 1,
			updated_at = ?,
			last_release_at = ?
		WHERE id = ? AND laboratory_id = ? AND used_count > 0`,
		timeText(at), timeText(at), slotID, laboratoryID,
	)
	if err != nil {
		return retention.Slot{}, mapError(err, "retention slot")
	}
	count, err := affectedRows(result, "retention slot")
	if err != nil {
		return retention.Slot{}, err
	}
	if count == 0 {
		slot, lookupErr := r.SlotByID(ctx, laboratoryID, slotID)
		if lookupErr != nil {
			return retention.Slot{}, lookupErr
		}
		return retention.Slot{}, apperr.Newf(apperr.CodeFailedPrecondition,
			"retention slot %s has no occupied position to release", slot.Code)
	}
	return r.SlotByID(ctx, laboratoryID, slotID)
}

func scanSlot(scanner rowScanner) (retention.Slot, error) {
	var (
		slot          retention.Slot
		status        string
		updatedAt     string
		lastReleaseAt sql.NullString
	)
	err := scanner.Scan(&slot.ID, &slot.LaboratoryID, &slot.Code, &slot.Zone, &slot.TemperatureC,
		&slot.Capacity, &slot.UsedCount, &status, &slot.Version, &updatedAt, &lastReleaseAt)
	if err != nil {
		return retention.Slot{}, mapError(err, "retention slot")
	}
	updated, err := parseTime(updatedAt, "retention slot")
	if err != nil {
		return retention.Slot{}, err
	}
	released, err := parseNullTime(lastReleaseAt, "retention slot")
	if err != nil {
		return retention.Slot{}, err
	}
	slot.Status = retention.SlotStatus(status)
	slot.UpdatedAt = updated
	slot.LastReleaseAt = released
	return slot, nil
}
