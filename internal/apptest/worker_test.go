package apptest

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/audit"
	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
)

// reportedRequest walks the whole chain so a report notification exists.
func reportedRequest(t *testing.T, h *harness, clientCode string) requestFixture {
	t.Helper()
	intake, analyst, reviewer := h.tokens()
	prepared := prepare(t, h, intake, clientCode, "dairy", "CHL-01")
	scheduled := h.schedule(analyst, prepared.Request.ID, prepared.SampleID, "GB5009-268-DAIRY-PB", "ICP-01")
	h.record(analyst, scheduled.Assignment.ID, 0.01, "mg/kg", true)
	h.review(reviewer, scheduled.Assignment.ID, true, "within tolerance")

	var issued struct {
		Request requestFixture `json:"request"`
	}
	if status := h.request(http.MethodPost, requestPath(prepared.Request.ID, "report"), reviewer, map[string]any{}, nil, &issued); status != http.StatusCreated {
		t.Fatalf("issue report: unexpected status %d", status)
	}
	return issued.Request
}

func TestNotifierDeliversQueuedReport(t *testing.T) {
	h := newHarness(t)
	reportedRequest(t, h, "CL-6001")

	pending, err := h.store().Notifications().CountByStatus(context.Background(), h.laboratoryID(), notify.JobPending)
	if err != nil {
		t.Fatalf("count pending jobs: %v", err)
	}
	if pending != 1 {
		t.Fatalf("expected one queued notification, got %d", pending)
	}

	if processed := h.runNotifier(); processed != 1 {
		t.Fatalf("expected one processed job, got %d", processed)
	}
	if h.deliverer.count() != 1 {
		t.Fatalf("expected one delivered notification, got %d", h.deliverer.count())
	}
	if kinds := h.deliverer.kinds(); kinds[0] != notify.KindReportIssued {
		t.Fatalf("expected a report notification, got %q", kinds[0])
	}

	succeeded, err := h.store().Notifications().CountByStatus(context.Background(), h.laboratoryID(), notify.JobSucceeded)
	if err != nil {
		t.Fatalf("count succeeded jobs: %v", err)
	}
	if succeeded != 1 {
		t.Fatalf("expected the job to be marked as succeeded, got %d", succeeded)
	}

	if processed := h.runNotifier(); processed != 0 {
		t.Fatalf("a settled job must not be leased again, got %d", processed)
	}
}

func TestNotifierRetriesWithBackoff(t *testing.T) {
	h := newHarness(t)
	reportedRequest(t, h, "CL-6002")
	h.deliverer.failNext(errors.New("smtp relay refused the connection"))

	if processed := h.runNotifier(); processed != 1 {
		t.Fatalf("expected the failed attempt to be settled once, got %d", processed)
	}

	jobs, err := h.store().Notifications().ListByKind(context.Background(), h.laboratoryID(), notify.KindReportIssued)
	if err != nil {
		t.Fatalf("read jobs: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("expected one job, got %d", len(jobs))
	}
	job := jobs[0]
	if job.Status != notify.JobPending {
		t.Fatalf("a retryable failure must return the job to the queue, got %q", job.Status)
	}
	if job.Attempts != 1 {
		t.Fatalf("expected one recorded attempt, got %d", job.Attempts)
	}
	if !job.NextRunAt.After(h.clock.Now()) {
		t.Fatalf("expected the retry to be scheduled in the future, got %s", job.NextRunAt)
	}
	if job.LastError == "" {
		t.Fatal("expected the failure cause to be recorded")
	}

	// Before the backoff elapses the job must not be picked up again.
	if processed := h.runNotifier(); processed != 0 {
		t.Fatalf("expected the backoff to hold the job back, got %d processed", processed)
	}

	h.clock.Advance(2 * time.Second)
	if processed := h.runNotifier(); processed != 1 {
		t.Fatalf("expected the retry to run after the backoff, got %d", processed)
	}
	if h.deliverer.count() != 1 {
		t.Fatalf("expected exactly one successful delivery, got %d", h.deliverer.count())
	}
	settled, err := h.store().Notifications().JobByID(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("read job: %v", err)
	}
	if settled.Status != notify.JobSucceeded {
		t.Fatalf("expected the retry to succeed, got %q", settled.Status)
	}
	if settled.Attempts != 2 {
		t.Fatalf("expected two recorded attempts, got %d", settled.Attempts)
	}
}

func TestNotifierGivesUpAfterRetryBudget(t *testing.T) {
	h := newHarness(t)
	reportedRequest(t, h, "CL-6003")
	h.deliverer.failNext(
		errors.New("relay timeout 1"),
		errors.New("relay timeout 2"),
		errors.New("relay timeout 3"),
	)

	for attempt := 0; attempt < 3; attempt++ {
		if processed := h.runNotifier(); processed != 1 {
			t.Fatalf("attempt %d: expected one settled job, got %d", attempt+1, processed)
		}
		h.clock.Advance(10 * time.Second)
	}

	jobs, err := h.store().Notifications().ListByKind(context.Background(), h.laboratoryID(), notify.KindReportIssued)
	if err != nil {
		t.Fatalf("read jobs: %v", err)
	}
	if jobs[0].Status != notify.JobFailedPermanent {
		t.Fatalf("expected the job to fail permanently, got %q", jobs[0].Status)
	}
	if jobs[0].Attempts != 3 {
		t.Fatalf("expected three attempts, got %d", jobs[0].Attempts)
	}
	if h.deliverer.count() != 0 {
		t.Fatalf("no delivery may be reported as successful, got %d", h.deliverer.count())
	}

	failures, err := h.store().Audit().CountByAction(context.Background(), h.laboratoryID(), audit.ActionNotificationFailed)
	if err != nil {
		t.Fatalf("count audit events: %v", err)
	}
	if failures != 1 {
		t.Fatalf("a dropped notification must leave an audit entry, got %d", failures)
	}

	if processed := h.runNotifier(); processed != 0 {
		t.Fatalf("a permanently failed job must not be retried, got %d", processed)
	}
}

func TestNotifierStopsRetryingPermanentFailure(t *testing.T) {
	h := newHarness(t)
	reportedRequest(t, h, "CL-6004")
	h.deliverer.failNext(permanentFailure("client contact address is not deliverable"))

	if processed := h.runNotifier(); processed != 1 {
		t.Fatalf("expected the job to be settled once, got %d", processed)
	}
	jobs, err := h.store().Notifications().ListByKind(context.Background(), h.laboratoryID(), notify.KindReportIssued)
	if err != nil {
		t.Fatalf("read jobs: %v", err)
	}
	if jobs[0].Status != notify.JobFailedPermanent {
		t.Fatalf("a permanent failure must not be retried, got %q", jobs[0].Status)
	}
	if jobs[0].Attempts != 1 {
		t.Fatalf("expected a single attempt, got %d", jobs[0].Attempts)
	}
}

func TestExpiredLeaseIsReclaimed(t *testing.T) {
	h := newHarness(t)
	reportedRequest(t, h, "CL-6005")

	// Another worker leases the job and then disappears.
	leased, err := h.store().Notifications().LeaseDue(context.Background(), "crashed-worker", 5, h.clock.Now(), time.Second)
	if err != nil {
		t.Fatalf("lease job: %v", err)
	}
	if len(leased) != 1 {
		t.Fatalf("expected one leased job, got %d", len(leased))
	}
	if processed := h.runNotifier(); processed != 0 {
		t.Fatalf("a live lease must not be stolen, got %d processed", processed)
	}

	h.clock.Advance(2 * time.Second)
	if processed := h.runNotifier(); processed != 1 {
		t.Fatalf("an expired lease must be reclaimed, got %d processed", processed)
	}
	if h.deliverer.count() != 1 {
		t.Fatalf("expected the reclaimed job to be delivered, got %d", h.deliverer.count())
	}
}

func TestNotifierHonoursCancellation(t *testing.T) {
	h := newHarness(t)
	reportedRequest(t, h, "CL-6006")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.app.Notifier.RunOnce(ctx); err == nil {
		t.Fatal("a cancelled sweep must report the cancellation")
	} else if apperr.CodeOf(err) != apperr.CodeCanceled {
		t.Fatalf("expected a cancellation code, got %v", err)
	}
	if h.deliverer.count() != 0 {
		t.Fatalf("a cancelled sweep must not deliver anything, got %d", h.deliverer.count())
	}

	pending, err := h.store().Notifications().CountByStatus(context.Background(), h.laboratoryID(), notify.JobPending)
	if err != nil {
		t.Fatalf("count pending jobs: %v", err)
	}
	if pending != 1 {
		t.Fatalf("a cancelled sweep must leave the job queued, got %d pending", pending)
	}
}

func TestTurnaroundSweeperRaisesOverdueNotificationOnce(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	created := h.createRequest(intake, "CL-6007", "dairy", "urgent")
	h.registerSample(intake, created.ID, "CHL-01", 200)
	h.acceptRequest(intake, created.ID)

	if queued := h.runSweeper(); queued != 0 {
		t.Fatalf("a request inside its turnaround must not be reported, got %d", queued)
	}

	h.clock.Advance(25 * time.Hour)
	if queued := h.runSweeper(); queued != 1 {
		t.Fatalf("an overdue request must be reported once, got %d", queued)
	}
	if queued := h.runSweeper(); queued != 0 {
		t.Fatalf("a repeated sweep must not queue a duplicate, got %d", queued)
	}

	jobs, err := h.store().Notifications().ListByKind(context.Background(), h.laboratoryID(), notify.KindRequestOverdue)
	if err != nil {
		t.Fatalf("read jobs: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("expected exactly one overdue notification, got %d", len(jobs))
	}

	if processed := h.runNotifier(); processed != 1 {
		t.Fatalf("expected the overdue notification to be delivered, got %d", processed)
	}
	if kinds := h.deliverer.kinds(); len(kinds) != 1 || kinds[0] != notify.KindRequestOverdue {
		t.Fatalf("unexpected delivered kinds %v", kinds)
	}
}

func TestReportedRequestIsNotReportedAsOverdue(t *testing.T) {
	h := newHarness(t)
	reportedRequest(t, h, "CL-6008")

	h.clock.Advance(30 * 24 * time.Hour)
	if queued := h.runSweeper(); queued != 0 {
		t.Fatalf("a reported request must never be flagged as overdue, got %d", queued)
	}
}

func TestWorkerGroupStopsCleanly(t *testing.T) {
	h := newHarness(t)
	reportedRequest(t, h, "CL-6009")

	if err := h.app.Workers.Start(context.Background()); err != nil {
		t.Fatalf("start workers: %v", err)
	}
	if err := h.app.Workers.Start(context.Background()); err == nil {
		t.Fatal("starting the worker group twice must be rejected")
	}

	deadline := time.Now().Add(3 * time.Second)
	for h.deliverer.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if h.deliverer.count() == 0 {
		t.Fatal("the running worker group must deliver the queued notification")
	}
	if err := h.app.Workers.Stop(3 * time.Second); err != nil {
		t.Fatalf("stop workers: %v", err)
	}
}
