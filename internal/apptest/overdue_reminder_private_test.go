package apptest

import (
	"context"
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
)

// TestOverdueReminderIsNotQueuedAgainAfterDelivery checks that the turnaround
// reminder of one request is raised a single time: once the reminder was delivered,
// a later sweep must not queue the same request again.
func TestOverdueReminderIsNotQueuedAgainAfterDelivery(t *testing.T) {
	h := newHarness(t)
	officer := h.login("intake.officer")

	created := h.createRequest(officer, "CL-OVERDUE-01", "dairy", "urgent")
	h.registerSample(officer, created.ID, "CHL-01", 300)
	h.acceptRequest(officer, created.ID)

	if queued := h.runSweeper(); queued != 0 {
		t.Fatalf("a request inside its turnaround must not be reported, got %d", queued)
	}

	h.clock.Advance(26 * time.Hour)
	if queued := h.runSweeper(); queued != 1 {
		t.Fatalf("the overdue request must raise exactly one reminder, got %d", queued)
	}
	if processed := h.runNotifier(); processed != 1 {
		t.Fatalf("expected the reminder to be delivered once, got %d", processed)
	}
	if h.deliverer.count() != 1 {
		t.Fatalf("expected a single delivered reminder, got %d", h.deliverer.count())
	}

	h.clock.Advance(3 * time.Hour)
	if queued := h.runSweeper(); queued != 0 {
		t.Fatalf("a delivered reminder must not be queued again, got %d newly queued", queued)
	}

	jobs, err := h.store().Notifications().ListByKind(context.Background(), h.laboratoryID(), notify.KindRequestOverdue)
	if err != nil {
		t.Fatalf("read overdue notifications: %v", err)
	}
	if len(jobs) > 1 {
		t.Fatalf("request %s accumulated %d overdue reminders", created.Code, len(jobs))
	}

	if processed := h.runNotifier(); processed != 0 {
		t.Fatalf("no further reminder may be delivered, got %d processed", processed)
	}
	if h.deliverer.count() != 1 {
		t.Fatalf("the duty officer received %d reminders for one overdue request", h.deliverer.count())
	}
}
