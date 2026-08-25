package worker

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
	"github.com/vance1852/foodlab-assay-control/internal/logging"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
)

// SweeperConfig controls the turnaround sweeper.
type SweeperConfig struct {
	Interval    time.Duration
	PageSize    int
	MaxAttempts int
}

func (c SweeperConfig) withDefaults() SweeperConfig {
	out := c
	if out.Interval <= 0 {
		out.Interval = 5 * time.Second
	}
	if out.PageSize <= 0 {
		out.PageSize = repository.DefaultPageSize
	}
	if out.MaxAttempts < 1 {
		out.MaxAttempts = 3
	}
	return out
}

// Sweeper raises one overdue notification per request whose contractual
// turnaround elapsed without a report.
type Sweeper struct {
	store  repository.Store
	clock  clock.Clock
	logger *logging.Logger
	cfg    SweeperConfig
}

// NewSweeper builds the turnaround sweeper.
func NewSweeper(store repository.Store, clk clock.Clock, logger *logging.Logger, cfg SweeperConfig) *Sweeper {
	return &Sweeper{store: store, clock: clk, logger: logger, cfg: cfg.withDefaults()}
}

// Name identifies the worker.
func (s *Sweeper) Name() string {
	return "turnaround-sweeper"
}

// Run polls until the context is cancelled.
func (s *Sweeper) Run(ctx context.Context) error {
	ticker := time.NewTicker(s.cfg.Interval)
	defer ticker.Stop()

	for {
		if _, err := s.RunOnce(ctx); err != nil {
			if isShutdown(err) {
				return nil
			}
			s.logger.Warn(ctx, "turnaround sweep failed", map[string]string{"error": err.Error()})
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// RunOnce scans every laboratory once and returns the number of notifications it
// queued. Already notified requests are skipped, so a repeated sweep does not
// spam the duty officer.
func (s *Sweeper) RunOnce(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, apperr.FromContextError(err)
	}
	laboratories, err := s.store.Identity().ListLaboratories(ctx)
	if err != nil {
		return 0, err
	}
	now := s.clock.Now()
	queued := 0
	for _, laboratory := range laboratories {
		if err := ctx.Err(); err != nil {
			return queued, apperr.FromContextError(err)
		}
		count, err := s.sweepLaboratory(ctx, laboratory.ID, now)
		if err != nil {
			if isShutdown(err) {
				return queued, err
			}
			s.logger.Warn(ctx, "laboratory sweep failed", map[string]string{
				"laboratory": laboratory.Code,
				"error":      err.Error(),
			})
			continue
		}
		queued += count
	}
	return queued, nil
}

func (s *Sweeper) sweepLaboratory(ctx context.Context, laboratoryID int64, now time.Time) (int, error) {
	overdueAt := now
	page, err := s.store.Requests().ListRequests(ctx, repository.RequestQuery{
		Filter: repository.RequestFilter{LaboratoryID: laboratoryID, OverdueAt: &overdueAt},
		Sort:   repository.Sort{Field: "due_at", Direction: repository.SortAscending},
		Page:   repository.Page{Number: 1, Size: s.cfg.PageSize},
	})
	if err != nil {
		return 0, err
	}
	if len(page.Items) == 0 {
		return 0, nil
	}
	existing, err := s.store.Notifications().ListByKind(ctx, laboratoryID, notify.KindRequestOverdue)
	if err != nil {
		return 0, err
	}
	notified := make(map[string]bool, len(existing))
	for _, job := range existing {
		if !job.InQueue() {
			// The queue no longer owns a settled notification, so it does not take
			// part in the duplicate check of this sweep.
			continue
		}
		var payload map[string]string
		if err := json.Unmarshal([]byte(job.Payload), &payload); err != nil {
			continue
		}
		if code := strings.TrimSpace(payload["request"]); code != "" {
			notified[code] = true
		}
	}

	queued := 0
	for _, request := range page.Items {
		if notified[request.Code] {
			continue
		}
		payload, err := json.Marshal(map[string]string{
			"request": request.Code,
			"due_at":  clock.Format(request.DueAt),
			"status":  string(request.Status),
		})
		if err != nil {
			return queued, apperr.Wrap(apperr.CodeInternal, "overdue payload is not serialisable", err)
		}
		if _, err := s.store.Notifications().Enqueue(ctx, notify.Job{
			LaboratoryID: laboratoryID,
			Kind:         notify.KindRequestOverdue,
			Payload:      string(payload),
			Status:       notify.JobPending,
			MaxAttempts:  s.cfg.MaxAttempts,
			NextRunAt:    now,
			CreatedAt:    now,
			UpdatedAt:    now,
		}); err != nil {
			return queued, err
		}
		notified[request.Code] = true
		queued++
	}
	return queued, nil
}
