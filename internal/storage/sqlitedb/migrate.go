package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/migrations"
)

// MigrationState reports what the runner found and applied.
type MigrationState struct {
	CurrentVersion int
	AppliedNow     []int
	AlreadyApplied []int
}

// Migrate brings an empty or existing database up to the embedded schema
// version. It is safe to call on every start: applied versions are recorded in
// schema_migrations and replayed steps are skipped.
//
// Two historical conflicts are reported instead of being repaired silently:
// a recorded version whose name differs from the embedded migration, and a
// database that is newer than the binary. Both mean the operator is pointing the
// process at the wrong database, and continuing would corrupt data.
func Migrate(ctx context.Context, db *DB) (MigrationState, error) {
	steps, err := migrations.All()
	if err != nil {
		return MigrationState{}, apperr.Wrap(apperr.CodeInternal, "embedded migrations are not usable", err)
	}
	if len(steps) == 0 {
		return MigrationState{}, apperr.New(apperr.CodeInternal, "no embedded migrations were found")
	}

	if _, err := db.sql.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    INTEGER PRIMARY KEY,
			name       TEXT NOT NULL,
			applied_at TEXT NOT NULL
		)`); err != nil {
		return MigrationState{}, apperr.Wrap(apperr.CodeInternal, "unable to create the migration ledger", err)
	}

	applied, err := loadApplied(ctx, db.sql)
	if err != nil {
		return MigrationState{}, err
	}

	known := make(map[int]bool, len(steps))
	state := MigrationState{}
	for _, step := range steps {
		known[step.Version] = true
		if name, ok := applied[step.Version]; ok {
			if name != step.Name {
				return MigrationState{}, apperr.Newf(apperr.CodeConflict,
					"migration %d is recorded as %q but the binary ships %q", step.Version, name, step.Name)
			}
			state.AlreadyApplied = append(state.AlreadyApplied, step.Version)
			continue
		}
		if err := applyStep(ctx, db, step); err != nil {
			return MigrationState{}, err
		}
		state.AppliedNow = append(state.AppliedNow, step.Version)
	}

	for version, name := range applied {
		if !known[version] {
			return MigrationState{}, apperr.Newf(apperr.CodeConflict,
				"database contains migration %d (%q) which this binary does not know", version, name)
		}
	}

	state.CurrentVersion = steps[len(steps)-1].Version
	return state, nil
}

func loadApplied(ctx context.Context, handle *sql.DB) (map[int]string, error) {
	rows, err := handle.QueryContext(ctx, `SELECT version, name FROM schema_migrations`)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "unable to read the migration ledger", err)
	}
	defer rows.Close()

	applied := map[int]string{}
	for rows.Next() {
		var (
			version int
			name    string
		)
		if err := rows.Scan(&version, &name); err != nil {
			return nil, apperr.Wrap(apperr.CodeInternal, "unable to scan the migration ledger", err)
		}
		applied[version] = name
	}
	if err := rows.Err(); err != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "unable to iterate the migration ledger", err)
	}
	return applied, nil
}

// applyStep runs one migration and its ledger row in the same transaction, so a
// partially executed migration can never be recorded as complete.
func applyStep(ctx context.Context, db *DB, step migrations.Migration) error {
	return db.InTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, step.SQL); err != nil {
			return apperr.Wrapf(apperr.CodeInternal, err, "migration %d (%s) failed", step.Version, step.Name)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			step.Version, step.Name, clock.Format(time.Now()),
		); err != nil {
			if errors.Is(err, context.Canceled) {
				return apperr.FromContextError(err)
			}
			return apperr.Wrapf(apperr.CodeInternal, err, "unable to record migration %d", step.Version)
		}
		return nil
	})
}

// CurrentVersion reads the highest applied migration version.
func CurrentVersion(ctx context.Context, db *DB) (int, error) {
	var version sql.NullInt64
	err := db.sql.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&version)
	if err != nil {
		return 0, apperr.Wrap(apperr.CodeInternal, "unable to read the schema version", err)
	}
	if !version.Valid {
		return 0, nil
	}
	return int(version.Int64), nil
}
