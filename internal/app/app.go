// Package app wires configuration, storage, services, HTTP and workers into one
// runnable application and owns the graceful shutdown order.
package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/config"
	"github.com/vance1852/foodlab-assay-control/internal/httpapi"
	"github.com/vance1852/foodlab-assay-control/internal/idempotency"
	"github.com/vance1852/foodlab-assay-control/internal/logging"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
	"github.com/vance1852/foodlab-assay-control/internal/repository/sqliterepo"
	"github.com/vance1852/foodlab-assay-control/internal/service/analysissvc"
	"github.com/vance1852/foodlab-assay-control/internal/service/authsvc"
	"github.com/vance1852/foodlab-assay-control/internal/service/intakesvc"
	"github.com/vance1852/foodlab-assay-control/internal/service/reportsvc"
	"github.com/vance1852/foodlab-assay-control/internal/storage/sqlitedb"
	"github.com/vance1852/foodlab-assay-control/internal/worker"
)

// Application is the assembled runtime.
type Application struct {
	Config   config.Config
	Logger   *logging.Logger
	Store    repository.Store
	Handler  http.Handler
	Auth     *authsvc.Service
	Intake   *intakesvc.Service
	Analysis *analysissvc.Service
	Reports  *reportsvc.Service
	Workers  *worker.Group
	Notifier *worker.Notifier
	Sweeper  *worker.Sweeper

	db     *sqlitedb.DB
	server *http.Server
}

// Options allows tests to inject a deterministic clock and deliverer.
type Options struct {
	Clock     clock.Clock
	Deliverer worker.Deliverer
	Logger    *logging.Logger
}

// New builds the application: it opens the database, runs migrations, seeds
// reference data when enabled and assembles the services.
func New(ctx context.Context, cfg config.Config, opts Options) (*Application, error) {
	logger := opts.Logger
	if logger == nil {
		logger = logging.New(os.Stdout, logging.ParseLevel(cfg.LogLevel))
	}
	clk := opts.Clock
	if clk == nil {
		clk = clock.System()
	}

	db, err := sqlitedb.Open(ctx, sqlitedb.Options{
		Path:        cfg.DatabasePath,
		BusyTimeout: 5 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	state, err := sqlitedb.Migrate(ctx, db)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	logger.Info(ctx, "database ready", map[string]string{
		"path":           db.Path(),
		"schema_version": itoa(state.CurrentVersion),
		"applied_now":    itoa(len(state.AppliedNow)),
	})

	store := sqliterepo.New(db)
	auth := authsvc.New(store, clk, cfg.SessionTTL)
	intake := intakesvc.New(store, clk)
	analysis := analysissvc.New(store, clk, cfg.WorkerMaxRetries)
	reports := reportsvc.New(store, clk, cfg.WorkerMaxRetries)
	guard := idempotency.New(store.Idempotency())

	if cfg.BootstrapEnabled {
		if err := BootstrapWithPassword(ctx, store, auth, clk, logger, cfg.BootstrapPassword); err != nil {
			_ = db.Close()
			return nil, err
		}
	}

	deliverer := opts.Deliverer
	if deliverer == nil {
		deliverer = worker.NewLogDeliverer(logger)
	}
	notifier := worker.NewNotifier(store, deliverer, clk, logger, worker.NotifierConfig{
		Owner:     "notifier-" + cfg.Environment,
		Interval:  cfg.WorkerInterval,
		BatchSize: cfg.WorkerBatchSize,
		LeaseTTL:  cfg.WorkerLeaseTTL,
	})
	sweeper := worker.NewSweeper(store, clk, logger, worker.SweeperConfig{
		Interval:    cfg.WorkerInterval * 2,
		MaxAttempts: cfg.WorkerMaxRetries,
	})

	handler := httpapi.New(httpapi.Dependencies{
		Store:         store,
		Auth:          auth,
		Intake:        intake,
		Analysis:      analysis,
		Reports:       reports,
		Idempotency:   guard,
		Logger:        logger,
		Clock:         clk,
		SchemaVersion: state.CurrentVersion,
	})

	return &Application{
		Config:   cfg,
		Logger:   logger,
		Store:    store,
		Handler:  handler,
		Auth:     auth,
		Intake:   intake,
		Analysis: analysis,
		Reports:  reports,
		Workers:  worker.NewGroup(logger, notifier, sweeper),
		Notifier: notifier,
		Sweeper:  sweeper,
		db:       db,
	}, nil
}

// Run serves HTTP until the context is cancelled, then shuts down gracefully.
func (a *Application) Run(ctx context.Context) error {
	if err := a.Workers.Start(ctx); err != nil {
		return err
	}
	listener, err := net.Listen("tcp", a.Config.HTTPAddr)
	if err != nil {
		return apperr.Wrap(apperr.CodeUnavailable, "unable to bind the HTTP address", err)
	}
	a.server = &http.Server{
		Handler:           a.Handler,
		ReadHeaderTimeout: a.Config.ReadTimeout,
		ReadTimeout:       a.Config.ReadTimeout,
		WriteTimeout:      a.Config.WriteTimeout,
	}
	errs := make(chan error, 1)
	go func() {
		a.Logger.Info(ctx, "http server listening", map[string]string{"addr": listener.Addr().String()})
		if err := a.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errs <- apperr.Wrap(apperr.CodeInternal, "http server stopped unexpectedly", err)
			return
		}
		errs <- nil
	}()

	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
		return a.Shutdown()
	}
}

// Shutdown stops the HTTP server, the workers and the database in that order.
func (a *Application) Shutdown() error {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), a.Config.ShutdownTimeout)
	defer cancel()

	var firstErr error
	if a.server != nil {
		if err := a.server.Shutdown(shutdownCtx); err != nil {
			firstErr = apperr.Wrap(apperr.CodeInternal, "http server did not shut down cleanly", err)
		}
	}
	if err := a.Workers.Stop(a.Config.ShutdownTimeout); err != nil && firstErr == nil {
		firstErr = err
	}
	if err := a.db.Close(); err != nil && firstErr == nil {
		firstErr = err
	}
	a.Logger.Info(context.Background(), "shutdown complete", nil)
	return firstErr
}

// Close releases resources without serving traffic, which is what tests use.
func (a *Application) Close() error {
	if err := a.Workers.Stop(5 * time.Second); err != nil {
		return err
	}
	return a.db.Close()
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append(digits, byte('0'+value%10))
		value /= 10
	}
	for left, right := 0, len(digits)-1; left < right; left, right = left+1, right-1 {
		digits[left], digits[right] = digits[right], digits[left]
	}
	return string(digits)
}
