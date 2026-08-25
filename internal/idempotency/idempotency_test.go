package idempotency

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
)

// fakeRepo is a minimal in memory IdempotencyRepository for exercising the
// Guard without a database. It mirrors the production contract the Guard
// depends on: the first caller for a key owns it, and any later caller for the
// same key takes it over never, so the Guard decides whether to replay or
// reject.
type fakeRepo struct {
	records map[string]repository.IdempotencyRecord
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{records: make(map[string]repository.IdempotencyRecord)}
}

func keyOf(method, path, key string) string { return method + "|" + path + "|" + key }

func (r *fakeRepo) Reserve(ctx context.Context, record repository.IdempotencyRecord) (repository.IdempotencyRecord, bool, error) {
	if record.LaboratoryID <= 0 {
		return repository.IdempotencyRecord{}, false, apperr.New(apperr.CodeInvalidArgument, "idempotency record requires a laboratory scope")
	}
	if record.Status == "" {
		record.Status = "in_progress"
	}
	k := keyOf(record.Method, record.Path, record.Key)
	if existing, ok := r.records[k]; ok {
		// An existing record is never taken over by a retry; ownership stays with
		// the original writer so the Guard can reject a duplicate submission.
		return existing, false, nil
	}
	record.ID = int64(len(r.records)) + 1
	r.records[k] = record
	return record, true, nil
}

func (r *fakeRepo) Complete(ctx context.Context, recordID int64, responseBody string, at time.Time) error {
	for k, rec := range r.records {
		if rec.ID == recordID {
			if rec.Status != "in_progress" {
				return apperr.Newf(apperr.CodeConflict, "idempotency record %d is no longer in progress", recordID)
			}
			rec.Status = "completed"
			rec.ResponseBody = responseBody
			completed := at
			rec.CompletedAt = &completed
			r.records[k] = rec
			return nil
		}
	}
	return apperr.Newf(apperr.CodeNotFound, "idempotency record %d was not found", recordID)
}

func (r *fakeRepo) Find(ctx context.Context, laboratoryID int64, method, path, key string) (repository.IdempotencyRecord, error) {
	rec, ok := r.records[keyOf(method, path, key)]
	if !ok {
		return repository.IdempotencyRecord{}, apperr.ErrNotFound
	}
	return rec, nil
}

// TestReserveRejectsRetryWhileFirstSubmissionIsInFlight reproduces the reported
// incident: the intake desk resubmits with the same key before the first
// submission produced a result. The retry must be rejected as a conflict and
// must not take over the reservation, so no second commission is created.
func TestReserveRejectsRetryWhileFirstSubmissionIsInFlight(t *testing.T) {
	guard := New(newFakeRepo())
	ctx := context.Background()
	now := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	body := []byte(`{"client_code":"CL-3200","product_name":"drinking yogurt 250ml"}`)

	first, err := guard.Reserve(ctx, 1, "POST", "/v1/assay-requests", "intake-key-7781", body, now)
	if err != nil {
		t.Fatalf("first reserve: %v", err)
	}
	if !first.Owned || first.Replayed {
		t.Fatalf("first reserve must own the reservation, got owned=%v replayed=%v", first.Owned, first.Replayed)
	}

	// The first submission is still in flight: no Complete() call has happened.
	retry, err := guard.Reserve(ctx, 1, "POST", "/v1/assay-requests", "intake-key-7781", body, now)
	if err == nil {
		t.Fatalf("a retry while the first submission is in flight must be rejected, got owned=%v replayed=%v", retry.Owned, retry.Replayed)
	}
	if !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("retry of an in flight key must be a conflict, got %v", err)
	}
	if retry.Owned || retry.Replayed {
		t.Fatalf("a rejected retry must not own the reservation, got owned=%v replayed=%v", retry.Owned, retry.Replayed)
	}
}

// TestReserveReplaysResultAfterFirstSubmissionCompleted covers the recovery
// path: once the first submission produced a result, a retry with the same key
// replays that stored response instead of running the operation again.
func TestReserveReplaysResultAfterFirstSubmissionCompleted(t *testing.T) {
	repo := newFakeRepo()
	guard := New(repo)
	ctx := context.Background()
	now := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	body := []byte(`{"client_code":"CL-3200","product_name":"drinking yogurt 250ml"}`)

	first, err := guard.Reserve(ctx, 1, "POST", "/v1/assay-requests", "intake-key-7782", body, now)
	if err != nil {
		t.Fatalf("first reserve: %v", err)
	}
	storedResponse := []byte(`{"id":42,"code":"SHFA01-REQ-0001"}`)
	if err := guard.Complete(ctx, first, storedResponse, now.Add(time.Second)); err != nil {
		t.Fatalf("complete: %v", err)
	}

	retry, err := guard.Reserve(ctx, 1, "POST", "/v1/assay-requests", "intake-key-7782", body, now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("retry after completion must replay, got error: %v", err)
	}
	if !retry.Replayed || retry.Owned {
		t.Fatalf("retry after completion must be a replay, got owned=%v replayed=%v", retry.Owned, retry.Replayed)
	}
	if retry.Record.ResponseBody != string(storedResponse) {
		t.Fatalf("replay must return the stored response, got %q", retry.Record.ResponseBody)
	}
}

// TestReserveAllowsNewKeyToCreateNewReservation confirms the fix does not over
// reach: a different key still registers a fresh commission normally.
func TestReserveAllowsNewKeyToCreateNewReservation(t *testing.T) {
	repo := newFakeRepo()
	guard := New(repo)
	ctx := context.Background()
	now := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	body := []byte(`{"client_code":"CL-3200","product_name":"drinking yogurt 250ml"}`)

	first, err := guard.Reserve(ctx, 1, "POST", "/v1/assay-requests", "intake-key-A", body, now)
	if err != nil {
		t.Fatalf("first reserve: %v", err)
	}
	if !first.Owned {
		t.Fatal("first reserve must own the reservation")
	}

	second, err := guard.Reserve(ctx, 1, "POST", "/v1/assay-requests", "intake-key-B", body, now)
	if err != nil {
		t.Fatalf("reserve with a new key must succeed, got error: %v", err)
	}
	if !second.Owned || second.Replayed {
		t.Fatalf("a new key must create a new reservation, got owned=%v replayed=%v", second.Owned, second.Replayed)
	}
	if second.Record.ID == first.Record.ID {
		t.Fatal("a new key must not reuse the first reservation's record id")
	}
}

// TestReserveRejectsDifferentPayloadOnExistingKey keeps the cross check that a
// key reused with a different body is a conflict, regardless of completion.
func TestReserveRejectsDifferentPayloadOnExistingKey(t *testing.T) {
	guard := New(newFakeRepo())
	ctx := context.Background()
	now := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	original := []byte(`{"client_code":"CL-3200","product_name":"drinking yogurt 250ml"}`)

	if _, err := guard.Reserve(ctx, 1, "POST", "/v1/assay-requests", "intake-key-D", original, now); err != nil {
		t.Fatalf("first reserve: %v", err)
	}

	changed := []byte(`{"client_code":"CL-3200","product_name":"frozen yogurt 1kg"}`)
	_, err := guard.Reserve(ctx, 1, "POST", "/v1/assay-requests", "intake-key-D", changed, now.Add(time.Second))
	if !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("reuse with a different payload must be a conflict, got %v", err)
	}
}
