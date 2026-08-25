// Package sqlitedb owns the SQLite connection lifecycle: DSN construction,
// pragmas, transaction helpers and the migration runner. The driver is the pure
// Go modernc build, so the binary cross compiles without a C toolchain.
package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"

	_ "modernc.org/sqlite"
)

// driverName is the registered modernc SQLite driver.
const driverName = "sqlite"

// Options controls how the database file is opened.
type Options struct {
	Path            string
	BusyTimeout     time.Duration
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
}

// DB wraps the connection pool with the helpers used by the repositories.
type DB struct {
	sql  *sql.DB
	path string
}

// Open prepares the database file, applies the pragmas required for durable
// concurrent writes and verifies the connection.
func Open(ctx context.Context, opts Options) (*DB, error) {
	if strings.TrimSpace(opts.Path) == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "database path must not be empty")
	}
	if opts.BusyTimeout <= 0 {
		opts.BusyTimeout = 5 * time.Second
	}
	if opts.MaxOpenConns <= 0 {
		opts.MaxOpenConns = 4
	}
	if opts.MaxIdleConns <= 0 {
		opts.MaxIdleConns = opts.MaxOpenConns
	}
	if directory := filepath.Dir(opts.Path); directory != "" && directory != "." {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInternal, "unable to create the database directory", err)
		}
	}

	handle, err := sql.Open(driverName, dsn(opts))
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "unable to open the database", err)
	}
	handle.SetMaxOpenConns(opts.MaxOpenConns)
	handle.SetMaxIdleConns(opts.MaxIdleConns)
	if opts.ConnMaxLifetime > 0 {
		handle.SetConnMaxLifetime(opts.ConnMaxLifetime)
	}
	if err := handle.PingContext(ctx); err != nil {
		_ = handle.Close()
		return nil, apperr.Wrap(apperr.CodeUnavailable, "database is not reachable", err)
	}
	return &DB{sql: handle, path: opts.Path}, nil
}

// dsn builds the connection string. WAL keeps readers unblocked while a writer
// holds the database, and the busy timeout absorbs short write contention instead
// of surfacing SQLITE_BUSY to business callers.
func dsn(opts Options) string {
	values := url.Values{}
	values.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", opts.BusyTimeout.Milliseconds()))
	values.Add("_pragma", "journal_mode(WAL)")
	values.Add("_pragma", "synchronous(NORMAL)")
	values.Add("_pragma", "foreign_keys(1)")
	values.Add("_txlock", "immediate")
	return "file:" + filepath.ToSlash(opts.Path) + "?" + values.Encode()
}

// SQL exposes the pool for the repository implementations.
func (d *DB) SQL() *sql.DB {
	return d.sql
}

// Path returns the database file path.
func (d *DB) Path() string {
	return d.path
}

// Ping verifies the dependency for the readiness probe.
func (d *DB) Ping(ctx context.Context) error {
	if err := d.sql.PingContext(ctx); err != nil {
		if converted := apperr.FromContextError(err); converted != nil {
			return converted
		}
		return apperr.Wrap(apperr.CodeUnavailable, "database is not reachable", err)
	}
	return nil
}

// Close releases the pool.
func (d *DB) Close() error {
	if d.sql == nil {
		return nil
	}
	if err := d.sql.Close(); err != nil {
		return apperr.Wrap(apperr.CodeInternal, "unable to close the database", err)
	}
	return nil
}

// InTx runs fn inside a single transaction. A returned error rolls the whole
// unit of work back, and a context failure is reported with its own code so a
// cancelled caller is never logged as an internal fault.
func (d *DB) InTx(ctx context.Context, fn func(ctx context.Context, tx *sql.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return apperr.FromContextError(err)
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		if converted := apperr.FromContextError(err); converted != nil {
			return converted
		}
		return apperr.Wrap(apperr.CodeUnavailable, "unable to begin a transaction", err)
	}
	if err := fn(ctx, tx); err != nil {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			return apperr.Wrapf(apperr.CodeInternal, err, "rollback failed after %v", rollbackErr)
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		if converted := apperr.FromContextError(err); converted != nil {
			return converted
		}
		return apperr.Wrap(apperr.CodeUnavailable, "unable to commit the transaction", err)
	}
	return nil
}
