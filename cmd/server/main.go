// Command server runs the food assay control platform.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/vance1852/foodlab-assay-control/internal/app"
	"github.com/vance1852/foodlab-assay-control/internal/config"
	"github.com/vance1852/foodlab-assay-control/internal/logging"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "startup failed: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := logging.New(os.Stdout, logging.ParseLevel(cfg.LogLevel))

	// SIGINT and SIGTERM cancel the root context, which drains HTTP, stops the
	// workers and closes the database in that order.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	application, err := app.New(ctx, cfg, app.Options{Logger: logger})
	if err != nil {
		return err
	}
	logger.Info(ctx, "starting food assay control platform", map[string]string{
		"environment": cfg.Environment,
		"addr":        cfg.HTTPAddr,
		"database":    cfg.DatabasePath,
	})
	return application.Run(ctx)
}
