// Package notify models the durable outbound notification jobs used to inform
// clients and the supervising authority. Jobs are leased, retried with backoff and
// finally marked as permanently failed, so a crashed worker never loses work.
package notify

import (
	"math"
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

// JobStatus is the delivery state of a notification job.
type JobStatus string

const (
	// JobPending means the job waits for a worker lease.
	JobPending JobStatus = "pending"
	// JobLeased means a worker currently owns the job.
	JobLeased JobStatus = "leased"
	// JobSucceeded means delivery completed.
	JobSucceeded JobStatus = "succeeded"
	// JobFailedPermanent means the retry budget is exhausted.
	JobFailedPermanent JobStatus = "failed_permanent"
)

// Kind names the notification templates emitted by the platform.
const (
	KindReportIssued   = "report_issued"
	KindRetestOpened   = "retest_opened"
	KindRequestOverdue = "request_overdue"
)

// Job is one durable notification attempt group.
type Job struct {
	ID             int64
	LaboratoryID   int64
	Kind           string
	Payload        string
	Status         JobStatus
	Attempts       int
	MaxAttempts    int
	NextRunAt      time.Time
	LeaseOwner     string
	LeaseExpiresAt *time.Time
	LastError      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Validate rejects jobs that cannot be persisted.
func (j Job) Validate() error {
	if j.LaboratoryID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "notification job must belong to a laboratory")
	}
	switch j.Kind {
	case KindReportIssued, KindRetestOpened, KindRequestOverdue:
	default:
		return apperr.Newf(apperr.CodeInvalidArgument, "notification kind %q is not recognised", j.Kind)
	}
	if strings.TrimSpace(j.Payload) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "notification payload must not be empty")
	}
	switch j.Status {
	case JobPending, JobLeased, JobSucceeded, JobFailedPermanent:
	default:
		return apperr.Newf(apperr.CodeInvalidArgument, "notification status %q is not recognised", string(j.Status))
	}
	if j.MaxAttempts < 1 {
		return apperr.New(apperr.CodeInvalidArgument, "notification retry budget must be at least 1")
	}
	if j.Attempts < 0 || j.Attempts > j.MaxAttempts {
		return apperr.New(apperr.CodeInvalidArgument, "notification attempts must stay inside the retry budget")
	}
	if j.NextRunAt.IsZero() {
		return apperr.New(apperr.CodeInvalidArgument, "notification schedule must be set")
	}
	return nil
}

// Terminal reports whether the job will never be leased again.
func (j Job) Terminal() bool {
	return j.Status == JobSucceeded || j.Status == JobFailedPermanent
}

// RetriesExhausted reports whether another attempt is still allowed.
func (j Job) RetriesExhausted() bool {
	return j.Attempts >= j.MaxAttempts
}

// LeaseExpired reports whether an owned job may be reclaimed by another worker.
func (j Job) LeaseExpired(now time.Time) bool {
	if j.Status != JobLeased || j.LeaseExpiresAt == nil {
		return false
	}
	return !now.Before(*j.LeaseExpiresAt)
}

// ReportIssuedJob builds the client notification of an issued inspection report.
// The queue entry is prepared up front so the report path can hand it to the
// outbound worker as soon as the reviewer starts the issuance.
func ReportIssuedJob(laboratoryID int64, payload string, maxAttempts int, now time.Time) Job {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	return Job{
		LaboratoryID: laboratoryID,
		Kind:         KindReportIssued,
		Payload:      payload,
		Status:       JobPending,
		MaxAttempts:  maxAttempts,
		NextRunAt:    now,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
}

// Backoff returns the delay before the next attempt. The delay grows
// exponentially and is capped so a poisoned job cannot starve the queue.
func Backoff(attempt int, base time.Duration, cap time.Duration) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if base <= 0 {
		base = time.Second
	}
	exponent := math.Pow(2, float64(attempt-1))
	delay := time.Duration(float64(base) * exponent)
	if cap > 0 && delay > cap {
		return cap
	}
	return delay
}
