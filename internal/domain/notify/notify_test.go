package notify_test

import (
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
)

var reference = time.Date(2026, 8, 25, 9, 0, 0, 0, clock.Zone())

func newJob() notify.Job {
	return notify.Job{
		ID:           1,
		LaboratoryID: 1,
		Kind:         notify.KindReportIssued,
		Payload:      `{"request":"SHFA01-RQ-20260825-0007"}`,
		Status:       notify.JobPending,
		Attempts:     0,
		MaxAttempts:  3,
		NextRunAt:    reference,
		CreatedAt:    reference,
		UpdatedAt:    reference,
	}
}

func TestJobValidation(t *testing.T) {
	if err := newJob().Validate(); err != nil {
		t.Fatalf("a complete job must validate: %v", err)
	}
	invalid := map[string]func(*notify.Job){
		"missing laboratory": func(j *notify.Job) { j.LaboratoryID = 0 },
		"unknown kind":       func(j *notify.Job) { j.Kind = "carrier_pigeon" },
		"empty payload":      func(j *notify.Job) { j.Payload = "  " },
		"unknown status":     func(j *notify.Job) { j.Status = notify.JobStatus("paused") },
		"zero retry budget":  func(j *notify.Job) { j.MaxAttempts = 0 },
		"negative attempts":  func(j *notify.Job) { j.Attempts = -1 },
		"attempts overshoot": func(j *notify.Job) { j.Attempts = 4 },
		"missing schedule":   func(j *notify.Job) { j.NextRunAt = time.Time{} },
	}
	for name, mutate := range invalid {
		job := newJob()
		mutate(&job)
		if err := job.Validate(); err == nil {
			t.Fatalf("%s must be rejected", name)
		}
	}
}

func TestTerminalAndRetryState(t *testing.T) {
	job := newJob()
	if job.Terminal() {
		t.Fatal("a pending job is not terminal")
	}
	if job.RetriesExhausted() {
		t.Fatal("a fresh job has retries left")
	}

	job.Attempts = 3
	if !job.RetriesExhausted() {
		t.Fatal("a job at its retry budget has no retries left")
	}

	for _, status := range []notify.JobStatus{notify.JobSucceeded, notify.JobFailedPermanent} {
		settled := newJob()
		settled.Status = status
		if !settled.Terminal() {
			t.Fatalf("status %q must be terminal", status)
		}
	}
	leased := newJob()
	leased.Status = notify.JobLeased
	if leased.Terminal() {
		t.Fatal("a leased job is not terminal")
	}
}

func TestLeaseExpiry(t *testing.T) {
	job := newJob()
	if job.LeaseExpired(reference) {
		t.Fatal("a pending job has no lease to expire")
	}

	expiry := reference.Add(30 * time.Second)
	job.Status = notify.JobLeased
	job.LeaseExpiresAt = &expiry
	if job.LeaseExpired(expiry.Add(-time.Second)) {
		t.Fatal("a lease is live one second before it expires")
	}
	if !job.LeaseExpired(expiry) {
		t.Fatal("a lease is expired at its expiry instant")
	}

	job.LeaseExpiresAt = nil
	if job.LeaseExpired(expiry.Add(time.Hour)) {
		t.Fatal("a leased job without an expiry cannot be reclaimed by time")
	}
}

func TestBackoffGrowsAndIsCapped(t *testing.T) {
	base := time.Second
	cap := 8 * time.Second

	if got := notify.Backoff(1, base, cap); got != time.Second {
		t.Fatalf("first retry must wait one base interval, got %s", got)
	}
	if got := notify.Backoff(2, base, cap); got != 2*time.Second {
		t.Fatalf("second retry must double, got %s", got)
	}
	if got := notify.Backoff(3, base, cap); got != 4*time.Second {
		t.Fatalf("third retry must double again, got %s", got)
	}
	if got := notify.Backoff(10, base, cap); got != cap {
		t.Fatalf("the backoff must be capped at %s, got %s", cap, got)
	}
	if got := notify.Backoff(0, base, cap); got != time.Second {
		t.Fatalf("a non positive attempt must be treated as the first, got %s", got)
	}
	if got := notify.Backoff(1, 0, cap); got != time.Second {
		t.Fatalf("a non positive base must fall back to one second, got %s", got)
	}
	if got := notify.Backoff(20, base, 0); got <= 0 {
		t.Fatalf("an uncapped backoff must stay positive, got %s", got)
	}
}
