// Package worker runs the background jobs of the platform. Jobs are leased from
// the database, so several processes can share the queue and a crashed worker
// releases its work automatically once the lease expires.
package worker

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/auditlog"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/domain/audit"
	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
	"github.com/vance1852/foodlab-assay-control/internal/logging"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
)

// Deliverer sends one notification to its destination.
type Deliverer interface {
	Deliver(ctx context.Context, job notify.Job) error
}

// PermanentError marks a delivery failure that must not be retried.
type PermanentError struct {
	Reason string
}

// Error implements the error interface.
func (e *PermanentError) Error() string {
	return "permanent delivery failure: " + e.Reason
}

// Permanent wraps a reason into a permanent delivery failure.
func Permanent(reason string) error {
	return &PermanentError{Reason: reason}
}

// NotifierConfig controls the notification worker.
type NotifierConfig struct {
	Owner       string
	Interval    time.Duration
	BatchSize   int
	LeaseTTL    time.Duration
	BackoffBase time.Duration
	BackoffCap  time.Duration
}

func (c NotifierConfig) withDefaults() NotifierConfig {
	out := c
	if out.Owner == "" {
		out.Owner = "notifier"
	}
	if out.Interval <= 0 {
		out.Interval = 2 * time.Second
	}
	if out.BatchSize <= 0 {
		out.BatchSize = 8
	}
	if out.LeaseTTL <= 0 {
		out.LeaseTTL = 30 * time.Second
	}
	if out.BackoffBase <= 0 {
		out.BackoffBase = time.Second
	}
	if out.BackoffCap <= 0 {
		out.BackoffCap = time.Minute
	}
	return out
}

// Notifier delivers queued notifications with bounded retries.
type Notifier struct {
	store     repository.Store
	deliverer Deliverer
	clock     clock.Clock
	logger    *logging.Logger
	cfg       NotifierConfig
}

// NewNotifier builds the notification worker.
func NewNotifier(
	store repository.Store,
	deliverer Deliverer,
	clk clock.Clock,
	logger *logging.Logger,
	cfg NotifierConfig,
) *Notifier {
	return &Notifier{
		store:     store,
		deliverer: deliverer,
		clock:     clk,
		logger:    logger,
		cfg:       cfg.withDefaults(),
	}
}

// Name identifies the worker in logs and in the worker group.
func (n *Notifier) Name() string {
	return "notifier"
}

// Run polls until the context is cancelled. Cancellation is treated as a normal
// shutdown, which keeps the process exit code clean during a graceful stop.
func (n *Notifier) Run(ctx context.Context) error {
	ticker := time.NewTicker(n.cfg.Interval)
	defer ticker.Stop()

	for {
		if _, err := n.RunOnce(ctx); err != nil {
			if isShutdown(err) {
				return nil
			}
			n.logger.Warn(ctx, "notification sweep failed", map[string]string{"error": err.Error()})
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// RunOnce leases one batch and processes it. It returns the number of jobs that
// reached a terminal or rescheduled state, which lets tests drive the worker
// deterministically instead of waiting for the ticker.
func (n *Notifier) RunOnce(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, apperr.FromContextError(err)
	}
	now := n.clock.Now()
	jobs, err := n.store.Notifications().LeaseDue(ctx, n.cfg.Owner, n.cfg.BatchSize, now, n.cfg.LeaseTTL)
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, job := range jobs {
		// A leased batch is finished as one piece: the jobs are already owned by
		// this worker, so they are settled instead of being left for the lease to
		// expire.
		if err := n.process(deliveryContext(ctx), job); err != nil {
			if isShutdown(err) {
				return processed, err
			}
			n.logger.Warn(ctx, "notification job could not be settled", map[string]string{
				"job":   strconv.FormatInt(job.ID, 10),
				"error": err.Error(),
			})
			continue
		}
		processed++
	}
	return processed, nil
}

func (n *Notifier) process(ctx context.Context, job notify.Job) error {
	deliverErr := n.deliverer.Deliver(ctx, job)
	now := n.clock.Now()
	if deliverErr == nil {
		if err := n.store.Notifications().MarkSucceeded(ctx, job.ID, now); err != nil {
			return err
		}
		n.logger.Info(ctx, "notification delivered", map[string]string{
			"job":  strconv.FormatInt(job.ID, 10),
			"kind": job.Kind,
		})
		return nil
	}
	if isShutdown(deliverErr) {
		return deliverErr
	}

	attemptsAfter := job.Attempts + 1
	var permanent *PermanentError
	fatal := errors.As(deliverErr, &permanent) || attemptsAfter >= job.MaxAttempts
	if fatal {
		if err := n.store.Notifications().MarkPermanentFailure(ctx, job.ID, deliverErr.Error(), now); err != nil {
			return err
		}
		return n.recordPermanentFailure(ctx, job, deliverErr, now)
	}
	backoff := notify.Backoff(attemptsAfter, n.cfg.BackoffBase, n.cfg.BackoffCap)
	return n.store.Notifications().Reschedule(ctx, job.ID, now.Add(backoff), deliverErr.Error(), now)
}

// recordPermanentFailure writes the audit trail entry for a dropped notification
// so the quality manager can see that a client was never informed.
func (n *Notifier) recordPermanentFailure(ctx context.Context, job notify.Job, cause error, now time.Time) error {
	return n.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		return auditlog.SystemEntry(ctx, tx.Audit(), job.LaboratoryID, now, auditlog.Entry{
			Action:     audit.ActionNotificationFailed,
			ObjectType: "notification_job",
			ObjectID:   strconv.FormatInt(job.ID, 10),
			Outcome:    audit.OutcomeFailed,
			Detail: map[string]string{
				"kind":     job.Kind,
				"attempts": strconv.Itoa(job.Attempts + 1),
				"error":    cause.Error(),
			},
		})
	})
}

// deliveryContext carries the request values of the sweep into one delivery while
// keeping the destination call independent of the sweep cancellation, so a lease
// that this worker already owns is always settled.
func deliveryContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithoutCancel(ctx)
}

// isShutdown reports whether the error is a context failure.
func isShutdown(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	code := apperr.CodeOf(err)
	return code == apperr.CodeCanceled || code == apperr.CodeDeadlineExceeded
}

// LogDeliverer is the default destination. The platform has no outbound gateway in
// this deployment, so notifications are written to the structured log where the
// duty officer picks them up.
type LogDeliverer struct {
	logger *logging.Logger
}

// NewLogDeliverer builds the default deliverer.
func NewLogDeliverer(logger *logging.Logger) *LogDeliverer {
	return &LogDeliverer{logger: logger}
}

// Deliver writes the notification payload to the log.
func (d *LogDeliverer) Deliver(ctx context.Context, job notify.Job) error {
	if err := ctx.Err(); err != nil {
		return apperr.FromContextError(err)
	}
	d.logger.Info(ctx, "notification dispatched", map[string]string{
		"kind":    job.Kind,
		"payload": job.Payload,
	})
	return nil
}
