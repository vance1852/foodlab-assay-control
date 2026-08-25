package apptest

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
	"github.com/vance1852/foodlab-assay-control/internal/logging"
	"github.com/vance1852/foodlab-assay-control/internal/worker"
)

// shutdownDeliverer cancels the sweep while the first notification is on the wire
// and records every destination call it receives.
type shutdownDeliverer struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	payloads []string
	seenDone []bool
}

func (d *shutdownDeliverer) Deliver(ctx context.Context, job notify.Job) error {
	d.mu.Lock()
	d.payloads = append(d.payloads, job.Payload)
	d.seenDone = append(d.seenDone, ctx.Done() == nil)
	cancel := d.cancel
	d.mu.Unlock()
	if len(d.payloads) == 1 && cancel != nil {
		cancel()
	}
	return nil
}

func (d *shutdownDeliverer) calls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.payloads)
}

func (d *shutdownDeliverer) detachedCalls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	detached := 0
	for _, done := range d.seenDone {
		if done {
			detached++
		}
	}
	return detached
}

// TestNotificationSweepStopsOnShutdown checks that a shutdown which arrives while
// the worker is delivering stops the remaining notifications of the batch and
// leaves them queued for the next start.
func TestNotificationSweepStopsOnShutdown(t *testing.T) {
	h := newHarness(t)
	laboratoryID := h.laboratoryID()
	now := h.clock.Now()

	for _, code := range []string{"SHFA01-RQ-SHUT-1", "SHFA01-RQ-SHUT-2", "SHFA01-RQ-SHUT-3"} {
		if _, err := h.store().Notifications().Enqueue(context.Background(), notify.Job{
			LaboratoryID: laboratoryID,
			Kind:         notify.KindRequestOverdue,
			Payload:      `{"request":"` + code + `"}`,
			Status:       notify.JobPending,
			MaxAttempts:  3,
			NextRunAt:    now,
			CreatedAt:    now,
			UpdatedAt:    now,
		}); err != nil {
			t.Fatalf("enqueue overdue reminder %s: %v", code, err)
		}
	}

	deliverer := &shutdownDeliverer{}
	notifier := worker.NewNotifier(h.store(), deliverer, h.clock, logging.New(io.Discard, logging.LevelError),
		worker.NotifierConfig{Owner: "shutdown-probe", BatchSize: 3, LeaseTTL: 5 * time.Second})

	ctx, cancel := context.WithCancel(context.Background())
	deliverer.mu.Lock()
	deliverer.cancel = cancel
	deliverer.mu.Unlock()
	defer cancel()

	processed, err := notifier.RunOnce(ctx)
	if err == nil {
		t.Fatalf("a sweep that is cancelled during delivery must report the shutdown, processed %d", processed)
	}
	if code := apperr.CodeOf(err); code != apperr.CodeCanceled {
		t.Fatalf("expected a cancellation code from the interrupted sweep, got %q (%v)", code, err)
	}
	if deliverer.calls() != 1 {
		t.Fatalf("the shutdown must stop the batch after the first delivery, got %d destination calls", deliverer.calls())
	}
	if deliverer.detachedCalls() != 0 {
		t.Fatalf("%d deliveries ran without a cancellable context", deliverer.detachedCalls())
	}

	pending, err := h.store().Notifications().CountByStatus(context.Background(), laboratoryID, notify.JobPending)
	if err != nil {
		t.Fatalf("count pending reminders: %v", err)
	}
	leased, err := h.store().Notifications().CountByStatus(context.Background(), laboratoryID, notify.JobLeased)
	if err != nil {
		t.Fatalf("count leased reminders: %v", err)
	}
	if pending+leased != 2 {
		t.Fatalf("expected the two remaining reminders to stay queued, got %d pending and %d leased", pending, leased)
	}
	succeeded, err := h.store().Notifications().CountByStatus(context.Background(), laboratoryID, notify.JobSucceeded)
	if err != nil {
		t.Fatalf("count delivered reminders: %v", err)
	}
	if succeeded != 1 {
		t.Fatalf("only the reminder that was already on the wire may be settled, got %d", succeeded)
	}
}
