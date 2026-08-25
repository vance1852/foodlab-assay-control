// Package sqliterepo implements the repository contracts on top of SQLite. Every
// method takes a context, scopes rows by laboratory and returns application
// errors, so no driver specific type escapes this package.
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
	"github.com/vance1852/foodlab-assay-control/internal/storage/sqlitedb"
)

// queryer is satisfied by both *sql.DB and *sql.Tx, which lets one repository
// implementation serve autocommit reads and transactional writes.
type queryer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// accessors binds one queryer to the repository set.
type accessors struct {
	q queryer
}

func (a accessors) Identity() repository.IdentityRepository {
	return identityRepo{q: a.q}
}

func (a accessors) Requests() repository.RequestRepository {
	return requestRepo{q: a.q}
}

func (a accessors) Samples() repository.SampleRepository {
	return sampleRepo{q: a.q}
}

func (a accessors) Retention() repository.RetentionRepository {
	return retentionRepo{q: a.q}
}

func (a accessors) Analysis() repository.AnalysisRepository {
	return analysisRepo{q: a.q}
}

func (a accessors) Reports() repository.ReportRepository {
	return reportRepo{q: a.q}
}

func (a accessors) Audit() repository.AuditRepository {
	return auditRepo{q: a.q}
}

func (a accessors) Notifications() repository.NotificationRepository {
	return notifyRepo{q: a.q}
}

func (a accessors) Idempotency() repository.IdempotencyRepository {
	return idempotencyRepo{q: a.q}
}

func (a accessors) Sequences() repository.SequenceRepository {
	return sequenceRepo{q: a.q}
}

// Store is the SQLite backed repository.Store implementation.
type Store struct {
	accessors
	db *sqlitedb.DB
}

// New builds a store over an open database.
func New(db *sqlitedb.DB) *Store {
	return &Store{accessors: accessors{q: db.SQL()}, db: db}
}

// RunInTx executes fn against a transactional repository set. A business write
// must not be torn in half when the caller disappears, so the unit of work is
// detached from the request cancellation before the transaction begins.
func (s *Store) RunInTx(ctx context.Context, fn func(ctx context.Context, tx repository.Tx) error) error {
	unitCtx := unitOfWorkContext(ctx)
	return s.db.InTx(unitCtx, func(txCtx context.Context, tx *sql.Tx) error {
		return fn(txCtx, accessors{q: tx})
	})
}

// unitOfWorkContext keeps the request values that the audit trail depends on,
// such as the correlation identifier, while removing the caller cancellation from
// the transactional path.
func unitOfWorkContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithoutCancel(ctx)
}

// Ping verifies the database dependency.
func (s *Store) Ping(ctx context.Context) error {
	return s.db.Ping(ctx)
}

// Close releases the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// mapError converts a driver error into the shared application vocabulary. The
// original error stays in the chain so operators keep the SQLite detail in logs.
func mapError(err error, subject string) error {
	if err == nil {
		return nil
	}
	if converted := apperr.FromContextError(err); converted != nil {
		return converted
	}
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.Wrapf(apperr.CodeNotFound, err, "%s was not found", subject)
	}
	message := err.Error()
	switch {
	case strings.Contains(message, "UNIQUE constraint failed"):
		return apperr.Wrapf(apperr.CodeConflict, err, "%s already exists", subject)
	case strings.Contains(message, "FOREIGN KEY constraint failed"):
		return apperr.Wrapf(apperr.CodeFailedPrecondition, err, "%s references a missing row", subject)
	case strings.Contains(message, "CHECK constraint failed"):
		return apperr.Wrapf(apperr.CodeConflict, err, "%s violates a persisted invariant", subject)
	case strings.Contains(message, "database is locked"):
		return apperr.Wrapf(apperr.CodeUnavailable, err, "%s could not be written because the database is busy", subject)
	default:
		return apperr.Wrapf(apperr.CodeInternal, err, "%s could not be persisted", subject)
	}
}

// timeText renders a timestamp for storage.
func timeText(t time.Time) string {
	return clock.Format(t)
}

// nullTimeText renders an optional timestamp for storage.
func nullTimeText(t *time.Time) any {
	if t == nil {
		return nil
	}
	return clock.Format(*t)
}

// nullInt renders an optional identifier for storage.
func nullInt(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

// parseTime reads a stored timestamp.
func parseTime(value string, subject string) (time.Time, error) {
	parsed, err := clock.Parse(value)
	if err != nil {
		return time.Time{}, apperr.Wrapf(apperr.CodeInternal, err, "%s holds an unreadable timestamp", subject)
	}
	return parsed, nil
}

// parseNullTime reads an optional stored timestamp.
func parseNullTime(value sql.NullString, subject string) (*time.Time, error) {
	if !value.Valid || value.String == "" {
		return nil, nil
	}
	parsed, err := parseTime(value.String, subject)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

// parseNullInt reads an optional stored identifier.
func parseNullInt(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	out := value.Int64
	return &out
}

// affectedRows reports how many rows a conditional statement touched.
func affectedRows(result sql.Result, subject string) (int64, error) {
	count, err := result.RowsAffected()
	if err != nil {
		return 0, apperr.Wrapf(apperr.CodeInternal, err, "%s update result is unreadable", subject)
	}
	return count, nil
}
