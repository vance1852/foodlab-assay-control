package sqliterepo

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
)

type sequenceRepo struct {
	q queryer
}

// Next hands out the next value of a named per laboratory sequence. The upsert
// keeps the counter gap free even when two intake officers register a request at
// the same moment, which is what request and report numbers depend on.
func (r sequenceRepo) Next(ctx context.Context, laboratoryID int64, name string) (int64, error) {
	if laboratoryID <= 0 {
		return 0, apperr.New(apperr.CodeInvalidArgument, "sequence requires a laboratory scope")
	}
	if strings.TrimSpace(name) == "" {
		return 0, apperr.New(apperr.CodeInvalidArgument, "sequence name must not be empty")
	}
	now := clock.Format(time.Now())
	// The increment and the read must be one statement. Splitting them would let
	// two callers observe the same counter value and issue duplicate business
	// numbers, so RETURNING is used to publish the value the writer produced.
	var value int64
	err := r.q.QueryRowContext(ctx, `
		INSERT INTO business_sequences (laboratory_id, name, current_value, updated_at)
		VALUES (?, ?, 1, ?)
		ON CONFLICT (laboratory_id, name)
		DO UPDATE SET current_value = business_sequences.current_value + 1, updated_at = excluded.updated_at
		RETURNING current_value`,
		laboratoryID, name, now,
	).Scan(&value)
	if err != nil {
		return 0, mapError(err, "business sequence")
	}
	return value, nil
}

type idempotencyRepo struct {
	q queryer
}

const idempotencyColumns = `id, laboratory_id, method, path, key, fingerprint, status,
	response_body, created_at, completed_at`

// Reserve stores a request fingerprint. The second return value reports whether
// the caller owns the reservation; false means an equivalent request is already
// recorded and the stored response must be replayed.
//
// The uniqueness scope deliberately includes the HTTP method, the path and the
// laboratory. A key alone would let an intake officer's retry of one endpoint
// suppress a different operation that happens to reuse the same key.
func (r idempotencyRepo) Reserve(
	ctx context.Context,
	record repository.IdempotencyRecord,
) (repository.IdempotencyRecord, bool, error) {
	if record.LaboratoryID <= 0 {
		return repository.IdempotencyRecord{}, false,
			apperr.New(apperr.CodeInvalidArgument, "idempotency record requires a laboratory scope")
	}
	if strings.TrimSpace(record.Key) == "" {
		return repository.IdempotencyRecord{}, false,
			apperr.New(apperr.CodeInvalidArgument, "idempotency key must not be empty")
	}
	if record.Status == "" {
		record.Status = "in_progress"
	}
	// A caller that retries a request which never reached a response still owns the
	// reservation, so the unfinished attempt is handed back to it instead of
	// inserting a second row for the same key.
	if existing, err := r.Find(ctx, record.LaboratoryID, record.Method, record.Path, record.Key); err == nil {
		if existing.Status == "in_progress" && existing.Fingerprint == record.Fingerprint {
			return existing, true, nil
		}
		return existing, false, nil
	} else if !errors.Is(err, apperr.ErrNotFound) {
		return repository.IdempotencyRecord{}, false, err
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO idempotency_records (laboratory_id, method, path, key, fingerprint, status,
			response_body, created_at, completed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.LaboratoryID, record.Method, record.Path, record.Key, record.Fingerprint,
		record.Status, record.ResponseBody, timeText(record.CreatedAt), nullTimeText(record.CompletedAt),
	)
	if err != nil {
		if isUniqueViolation(err) {
			existing, findErr := r.Find(ctx, record.LaboratoryID, record.Method, record.Path, record.Key)
			if findErr != nil {
				return repository.IdempotencyRecord{}, false, findErr
			}
			return existing, false, nil
		}
		return repository.IdempotencyRecord{}, false, mapError(err, "idempotency record")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return repository.IdempotencyRecord{}, false, mapError(err, "idempotency record")
	}
	record.ID = id
	return record, true, nil
}

func (r idempotencyRepo) Complete(ctx context.Context, recordID int64, responseBody string, at time.Time) error {
	result, err := r.q.ExecContext(ctx, `
		UPDATE idempotency_records
		SET status = 'completed', response_body = ?, completed_at = ?
		WHERE id = ? AND status = 'in_progress'`,
		responseBody, timeText(at), recordID,
	)
	if err != nil {
		return mapError(err, "idempotency record")
	}
	count, err := affectedRows(result, "idempotency record")
	if err != nil {
		return err
	}
	if count == 0 {
		return apperr.Newf(apperr.CodeConflict, "idempotency record %d is no longer in progress", recordID)
	}
	return nil
}

func (r idempotencyRepo) Find(
	ctx context.Context,
	laboratoryID int64,
	method, path, key string,
) (repository.IdempotencyRecord, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT `+idempotencyColumns+` FROM idempotency_records
		 WHERE laboratory_id = ? AND method = ? AND path = ? AND key = ?`,
		laboratoryID, method, path, key)

	var (
		record      repository.IdempotencyRecord
		createdAt   string
		completedAt sql.NullString
	)
	err := row.Scan(&record.ID, &record.LaboratoryID, &record.Method, &record.Path, &record.Key,
		&record.Fingerprint, &record.Status, &record.ResponseBody, &createdAt, &completedAt)
	if err != nil {
		return repository.IdempotencyRecord{}, mapError(err, "idempotency record")
	}
	created, err := parseTime(createdAt, "idempotency record")
	if err != nil {
		return repository.IdempotencyRecord{}, err
	}
	completed, err := parseNullTime(completedAt, "idempotency record")
	if err != nil {
		return repository.IdempotencyRecord{}, err
	}
	record.CreatedAt = created
	record.CompletedAt = completed
	return record, nil
}

func isUniqueViolation(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}
