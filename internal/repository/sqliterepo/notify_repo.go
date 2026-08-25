package sqliterepo

import (
	"context"
	"database/sql"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
)

type notifyRepo struct {
	q queryer
}

const jobColumns = `id, laboratory_id, kind, payload, status, attempts, max_attempts, next_run_at,
	lease_owner, lease_expires_at, last_error, created_at, updated_at`

func (r notifyRepo) Enqueue(ctx context.Context, job notify.Job) (notify.Job, error) {
	if job.Status == "" {
		job.Status = notify.JobPending
	}
	if err := job.Validate(); err != nil {
		return notify.Job{}, err
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO notification_jobs (laboratory_id, kind, payload, status, attempts, max_attempts,
			next_run_at, lease_owner, lease_expires_at, last_error, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		job.LaboratoryID, job.Kind, job.Payload, string(job.Status), job.Attempts, job.MaxAttempts,
		timeText(job.NextRunAt), job.LeaseOwner, nullTimeText(job.LeaseExpiresAt), job.LastError,
		timeText(job.CreatedAt), timeText(job.UpdatedAt),
	)
	if err != nil {
		return notify.Job{}, mapError(err, "notification job")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return notify.Job{}, mapError(err, "notification job")
	}
	job.ID = id
	return job, nil
}

func (r notifyRepo) JobByID(ctx context.Context, id int64) (notify.Job, error) {
	row := r.q.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM notification_jobs WHERE id = ?`, id)
	return scanJob(row)
}

// LeaseDue claims due jobs for one worker. Pending jobs and jobs whose lease has
// expired are both eligible, which is what lets a restarted process recover work
// that a crashed worker was holding.
func (r notifyRepo) LeaseDue(
	ctx context.Context,
	owner string,
	limit int,
	now time.Time,
	leaseTTL time.Duration,
) ([]notify.Job, error) {
	if limit <= 0 {
		return nil, apperr.New(apperr.CodeInvalidArgument, "lease limit must be positive")
	}
	if leaseTTL <= 0 {
		return nil, apperr.New(apperr.CodeInvalidArgument, "lease duration must be positive")
	}
	rows, err := r.q.QueryContext(ctx, `
		SELECT id FROM notification_jobs
		WHERE next_run_at <= ?
			AND (status = 'pending' OR (status = 'leased' AND lease_expires_at IS NOT NULL AND lease_expires_at <= ?))
		ORDER BY next_run_at ASC, id ASC
		LIMIT ?`,
		timeText(now), timeText(now), limit)
	if err != nil {
		return nil, mapError(err, "notification job lease")
	}
	candidates := make([]int64, 0, limit)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, mapError(err, "notification job lease")
		}
		candidates = append(candidates, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, mapError(err, "notification job lease")
	}
	rows.Close()

	expiry := now.Add(leaseTTL)
	leased := make([]notify.Job, 0, len(candidates))
	for _, id := range candidates {
		result, err := r.q.ExecContext(ctx, `
			UPDATE notification_jobs
			SET status = 'leased', lease_owner = ?, lease_expires_at = ?, updated_at = ?
			WHERE id = ?
				AND next_run_at <= ?
				AND (status = 'pending' OR (status = 'leased' AND lease_expires_at IS NOT NULL AND lease_expires_at <= ?))`,
			owner, timeText(expiry), timeText(now), id, timeText(now), timeText(now),
		)
		if err != nil {
			return nil, mapError(err, "notification job lease")
		}
		count, err := affectedRows(result, "notification job lease")
		if err != nil {
			return nil, err
		}
		if count == 0 {
			// Another worker won the race for this job; skip it instead of failing
			// the whole lease batch.
			continue
		}
		job, err := r.JobByID(ctx, id)
		if err != nil {
			return nil, err
		}
		leased = append(leased, job)
	}
	return leased, nil
}

func (r notifyRepo) MarkSucceeded(ctx context.Context, jobID int64, at time.Time) error {
	result, err := r.q.ExecContext(ctx, `
		UPDATE notification_jobs
		SET status = 'succeeded', attempts = attempts + 1, lease_owner = '', lease_expires_at = NULL,
			last_error = '', updated_at = ?
		WHERE id = ? AND status = 'leased'`,
		timeText(at), jobID,
	)
	if err != nil {
		return mapError(err, "notification job")
	}
	return requireLeasedRow(result, jobID)
}

// Reschedule returns a failed attempt to the queue with a backoff instant.
func (r notifyRepo) Reschedule(ctx context.Context, jobID int64, runAt time.Time, cause string, at time.Time) error {
	result, err := r.q.ExecContext(ctx, `
		UPDATE notification_jobs
		SET status = 'pending', attempts = attempts + 1, next_run_at = ?, lease_owner = '',
			lease_expires_at = NULL, last_error = ?, updated_at = ?
		WHERE id = ? AND status = 'leased'`,
		timeText(runAt), cause, timeText(at), jobID,
	)
	if err != nil {
		return mapError(err, "notification job")
	}
	return requireLeasedRow(result, jobID)
}

func (r notifyRepo) MarkPermanentFailure(ctx context.Context, jobID int64, cause string, at time.Time) error {
	result, err := r.q.ExecContext(ctx, `
		UPDATE notification_jobs
		SET status = 'failed_permanent', attempts = attempts + 1, lease_owner = '',
			lease_expires_at = NULL, last_error = ?, updated_at = ?
		WHERE id = ? AND status = 'leased'`,
		cause, timeText(at), jobID,
	)
	if err != nil {
		return mapError(err, "notification job")
	}
	return requireLeasedRow(result, jobID)
}

func (r notifyRepo) CountByStatus(ctx context.Context, laboratoryID int64, status notify.JobStatus) (int, error) {
	var total int
	err := r.q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM notification_jobs WHERE laboratory_id = ? AND status = ?`,
		laboratoryID, string(status)).Scan(&total)
	if err != nil {
		return 0, mapError(err, "notification job count")
	}
	return total, nil
}

func (r notifyRepo) ListByKind(ctx context.Context, laboratoryID int64, kind string) ([]notify.Job, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT `+jobColumns+` FROM notification_jobs
		 WHERE laboratory_id = ? AND kind = ?
		 ORDER BY id ASC`,
		laboratoryID, kind)
	if err != nil {
		return nil, mapError(err, "notification job list")
	}
	defer rows.Close()

	jobs := make([]notify.Job, 0, 4)
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err, "notification job list")
	}
	return jobs, nil
}

func requireLeasedRow(result sql.Result, jobID int64) error {
	count, err := affectedRows(result, "notification job")
	if err != nil {
		return err
	}
	if count == 0 {
		return apperr.Newf(apperr.CodeConflict,
			"notification job %d is no longer leased by this worker", jobID)
	}
	return nil
}

func scanJob(scanner rowScanner) (notify.Job, error) {
	var (
		job       notify.Job
		status    string
		nextRunAt string
		leaseTill sql.NullString
		createdAt string
		updatedAt string
	)
	err := scanner.Scan(&job.ID, &job.LaboratoryID, &job.Kind, &job.Payload, &status, &job.Attempts,
		&job.MaxAttempts, &nextRunAt, &job.LeaseOwner, &leaseTill, &job.LastError, &createdAt, &updatedAt)
	if err != nil {
		return notify.Job{}, mapError(err, "notification job")
	}
	next, err := parseTime(nextRunAt, "notification job")
	if err != nil {
		return notify.Job{}, err
	}
	lease, err := parseNullTime(leaseTill, "notification job")
	if err != nil {
		return notify.Job{}, err
	}
	created, err := parseTime(createdAt, "notification job")
	if err != nil {
		return notify.Job{}, err
	}
	updated, err := parseTime(updatedAt, "notification job")
	if err != nil {
		return notify.Job{}, err
	}
	job.Status = notify.JobStatus(status)
	job.NextRunAt = next
	job.LeaseExpiresAt = lease
	job.CreatedAt = created
	job.UpdatedAt = updated
	return job, nil
}
